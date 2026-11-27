package uudp

import (
	"bytes"
	"container/list"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Classifier extracts a route key, payload slice, and optional parsed Envelope from an incoming UDP datagram.
type Classifier interface {
	Classify(raw []byte, addr net.Addr, maxPayloadBytes int) (route string, payload []byte, env *Envelope, err error)
}

// ClassifierFunc adapts a function into a Classifier.
type ClassifierFunc func(raw []byte, addr net.Addr, maxPayloadBytes int) (string, []byte, *Envelope, error)

// Classify calls fn(raw, addr, maxPayloadBytes).
func (fn ClassifierFunc) Classify(raw []byte, addr net.Addr, maxPayloadBytes int) (string, []byte, *Envelope, error) {
	return fn(raw, addr, maxPayloadBytes)
}

// HybridClassifier automatically decodes structured RawGo Envelope v1 datagrams when the
// ('R', 'U', 1) header is present, and falls back to Fallback (default PrefixClassifier)
// for plain text or custom raw datagrams.
type HybridClassifier struct {
	Fallback Classifier
}

// Classify decodes an Envelope v1 datagram or delegates to Fallback.
func (hc HybridClassifier) Classify(raw []byte, addr net.Addr, maxPayloadBytes int) (string, []byte, *Envelope, error) {
	if IsEnvelopePacket(raw) {
		env, err := DecodeEnvelope(raw, maxPayloadBytes)
		if err != nil {
			return "", nil, nil, err
		}
		return strings.TrimSpace(env.Route), env.Payload, env, nil
	}
	fb := hc.Fallback
	if fb == nil {
		fb = PrefixClassifier{}
	}
	return fb.Classify(raw, addr, maxPayloadBytes)
}

// PrefixClassifier classifies UTF-8 / ASCII command or topic datagrams (e.g., "PING", "METRIC cpu.load 0.85").
type PrefixClassifier struct{}

// Classify trims leading/trailing ASCII whitespace and uses the line as the route input.
func (PrefixClassifier) Classify(raw []byte, _ net.Addr, _ int) (string, []byte, *Envelope, error) {
	trimmed := bytes.TrimSpace(raw)
	return string(trimmed), trimmed, nil, nil
}

// OpcodeClassifier classifies binary UDP datagrams using an optional magic prefix and a 1- or 2-byte big-endian opcode.
type OpcodeClassifier struct {
	Magic []byte
	Width int // 1 or 2 bytes (default 2)
}

// Classify validates Magic and formats the opcode as "OP:0xXXXX".
func (oc OpcodeClassifier) Classify(raw []byte, _ net.Addr, _ int) (string, []byte, *Envelope, error) {
	w := oc.Width
	if w != 1 && w != 2 {
		w = 2
	}
	minLen := len(oc.Magic) + w
	if len(raw) < minLen {
		return "", nil, nil, fmt.Errorf("%w: packet shorter than %d-byte opcode header", ErrInvalidEnvelope, minLen)
	}
	if len(oc.Magic) > 0 && !bytes.Equal(raw[:len(oc.Magic)], oc.Magic) {
		return "", nil, nil, fmt.Errorf("%w: opcode magic mismatch", ErrInvalidEnvelope)
	}
	rem := raw[len(oc.Magic):]
	var op uint16
	if w == 1 {
		op = uint16(rem[0])
	} else {
		op = binary.BigEndian.Uint16(rem[:2])
	}
	return FormatOpcodeKey(op), rem[w:], nil, nil
}

// FormatOpcodeKey formats a 16-bit binary opcode into its canonical route key ("OP:0xXXXX").
func FormatOpcodeKey(op uint16) string {
	var b [9]byte
	b[0] = 'O'
	b[1] = 'P'
	b[2] = ':'
	b[3] = '0'
	b[4] = 'x'
	b[5] = hexTable[(op>>12)&0x0f]
	b[6] = hexTable[(op>>8)&0x0f]
	b[7] = hexTable[(op>>4)&0x0f]
	b[8] = hexTable[op&0x0f]
	return string(b[:])
}

// JSONFieldClassifier classifies JSON datagrams by extracting a top-level string field (default "op" or "type").
type JSONFieldClassifier struct {
	Field string
}

// Classify unmarshals the top-level routing field and returns raw as the JSON payload.
func (jc JSONFieldClassifier) Classify(raw []byte, _ net.Addr, _ int) (string, []byte, *Envelope, error) {
	field := jc.Field
	if field == "" {
		field = "op"
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", nil, nil, err
	}
	valRaw, ok := m[field]
	if !ok && jc.Field == "" {
		valRaw, ok = m["type"]
	}
	if !ok {
		return "", raw, nil, nil
	}
	var route string
	if err := json.Unmarshal(valRaw, &route); err != nil {
		return "", nil, nil, err
	}
	return strings.TrimSpace(route), raw, nil, nil
}

// Context represents a single incoming UDP datagram and its execution context.
//
// Buffer Lifetime Rule: RawPacket and Payload reference a pooled read buffer during
// synchronous handler execution. If a handler spawns a background goroutine that retains
// packet bytes after HandlerFunc returns, call c.ClonePacket() or c.Envelope.Clone().
type Context struct {
	ctx          context.Context
	Server       *Server
	PacketConn   net.PacketConn
	RemoteAddr   net.Addr
	RawPacket    []byte
	Payload      []byte
	Envelope     *Envelope
	Route        string
	Params       map[string]string
	ResponseMeta map[string]string
	Truncated      bool
	PrincipalID    string
	peerVerified   bool
	routeProtector *PacketProtector
}

// Context returns the datagram's context.Context.
func (c *Context) Context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

// WithContext returns a shallow copy of Context with ctx replaced.
func (c *Context) WithContext(ctx context.Context) *Context {
	cp := *c
	cp.ctx = ctx
	return &cp
}

// SetContext updates the Context's context.Context in place.
func (c *Context) SetContext(ctx context.Context) {
	if c != nil && ctx != nil {
		c.ctx = ctx
	}
}

// SetResponseMeta attaches a key/value header to the outbound MsgResponse Envelope.
func (c *Context) SetResponseMeta(key, val string) {
	if c == nil || key == "" {
		return
	}
	if c.ResponseMeta == nil {
		c.ResponseMeta = make(map[string]string)
	}
	c.ResponseMeta[key] = val
}

// Param returns a named route parameter extracted from a tokenized route pattern (e.g. ":id" or "*rest").
func (c *Context) Param(name string) string {
	if c.Params == nil {
		return ""
	}
	return c.Params[name]
}

// Metadata returns a metadata value from c.Envelope (if present).
func (c *Context) Metadata(key string) string {
	if c.Envelope == nil || c.Envelope.Metadata == nil {
		return ""
	}
	return c.Envelope.Metadata[key]
}

// PeerVerified reports whether the sender's source address or cryptographic identity has been verified
// (via stateless CookieChallengeMiddleware, PacketProtector AuthMiddleware, or PeerTable).
// Verified peers are exempt from the unverified anti-amplification response size cap.
func (c *Context) PeerVerified() bool {
	if c.peerVerified {
		return true
	}
	if c.Envelope != nil && c.Envelope.Flags&(FlagAuthenticated|FlagCookieVerified) != 0 {
		return true
	}
	if c.Server != nil && c.Server.cfg.PeerTable != nil && c.RemoteAddr != nil {
		return c.Server.cfg.PeerTable.IsVerified(c.RemoteAddr.String())
	}
	return false
}

// MarkPeerVerified marks the sender as verified for the current datagram and in the Server's PeerTable (if configured).
func (c *Context) MarkPeerVerified() {
	c.peerVerified = true
	if c.Server != nil && c.Server.cfg.PeerTable != nil && c.RemoteAddr != nil {
		c.Server.cfg.PeerTable.MarkVerified(c.RemoteAddr.String())
	}
}

// ClonePacket returns a newly allocated copy of RawPacket safe to retain after HandlerFunc returns.
func (c *Context) ClonePacket() []byte {
	return append([]byte(nil), c.RawPacket...)
}

// BindJSON unmarshals c.Payload as JSON into dst.
func (c *Context) BindJSON(dst any) error {
	if len(c.Payload) == 0 {
		return errors.New("rawudp: empty payload for BindJSON")
	}
	return json.Unmarshal(c.Payload, dst)
}

// Reply transmits raw bytes back to c.RemoteAddr, enforcing MaxResponseBytes and
// anti-amplification limits for unverified peers.
func (c *Context) Reply(data []byte) error {
	return c.writeRawResponse(data, false)
}

func (c *Context) writeRawResponse(data []byte, bypassAmplification bool) error {
	if c.PacketConn == nil || c.RemoteAddr == nil {
		return errors.New("rawudp: missing PacketConn or RemoteAddr for Reply")
	}
	if c.Server != nil {
		maxResp := c.Server.cfg.MaxResponseBytes
		if maxResp > 0 && len(data) > maxResp {
			return ErrPacketTooLarge
		}
		if !bypassAmplification && !c.PeerVerified() && c.Server.cfg.MaxAmplificationFactor > 0 && len(c.RawPacket) > 0 {
			limit := len(c.RawPacket) * c.Server.cfg.MaxAmplificationFactor
			if len(data) > limit {
				c.Server.metrics.AmplificationBlocked.Add(1)
				c.Server.emitEvent(Event{
					Type:       EventAmplificationBlocked,
					RemoteAddr: c.RemoteAddr.String(),
					Route:      c.Route,
					Bytes:      len(data),
					Error:      ErrAmplificationLimit,
				})
				return ErrAmplificationLimit
			}
		}
		if c.Server.pacer != nil {
			if err := c.Server.pacer.Wait(c.Context()); err != nil {
				return err
			}
		}
		if c.Server.cfg.WriteTimeout > 0 {
			_ = c.PacketConn.SetWriteDeadline(time.Now().Add(c.Server.cfg.WriteTimeout))
		}
	}
	n, err := c.PacketConn.WriteTo(data, c.RemoteAddr)
	if err == nil && c.Server != nil {
		c.Server.metrics.PacketsSent.Add(1)
		c.Server.metrics.BytesSent.Add(uint64(n))
	}
	return err
}

// ReplyEnvelope encodes env (correlating RequestID and applying Server.Protector if configured)
// and sends it to c.RemoteAddr.
func (c *Context) ReplyEnvelope(env *Envelope) error {
	return c.replyEnvelopeInternal(env, false)
}

func (c *Context) replyEnvelopeInternal(env *Envelope, bypassAmplification bool) error {
	if env == nil {
		return ErrInvalidEnvelope
	}
	if env.RequestID == 0 && c.Envelope != nil {
		env.RequestID = c.Envelope.RequestID
	}
	if env.Route == "" {
		env.Route = c.Route
	}
	prot := c.routeProtector
	if prot == nil && c.Server != nil {
		prot = c.Server.cfg.Protector
	}
	if prot != nil && env.Flags&FlagAuthenticated == 0 {
		if err := prot.Protect(env); err != nil {
			return err
		}
	}
	wire, err := EncodeEnvelope(env)
	if err != nil {
		return err
	}
	return c.writeRawResponse(wire, bypassAmplification)
}

// ReplyBytes sends a correlated MsgResponse Envelope with status and payload.
func (c *Context) ReplyBytes(status uint16, payload []byte) error {
	if status == 0 {
		status = StatusOK
	}
	var flags uint16
	if len(payload) > 1024 {
		flags = FlagCompressed
	}
	return c.ReplyEnvelope(&Envelope{
		Version:    EnvelopeVersion1,
		Type:       MsgResponse,
		Flags:      flags,
		StatusCode: status,
		Metadata:   c.ResponseMeta,
		Payload:    payload,
	})
}

// ReplyJSON marshals v as JSON and sends a correlated MsgResponse Envelope (or raw JSON if the request was not an Envelope).
func (c *Context) ReplyJSON(status uint16, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if c.Envelope == nil {
		return c.Reply(data)
	}
	return c.ReplyBytes(status, data)
}

// ReplyError sends a correlated MsgError Envelope with the given status code and message.
func (c *Context) ReplyError(code uint16, message string) error {
	if code == 0 {
		code = ErrCodeBadRequest
	}
	if c.Envelope == nil {
		return c.Reply([]byte(fmt.Sprintf("ERR %d %s", code, message)))
	}
	return c.ReplyEnvelope(&Envelope{
		Version:    EnvelopeVersion1,
		Type:       MsgError,
		StatusCode: code,
		Payload:    []byte(message),
	})
}

// SendAck transmits an explicit MsgAck receipt confirmation for the current Envelope.
func (c *Context) SendAck() error {
	var reqID uint64
	if c.Envelope != nil {
		reqID = c.Envelope.RequestID
	}
	err := c.replyEnvelopeInternal(&Envelope{
		Version:    EnvelopeVersion1,
		Type:       MsgAck,
		StatusCode: StatusOK,
		RequestID:  reqID,
		Route:      c.Route,
	}, true)
	if err == nil && c.Server != nil {
		c.Server.metrics.AcksSent.Add(1)
	}
	return err
}

// HandlerFunc processes a routed UDP Context.
type HandlerFunc func(c *Context) error

// Middleware wraps a HandlerFunc with cross-cutting behavior.
type Middleware func(next HandlerFunc) HandlerFunc

type tokenKind uint8

const (
	tokStatic   tokenKind = 1
	tokParam    tokenKind = 2
	tokWildcard tokenKind = 3
)

type parsedToken struct {
	kind    tokenKind
	literal string
	name    string
}

type routeEntry struct {
	pattern     string
	shapeKey    string
	tokens      []parsedToken
	staticCount int
	paramCount  int
	hasWildcard bool
	isOpcode    bool
	opcode      uint16
	handler     HandlerFunc
	groupMW     []Middleware
	routeMW     []Middleware
}

type compiledRoute struct {
	pattern string
	tokens  []parsedToken
	handler HandlerFunc
}

type compiledRouter struct {
	staticExact map[string]HandlerFunc
	opcodeExact map[uint16]HandlerFunc
	patterns    []*compiledRoute
	fallback    HandlerFunc
}

// Router dispatches UDP datagrams by static route key, binary opcode, or parameterized command/topic pattern.
type Router struct {
	mu          sync.RWMutex
	frozen      atomic.Bool
	middlewares []Middleware
	routes      []*routeEntry
	shapes      map[string]string
	fallback    HandlerFunc
	fallbackMW  []Middleware
	compiledPtr atomic.Pointer[compiledRouter]
}

// NewRouter creates a new deterministic UDP Router.
func NewRouter() *Router {
	return &Router{
		shapes: make(map[string]string),
	}
}

// Freeze marks the router as immutable (called automatically when Server starts serving).
func (r *Router) Freeze() {
	r.frozen.Store(true)
	_ = r.ensureCompiled()
}

func (r *Router) invalidate() {
	r.compiledPtr.Store(nil)
}

// Use appends global Middleware executed in registration order (outermost first).
func (r *Router) Use(mw ...Middleware) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.middlewares = append(r.middlewares, mw...)
	r.invalidate()
}

// Route registers a route pattern and panics on conflicting route patterns or if the router is frozen.
func (r *Router) Route(pattern string, handler HandlerFunc, mw ...Middleware) {
	if err := r.RouteStrict(pattern, handler, mw...); err != nil {
		panic(err)
	}
}

// RouteStrict registers a route pattern and returns ErrRouteConflict if an identical or ambiguous pattern already exists.
func (r *Router) RouteStrict(pattern string, handler HandlerFunc, mw ...Middleware) error {
	return r.register(pattern, false, 0, handler, nil, mw)
}

// OpcodeRoute registers an O(1) binary opcode route for OpcodeClassifier.
func (r *Router) OpcodeRoute(opcode uint16, handler HandlerFunc, mw ...Middleware) {
	if err := r.register(FormatOpcodeKey(opcode), true, opcode, handler, nil, mw); err != nil {
		panic(err)
	}
}

// Fallback sets the handler executed when no registered route matches an incoming datagram.
func (r *Router) Fallback(handler HandlerFunc, mw ...Middleware) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallback = handler
	r.fallbackMW = append([]Middleware(nil), mw...)
	r.invalidate()
}

// Group creates a prefix-scoped RouteGroup with shared Middleware.
func (r *Router) Group(prefix string, mw ...Middleware) *RouteGroup {
	return &RouteGroup{
		router: r,
		prefix: strings.TrimSpace(prefix),
		mw:     append([]Middleware(nil), mw...),
	}
}

// RouteGroup scopes routes under a shared command/topic prefix and middleware chain.
type RouteGroup struct {
	router *Router
	prefix string
	mw     []Middleware
}

// Route registers a route inside the RouteGroup.
func (g *RouteGroup) Route(pattern string, handler HandlerFunc, mw ...Middleware) {
	clean := strings.TrimSpace(pattern)
	full := g.prefix
	if full == "" {
		full = clean
	} else if clean != "" {
		if strings.HasSuffix(full, ".") || strings.HasSuffix(full, "/") {
			full = full + clean
		} else {
			full = full + " " + clean
		}
	}
	if err := g.router.register(full, false, 0, handler, g.mw, mw); err != nil {
		panic(err)
	}
}

func (r *Router) register(pattern string, isOp bool, opcode uint16, handler HandlerFunc, groupMW, routeMW []Middleware) error {
	if r.frozen.Load() {
		return ErrRouterFrozen
	}
	if handler == nil {
		return errors.New("rawudp: nil route handler")
	}
	clean := strings.TrimSpace(pattern)
	if clean == "" {
		return errors.New("rawudp: empty route pattern")
	}

	tokens, shapeKey, staticCnt, paramCnt, hasWild, err := parsePattern(clean)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if existing, exists := r.shapes[shapeKey]; exists {
		return fmt.Errorf("%w: %q conflicts with %q", ErrRouteConflict, clean, existing)
	}
	r.shapes[shapeKey] = clean

	r.routes = append(r.routes, &routeEntry{
		pattern:     clean,
		shapeKey:    shapeKey,
		tokens:      tokens,
		staticCount: staticCnt,
		paramCount:  paramCnt,
		hasWildcard: hasWild,
		isOpcode:    isOp,
		opcode:      opcode,
		handler:     handler,
		groupMW:     append([]Middleware(nil), groupMW...),
		routeMW:     append([]Middleware(nil), routeMW...),
	})
	r.invalidate()
	return nil
}

// tokenizeRoute splits a route string by whitespace or slash '/' delimiters.
func tokenizeRoute(s string) []string {
	var out []string
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDelim := c == ' ' || c == '\t' || c == '/'
		if isDelim {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

func parsePattern(pattern string) ([]parsedToken, string, int, int, bool, error) {
	parts := tokenizeRoute(pattern)
	if len(parts) == 0 {
		return nil, "", 0, 0, false, errors.New("rawudp: empty tokenized pattern")
	}
	tokens := make([]parsedToken, 0, len(parts))
	shapeParts := make([]string, 0, len(parts))
	staticCnt := 0
	paramCnt := 0
	hasWild := false

	for i, p := range parts {
		if strings.HasPrefix(p, "*") {
			if i != len(parts)-1 {
				return nil, "", 0, 0, false, fmt.Errorf("%w: wildcard %q must be the final token in %q", ErrRouteConflict, p, pattern)
			}
			name := strings.TrimPrefix(p, "*")
			if name == "" {
				name = "wildcard"
			}
			tokens = append(tokens, parsedToken{kind: tokWildcard, name: name})
			shapeParts = append(shapeParts, "*")
			hasWild = true
		} else if strings.HasPrefix(p, ":") {
			name := strings.TrimPrefix(p, ":")
			if name == "" {
				return nil, "", 0, 0, false, fmt.Errorf("%w: empty parameter name in %q", ErrRouteConflict, pattern)
			}
			tokens = append(tokens, parsedToken{kind: tokParam, name: name})
			shapeParts = append(shapeParts, ":")
			paramCnt++
		} else {
			tokens = append(tokens, parsedToken{kind: tokStatic, literal: p})
			shapeParts = append(shapeParts, "S:"+p)
			staticCnt++
		}
	}
	return tokens, strings.Join(shapeParts, "|"), staticCnt, paramCnt, hasWild, nil
}

func (r *Router) ensureCompiled() *compiledRouter {
	if c := r.compiledPtr.Load(); c != nil {
		return c
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.compiledPtr.Load(); c != nil {
		return c
	}

	comp := &compiledRouter{
		staticExact: make(map[string]HandlerFunc),
		opcodeExact: make(map[uint16]HandlerFunc),
	}
	if r.fallback != nil {
		comp.fallback = wrapMiddlewareChain(r.fallback, r.middlewares, r.fallbackMW)
	}

	sorted := make([]*routeEntry, len(r.routes))
	copy(sorted, r.routes)
	// Sort pattern routes deterministically: more static tokens > more total tokens > no wildcard > registration order.
	slices.SortStableFunc(sorted, func(a, b *routeEntry) int {
		if a.staticCount != b.staticCount {
			return b.staticCount - a.staticCount
		}
		if len(a.tokens) != len(b.tokens) {
			return len(b.tokens) - len(a.tokens)
		}
		if a.hasWildcard != b.hasWildcard {
			if !a.hasWildcard {
				return -1
			}
			return 1
		}
		return 0
	})

	for _, e := range sorted {
		chained := wrapMiddlewareChain(e.handler, r.middlewares, e.groupMW, e.routeMW)
		if e.isOpcode {
			comp.opcodeExact[e.opcode] = chained
			comp.staticExact[e.pattern] = chained
			continue
		}
		allStatic := !e.hasWildcard && e.paramCount == 0
		if allStatic {
			comp.staticExact[e.pattern] = chained
		}
		comp.patterns = append(comp.patterns, &compiledRoute{
			pattern: e.pattern,
			tokens:  e.tokens,
			handler: chained,
		})
	}

	r.compiledPtr.Store(comp)
	return comp
}

// Match resolves routeInput to a compiled HandlerFunc and extracted parameters.
func (r *Router) Match(routeInput string) (HandlerFunc, map[string]string, bool) {
	comp := r.ensureCompiled()
	if fn, ok := comp.staticExact[routeInput]; ok {
		return fn, nil, true
	}
	inParts := tokenizeRoute(routeInput)
	for _, cand := range comp.patterns {
		if params, ok := matchTokens(cand.tokens, inParts); ok {
			return cand.handler, params, true
		}
	}
	if comp.fallback != nil {
		return comp.fallback, nil, true
	}
	return nil, nil, false
}

func matchTokens(tokens []parsedToken, input []string) (map[string]string, bool) {
	var params map[string]string
	for i, tok := range tokens {
		switch tok.kind {
		case tokWildcard:
			if i >= len(input) {
				return nil, false
			}
			if params == nil {
				params = make(map[string]string, 2)
			}
			params[tok.name] = strings.Join(input[i:], " ")
			return params, true
		case tokParam:
			if i >= len(input) {
				return nil, false
			}
			if params == nil {
				params = make(map[string]string, 2)
			}
			params[tok.name] = input[i]
		case tokStatic:
			if i >= len(input) || input[i] != tok.literal {
				return nil, false
			}
		}
	}
	if len(input) != len(tokens) {
		return nil, false
	}
	return params, true
}

func wrapMiddlewareChain(base HandlerFunc, groups ...[]Middleware) HandlerFunc {
	h := base
	for g := len(groups) - 1; g >= 0; g-- {
		slice := groups[g]
		for i := len(slice) - 1; i >= 0; i-- {
			if slice[i] != nil {
				h = slice[i](h)
			}
		}
	}
	return h
}

// RecoveryMiddleware catches panics in downstream handlers, increments PanicsRecovered,
// and returns an ErrCodeInternal response if an Envelope is present.
func RecoveryMiddleware(logger *slog.Logger) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) (err error) {
			defer func() {
				if rec := recover(); rec != nil {
					if c.Server != nil {
						c.Server.metrics.PanicsRecovered.Add(1)
						c.Server.emitEvent(Event{
							Type:       EventPanicRecovered,
							RemoteAddr: addrString(c.RemoteAddr),
							Route:      c.Route,
							Error:      fmt.Errorf("panic: %v", rec),
						})
					}
					if logger != nil {
						logger.Error("rawudp handler panic recovered",
							slog.String("route", c.Route),
							slog.String("remote_addr", addrString(c.RemoteAddr)),
							slog.Any("panic", rec),
						)
					}
					err = fmt.Errorf("rawudp: panic recovered: %v", rec)
				}
			}()
			return next(c)
		}
	}
}

// LoggingMiddleware logs structured datagram execution telemetry with redacted metadata.
func LoggingMiddleware(logger *slog.Logger) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			start := time.Now()
			err := next(c)
			if logger != nil {
				var meta map[string]string
				if c.Envelope != nil {
					meta = RedactSensitiveMetadata(c.Envelope.Metadata)
				}
				logger.Info("rawudp datagram handled",
					slog.String("route", c.Route),
					slog.String("remote_addr", addrString(c.RemoteAddr)),
					slog.Int("bytes", len(c.RawPacket)),
					slog.Duration("duration", time.Since(start)),
					slog.Any("metadata", meta),
					slog.Any("error", err),
				)
			}
			return err
		}
	}
}

// DeadlineMiddleware enforces a per-route context timeout on handler execution.
func DeadlineMiddleware(timeout time.Duration) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			if timeout <= 0 {
				return next(c)
			}
			ctx, cancel := context.WithTimeout(c.Context(), timeout)
			defer cancel()
			return next(c.WithContext(ctx))
		}
	}
}

// RateLimitMiddleware drops or rejects datagrams exceeding the PerIPRateLimiter budget.
func RateLimitMiddleware(limiter *PerIPRateLimiter) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			if limiter != nil && !limiter.Allow(c.RemoteAddr) {
				if c.Server != nil {
					c.Server.metrics.RateLimitedDropped.Add(1)
					c.Server.emitEvent(Event{
						Type:       EventRateLimited,
						RemoteAddr: addrString(c.RemoteAddr),
						Route:      c.Route,
						Error:       errors.New("rate limit exceeded"),
					})
				}
				return errors.New("rawudp: per-IP rate limit exceeded")
			}
			return next(c)
		}
	}
}

// CookieChallengeMiddleware enforces stateless source-address return-path verification.
// If the sender has not presented a valid HMAC-SHA256 cookie in Envelope.Metadata["_cookie"]
// (and is not already verified in Server.PeerTable), the server replies with a compact
// ErrCodeCookieRequired challenge containing "_cookie_challenge" without invoking next(c).
func CookieChallengeMiddleware(cp *CookieProtector) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			if cp == nil || c.PeerVerified() {
				return next(c)
			}
			tok := c.Metadata("_cookie")
			if tok != "" && cp.Verify(c.RemoteAddr, tok) {
				c.MarkPeerVerified()
				if c.Envelope != nil {
					c.Envelope.Flags |= FlagCookieVerified
				}
				if c.Server != nil {
					c.Server.metrics.CookieChallengesVerified.Add(1)
					c.Server.emitEvent(Event{
						Type:       EventCookieVerified,
						RemoteAddr: addrString(c.RemoteAddr),
						Route:      c.Route,
					})
				}
				return next(c)
			}

			// Issue stateless cookie challenge (small fixed-size packet safe from amplification).
			challenge := cp.Issue(c.RemoteAddr)
			if c.Server != nil {
				c.Server.metrics.CookieChallengesIssued.Add(1)
				c.Server.emitEvent(Event{
					Type:       EventCookieChallenged,
					RemoteAddr: addrString(c.RemoteAddr),
					Route:      c.Route,
					Error:      ErrCookieRequired,
				})
			}
			if c.Envelope != nil {
				_ = c.replyEnvelopeInternal(&Envelope{
					Version:    EnvelopeVersion1,
					Type:       MsgError,
					StatusCode: ErrCodeCookieRequired,
					RequestID:  c.Envelope.RequestID,
					Route:      c.Route,
					Metadata: map[string]string{
						"_cookie_challenge": challenge,
					},
					Payload: []byte("source address verification cookie required"),
				}, true)
			}
			return ErrCookieRequired
		}
	}
}

// AuthMiddleware verifies cryptographic packet authenticity/decryption via PacketProtector.
// Unauthenticated or replayed packets are dropped silently before reaching handlers.
func AuthMiddleware(pp *PacketProtector) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			if pp == nil {
				return next(c)
			}
			if c.Envelope == nil {
				if c.Server != nil {
					c.Server.metrics.AuthFailures.Add(1)
				}
				return ErrAuthFailed
			}
			if err := pp.VerifyAndUnprotect(c.Envelope); err != nil {
				if c.Server != nil {
					if errors.Is(err, ErrReplayDetected) {
						c.Server.metrics.ReplaysRejected.Add(1)
						c.Server.emitEvent(Event{
							Type:       EventReplayRejected,
							RemoteAddr: addrString(c.RemoteAddr),
							Route:      c.Route,
							RequestID:  c.Envelope.RequestID,
							Error:      err,
						})
					} else {
						c.Server.metrics.AuthFailures.Add(1)
						c.Server.emitEvent(Event{
							Type:       EventAuthFailed,
							RemoteAddr: addrString(c.RemoteAddr),
							Route:      c.Route,
							RequestID:  c.Envelope.RequestID,
							Error:      err,
						})
					}
				}
				return err
			}
			c.Payload = c.Envelope.Payload
			c.routeProtector = pp
			c.MarkPeerVerified()
			return next(c)
		}
	}
}

type idempEntry struct {
	key       string
	resp      *Envelope
	expiresAt time.Time
	elem      *list.Element
}

// IdempotencyStore caches completed Envelope responses in a bounded LRU+TTL store
// so client retransmissions of already-processed requests return the cached response
// without re-executing non-idempotent side effects.
type IdempotencyStore struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	entries    map[string]*idempEntry
	lru        *list.List
}

// NewIdempotencyStore creates a bounded response deduplication store.
func NewIdempotencyStore(maxEntries int, ttl time.Duration) *IdempotencyStore {
	if maxEntries <= 0 {
		maxEntries = 4096
	}
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	return &IdempotencyStore{
		maxEntries: maxEntries,
		ttl:        ttl,
		entries:    make(map[string]*idempEntry, min(maxEntries, 256)),
		lru:        list.New(),
	}
}

// Get retrieves a cached Envelope response if present and unexpired.
func (is *IdempotencyStore) Get(key string) (*Envelope, bool) {
	now := time.Now()
	is.mu.Lock()
	defer is.mu.Unlock()

	ent, ok := is.entries[key]
	if !ok {
		return nil, false
	}
	if now.After(ent.expiresAt) {
		is.lru.Remove(ent.elem)
		delete(is.entries, key)
		return nil, false
	}
	is.lru.MoveToFront(ent.elem)
	return ent.resp.Clone(), true
}

// Put stores a completed Envelope response under key.
func (is *IdempotencyStore) Put(key string, resp *Envelope) {
	if resp == nil || key == "" {
		return
	}
	now := time.Now()
	cp := resp.Clone()

	is.mu.Lock()
	defer is.mu.Unlock()

	if ent, ok := is.entries[key]; ok {
		ent.resp = cp
		ent.expiresAt = now.Add(is.ttl)
		is.lru.MoveToFront(ent.elem)
		return
	}
	if len(is.entries) >= is.maxEntries {
		if oldest := is.lru.Back(); oldest != nil {
			ev := oldest.Value.(*idempEntry)
			is.lru.Remove(oldest)
			delete(is.entries, ev.key)
		}
	}
	ent := &idempEntry{
		key:       key,
		resp:      cp,
		expiresAt: now.Add(is.ttl),
	}
	ent.elem = is.lru.PushFront(ent)
	is.entries[key] = ent
}

type capturingPacketConn struct {
	net.PacketConn
	captured []byte
}

func (cpc *capturingPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	cpc.captured = append([]byte(nil), p...)
	return cpc.PacketConn.WriteTo(p, addr)
}

// IdempotencyMiddleware deduplicates repeated MsgRequest Envelopes using store.
// Keys are derived from Envelope.Metadata["Idempotency-Key"] (if set) or "<peerIP>#<RequestID>".
func IdempotencyMiddleware(store *IdempotencyStore) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			if store == nil || c.Envelope == nil || c.Envelope.Type != MsgRequest {
				return next(c)
			}
			idKey := c.Metadata("Idempotency-Key")
			if idKey == "" && c.Envelope.RequestID != 0 {
				idKey = fmt.Sprintf("%s#%d", extractPeerIP(c.RemoteAddr), c.Envelope.RequestID)
			}
			if idKey == "" {
				return next(c)
			}

			if cached, ok := store.Get(idKey); ok {
				if c.Server != nil {
					c.Server.metrics.IdempotentHits.Add(1)
				}
				cached.RequestID = c.Envelope.RequestID
				return c.ReplyEnvelope(cached)
			}

			capConn := &capturingPacketConn{PacketConn: c.PacketConn}
			origConn := c.PacketConn
			c.PacketConn = capConn
			err := next(c)
			c.PacketConn = origConn

			if err == nil && len(capConn.captured) > 0 && IsEnvelopePacket(capConn.captured) {
				if respEnv, decErr := DecodeEnvelope(capConn.captured, MaxUDPPayloadSize); decErr == nil {
					store.Put(idKey, respEnv)
				}
			}
			return err
		}
	}
}

// FragmentAssemblerMiddleware transparently reassembles MsgFragment Envelopes before invoking next(c).
func FragmentAssemblerMiddleware(fa *FragmentAssembler) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(c *Context) error {
			if fa == nil || c.Envelope == nil || c.Envelope.Type != MsgFragment {
				return next(c)
			}
			peerKey := extractPeerIP(c.RemoteAddr)
			reassembled, complete, err := fa.ProcessFragment(peerKey, c.Envelope)
			if err != nil {
				if c.Server != nil {
					c.Server.metrics.FragmentsFailed.Add(1)
				}
				return err
			}
			if !complete {
				return nil
			}
			if c.Server != nil {
				c.Server.metrics.FragmentsReassembled.Add(1)
			}
			c.Envelope = reassembled
			c.Route = strings.TrimSpace(reassembled.Route)
			c.Payload = reassembled.Payload
			return next(c)
		}
	}
}

func addrString(a net.Addr) string {
	if a == nil {
		return ""
	}
	return a.String()
}
