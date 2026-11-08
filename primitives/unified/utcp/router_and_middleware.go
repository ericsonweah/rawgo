package utcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Classifier extracts a canonical *Envelope (route, correlation ID, metadata, and payload)
// from a raw frame produced by a Framer.
type Classifier interface {
	Classify(frame []byte, maxDecompressedBytes int) (*Envelope, error)
}

// ClassifierFunc adapts an ordinary function to Classifier.
type ClassifierFunc func(frame []byte, maxDecompressedBytes int) (*Envelope, error)

func (fn ClassifierFunc) Classify(frame []byte, maxDecompressedBytes int) (*Envelope, error) {
	return fn(frame, maxDecompressedBytes)
}

// EnvelopeClassifier decodes frames formatted with the RawGo Envelope v1 binary protocol.
// If a frame does not start with the Envelope magic bytes ("RT"), it returns ErrMalformedFrame.
type EnvelopeClassifier struct{}

func (EnvelopeClassifier) Classify(frame []byte, maxDecompressedBytes int) (*Envelope, error) {
	return DecodeEnvelope(frame, maxDecompressedBytes)
}

// CommandLineClassifier classifies UTF-8 command lines (e.g., "PING", "KV GET users/42",
// or correlated "#1042 KV GET users/42") for use with LineFramer or LengthPrefixedFramer.
type CommandLineClassifier struct{}

func (CommandLineClassifier) Classify(frame []byte, _ int) (*Envelope, error) {
	trimmed := bytes.TrimSpace(frame)
	line := string(trimmed)
	var corrID uint64
	if strings.HasPrefix(line, "#") {
		if sp := strings.IndexByte(line, ' '); sp > 1 {
			if id, err := strconv.ParseUint(line[1:sp], 10, 64); err == nil {
				corrID = id
				line = strings.TrimSpace(line[sp+1:])
			}
		}
	}
	return &Envelope{
		Version:       EnvelopeVersion1,
		Type:          MsgRequest,
		CorrelationID: corrID,
		Route:         line,
		Payload:       []byte(line),
	}, nil
}

// OpcodeClassifier classifies binary frames by a 1-byte or 2-byte big-endian opcode prefix.
type OpcodeClassifier struct {
	Width int // 1 or 2 bytes (default 2)
}

func (c OpcodeClassifier) Classify(frame []byte, _ int) (*Envelope, error) {
	w := c.Width
	if w != 1 && w != 2 {
		w = 2
	}
	if len(frame) < w {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: frame shorter than binary opcode header", ErrMalformedFrame)
	}
	var op uint16
	if w == 1 {
		op = uint16(frame[0])
	} else {
		op = binary.BigEndian.Uint16(frame[:2])
	}
	return &Envelope{
		Version: EnvelopeVersion1,
		Type:    MsgRequest,
		Route:   FormatOpcodeRoute(op),
		Payload: frame[w:],
	}, nil
}

// FormatOpcodeRoute returns the canonical route string for a 16-bit binary opcode ("opcode:0001").
func FormatOpcodeRoute(op uint16) string {
	const hex = "0123456789abcdef"
	var buf [11]byte
	copy(buf[:7], "opcode:")
	buf[7] = hex[(op>>12)&0xF]
	buf[8] = hex[(op>>8)&0xF]
	buf[9] = hex[(op>>4)&0xF]
	buf[10] = hex[op&0xF]
	return string(buf[:])
}

// JSONFieldClassifier extracts a route string (from Field, "route", "cmd", or "type")
// and an optional uint64 correlation ID (from "id" or "corr_id") from JSON-encoded frames.
type JSONFieldClassifier struct {
	Field string
}

func (c JSONFieldClassifier) Classify(frame []byte, _ int) (*Envelope, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(frame, &raw); err != nil {
		return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: invalid JSON frame", err)
	}
	keys := []string{c.Field, "route", "cmd", "type"}
	var route string
	for _, k := range keys {
		if k == "" {
			continue
		}
		if v, ok := raw[k]; ok {
			if err := json.Unmarshal(v, &route); err != nil {
				return nil, NewTCPError(ErrCodeMalformedFrame, StageNotSent, "rawtcp: JSON route field must be a string", err)
			}
			route = strings.TrimSpace(route)
			if route != "" {
				break
			}
		}
	}
	var corrID uint64
	for _, idKey := range []string{"corr_id", "id"} {
		if v, ok := raw[idKey]; ok {
			_ = json.Unmarshal(v, &corrID)
			if corrID != 0 {
				break
			}
		}
	}
	var meta map[string]string
	if mRaw, ok := raw["meta"]; ok {
		_ = json.Unmarshal(mRaw, &meta)
	}
	payload := frame
	if pRaw, ok := raw["payload"]; ok && len(pRaw) > 0 {
		payload = pRaw
	}
	return &Envelope{
		Version:       EnvelopeVersion1,
		Type:          MsgRequest,
		CorrelationID: corrID,
		Route:         route,
		Meta:          meta,
		Payload:       payload,
	}, nil
}

// =============================================================================
// Request Context, Handlers, and Middleware
// =============================================================================

// Context carries per-message state, extracted route parameters, envelope headers,
// and connection access to a TCP HandlerFunc.
type Context struct {
	ctx            context.Context
	Conn           *Conn
	Envelope       *Envelope
	MatchedPattern string
	Params         map[string]string
	RouteMeta      map[string]any
	ResponseMeta   map[string]string
	Codec          Codec
}

// NewContext creates a *Context for unit tests or custom dispatch pipelines.
func NewContext(ctx context.Context, conn *Conn, env *Envelope) *Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if env == nil {
		env = &Envelope{Version: EnvelopeVersion1, Type: MsgRequest}
	}
	return &Context{
		ctx:      ctx,
		Conn:     conn,
		Envelope: env,
		Codec:    JSONCodec{DisallowUnknownFields: true},
	}
}

// Context returns the message's context.Context (carrying handler deadline and cancellation).
func (c *Context) Context() context.Context {
	if c == nil || c.ctx == nil {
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

// Param returns a named parameter extracted from the matched route pattern (e.g. ":id" or "*rest").
func (c *Context) Param(name string) string {
	if c == nil || c.Params == nil {
		return ""
	}
	return c.Params[name]
}

// Meta returns an envelope metadata header value by key.
func (c *Context) Meta(key string) string {
	if c == nil || c.Envelope == nil || c.Envelope.Meta == nil {
		return ""
	}
	return c.Envelope.Meta[key]
}

// Bind decodes the message payload into dst using the Context's configured Codec (default strict JSONCodec).
func (c *Context) Bind(dst any) error {
	if c == nil || c.Envelope == nil {
		return ErrBadRequest
	}
	codec := c.Codec
	if codec == nil {
		codec = JSONCodec{DisallowUnknownFields: true}
	}
	if err := codec.Unmarshal(c.Envelope.Payload, dst); err != nil {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: payload decode failed", err)
	}
	return nil
}

// Reply sends a response back to the peer.
// When the connection uses EnvelopeFramer, it sends a MsgResponse Envelope correlated
// with c.Envelope.CorrelationID. For non-envelope framers (LineFramer, LengthPrefixedFramer),
// it writes payload directly as a frame.
func (c *Context) Reply(status uint16, payload []byte) error {
	if c == nil || c.Conn == nil {
		return ErrClosed
	}
	if c.Conn.IsEnvelopeMode() {
		var flags EnvelopeFlags
		if status >= 400 {
			flags |= FlagError
		}
		var corrID uint64
		var route string
		if c.Envelope != nil {
			corrID = c.Envelope.CorrelationID
			route = c.Envelope.Route
		}
		return c.Conn.SendEnvelope(&Envelope{
			Version:       EnvelopeVersion1,
			Flags:         flags,
			Type:          MsgResponse,
			Status:        status,
			CorrelationID: corrID,
			Route:         route,
			Meta:          c.ResponseMeta,
			Payload:       payload,
		})
	}
	return c.Conn.SendFrame(payload)
}

// ReplyString sends a UTF-8 string response with status.
func (c *Context) ReplyString(status uint16, msg string) error {
	return c.Reply(status, []byte(msg))
}

// ReplyJSON marshals v using the context Codec (or JSON) and sends it as a response with status.
func (c *Context) ReplyJSON(status uint16, v any) error {
	codec := c.Codec
	if codec == nil {
		codec = JSONCodec{}
	}
	data, err := codec.Marshal(v)
	if err != nil {
		return err
	}
	return c.Reply(status, data)
}

// ReplyError sends a structured error response correlated with the incoming request.
func (c *Context) ReplyError(code ErrorCode, message string) error {
	if c == nil || c.Conn == nil {
		return ErrClosed
	}
	status := ErrorCodeToStatus(code)
	if c.Conn.IsEnvelopeMode() {
		var corrID uint64
		var route string
		if c.Envelope != nil {
			corrID = c.Envelope.CorrelationID
			route = c.Envelope.Route
		}
		body, _ := json.Marshal(map[string]string{
			"code":    string(code),
			"message": message,
		})
		return c.Conn.SendEnvelope(&Envelope{
			Version:       EnvelopeVersion1,
			Flags:         FlagError,
			Type:          MsgResponse,
			Status:        status,
			CorrelationID: corrID,
			Route:         route,
			Meta:          map[string]string{"error_code": string(code)},
			Payload:       body,
		})
	}
	return c.Conn.SendFrame([]byte(fmt.Sprintf("ERR %s %s", code, message)))
}

// HandlerFunc processes a single routed TCP message.
type HandlerFunc func(ctx *Context) error

// Middleware wraps per-message HandlerFunc execution.
type Middleware func(next HandlerFunc) HandlerFunc

// ConnMiddleware wraps the lifecycle of an accepted TCP connection before the frame read loop starts.
type ConnMiddleware func(next func(ctx context.Context, conn *Conn) error) func(ctx context.Context, conn *Conn) error

// Chain composes middlewares in outer-to-inner execution order around final.
func Chain(final HandlerFunc, mws ...Middleware) HandlerFunc {
	h := final
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			h = mws[i](h)
		}
	}
	return h
}

// StreamAssemblerMiddleware intercepts multi-chunk stream frames (MsgStreamChunk + MsgStreamEnd),
// buffers them inside sa with strict per-stream and active-stream memory caps, and invokes next(ctx)
// once the complete stream has been reassembled. Non-stream messages pass through untouched.
func StreamAssemblerMiddleware(sa *StreamAssembler) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			if sa == nil || ctx == nil || ctx.Envelope == nil {
				return next(ctx)
			}
			env := ctx.Envelope
			if env.Type != MsgStreamChunk && env.Type != MsgStreamEnd && env.StreamID == 0 {
				return next(ctx)
			}
			var connID uint64
			if ctx.Conn != nil {
				connID = ctx.Conn.ID()
			}
			assembled, done, err := sa.ProcessChunk(connID, env)
			if err != nil {
				var te *TCPError
				code := ErrCodeMalformedFrame
				if HasErrorCode(err, ErrCodeFrameTooLarge) {
					code = ErrCodeFrameTooLarge
				} else if HasErrorCode(err, ErrCodeOverloaded) {
					code = ErrCodeOverloaded
				} else if errors.As(err, &te) && te.Code != "" {
					code = te.Code
				}
				_ = ctx.ReplyError(code, err.Error())
				return err
			}
			if !done {
				return nil
			}
			ctx.Envelope = assembled
			return next(ctx)
		}
	}
}

// =============================================================================
// Deterministic Application-Level Router with Conflict Detection
// =============================================================================

type tokenKind uint8

const (
	tokStatic tokenKind = iota
	tokParam            // ":param" or "{param}"
	tokSubSeg           // ":ns/:key" slash-segmented token
	tokRest             // "*rest" catch-all suffix
)

type subSegment struct {
	kind      tokenKind
	literal   string
	paramName string
}

type parsedToken struct {
	kind      tokenKind
	literal   string
	paramName string
	subSegs   []subSegment
}

// RouteInfo describes a registered route for introspection and diagnostics.
type RouteInfo struct {
	Pattern   string
	Signature string
	IsOpcode  bool
	Opcode    uint16
	Metadata  map[string]any
}

// RouteOption configures per-route middleware or metadata during registration.
type RouteOption func(*routeEntry)

// WithMiddleware attaches route-specific middlewares.
func WithMiddleware(mw ...Middleware) RouteOption {
	return func(e *routeEntry) {
		e.routeMW = append(e.routeMW, mw...)
	}
}

// WithRouteMeta attaches arbitrary key/value metadata to a route (e.g., required role, rate limit).
func WithRouteMeta(key string, val any) RouteOption {
	return func(e *routeEntry) {
		if e.meta == nil {
			e.meta = make(map[string]any)
		}
		e.meta[key] = val
	}
}

type routeEntry struct {
	pattern     string
	signature   string
	tokens      []parsedToken
	isOpcode    bool
	opcode      uint16
	staticCount int
	paramCount  int
	hasRest     bool
	order       int
	handler     HandlerFunc
	groupMW     []Middleware
	routeMW     []Middleware
	meta        map[string]any
}

type compiledRoute struct {
	pattern   string
	tokens    []parsedToken
	handler   HandlerFunc
	meta      map[string]any
	isPureOne bool
}

type compiledTable struct {
	staticExact map[string]*compiledRoute
	patterns    []*compiledRoute
	fallback    HandlerFunc
}

// Router dispatches classified TCP messages to handlers with deterministic precedence,
// conflict detection, grouping, and outer-to-inner middleware chains.
type Router struct {
	mu                  sync.RWMutex
	allowRouteOverwrite bool
	frozen              atomic.Bool

	connMW     []ConnMiddleware
	globalMW   []Middleware
	routes     []*routeEntry
	signatures map[string]string // structural signature -> pattern for conflict detection
	fallback   HandlerFunc
	fallbackMW []Middleware

	compiled atomic.Pointer[compiledTable]
}

// NewRouter constructs a standalone application-level TCP message router.
func NewRouter() *Router {
	return &Router{
		signatures: make(map[string]string),
	}
}

// SetAllowRouteOverwrite configures whether duplicate route patterns overwrite previous
// registrations instead of returning ErrRouteConflict. Defaults to false (strict conflict detection).
func (r *Router) SetAllowRouteOverwrite(allow bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.allowRouteOverwrite = allow
}

// Freeze prevents further route or middleware mutations once serving has begun.
func (r *Router) Freeze() {
	r.ensureCompiled()
	r.frozen.Store(true)
}

// IsFrozen reports whether the router configuration is frozen.
func (r *Router) IsFrozen() bool {
	return r.frozen.Load()
}

func (r *Router) invalidate() {
	r.compiled.Store(nil)
}

// UseConn registers connection-level middlewares executed once when a connection is accepted.
func (r *Router) UseConn(mw ...ConnMiddleware) error {
	if r.frozen.Load() {
		return NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: cannot add ConnMiddleware to frozen router", ErrClosed)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connMW = append(r.connMW, mw...)
	return nil
}

// Use registers global message-level middlewares applied to all routes and the fallback handler.
func (r *Router) Use(mw ...Middleware) error {
	if r.frozen.Load() {
		return NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: cannot add Middleware to frozen router", ErrClosed)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.globalMW = append(r.globalMW, mw...)
	r.invalidate()
	return nil
}

// RegisterRoute registers pattern with handler and options, returning ErrRouteConflict if
// an identical or structurally ambiguous pattern is already registered.
func (r *Router) RegisterRoute(pattern string, handler HandlerFunc, opts ...RouteOption) error {
	return r.registerInternal(pattern, false, 0, handler, nil, opts...)
}

// Route registers pattern with handler and optional route middlewares, panicking on conflict
// or invalid pattern (similar to net/http.ServeMux).
func (r *Router) Route(pattern string, handler HandlerFunc, mw ...Middleware) {
	if err := r.RegisterRoute(pattern, handler, WithMiddleware(mw...)); err != nil {
		panic(err)
	}
}

// RegisterOpcode registers a binary opcode route ("opcode:XXXX").
func (r *Router) RegisterOpcode(opcode uint16, handler HandlerFunc, opts ...RouteOption) error {
	return r.registerInternal(FormatOpcodeRoute(opcode), true, opcode, handler, nil, opts...)
}

// OpcodeRoute registers a binary opcode route and panics on conflict.
func (r *Router) OpcodeRoute(opcode uint16, handler HandlerFunc, mw ...Middleware) {
	if err := r.RegisterOpcode(opcode, handler, WithMiddleware(mw...)); err != nil {
		panic(err)
	}
}

// Fallback sets the handler invoked when an incoming message matches no registered route.
func (r *Router) Fallback(handler HandlerFunc, mw ...Middleware) error {
	if r.frozen.Load() {
		return NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: cannot set Fallback on frozen router", ErrClosed)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallback = handler
	r.fallbackMW = append([]Middleware(nil), mw...)
	r.invalidate()
	return nil
}

// Group creates a route group with a shared command/route prefix and group-level middlewares.
func (r *Router) Group(prefix string, mw ...Middleware) *RouteGroup {
	return &RouteGroup{
		router: r,
		prefix: strings.TrimSpace(prefix),
		mw:     append([]Middleware(nil), mw...),
	}
}

// RouteGroup scopes route registrations under a common prefix and middleware stack.
type RouteGroup struct {
	router *Router
	prefix string
	mw     []Middleware
	meta   map[string]any
}

// WithMeta attaches default metadata inherited by all routes registered in this group.
func (g *RouteGroup) WithMeta(key string, val any) *RouteGroup {
	if g.meta == nil {
		g.meta = make(map[string]any)
	}
	g.meta[key] = val
	return g
}

// Group creates a nested sub-group.
func (g *RouteGroup) Group(prefix string, mw ...Middleware) *RouteGroup {
	clean := strings.TrimSpace(prefix)
	joined := joinRoutePrefix(g.prefix, clean)
	combinedMW := append([]Middleware(nil), g.mw...)
	combinedMW = append(combinedMW, mw...)
	var copiedMeta map[string]any
	if len(g.meta) > 0 {
		copiedMeta = make(map[string]any, len(g.meta))
		for k, v := range g.meta {
			copiedMeta[k] = v
		}
	}
	return &RouteGroup{
		router: g.router,
		prefix: joined,
		mw:     combinedMW,
		meta:   copiedMeta,
	}
}

// RegisterRoute registers a route inside the group and returns any conflict error.
func (g *RouteGroup) RegisterRoute(pattern string, handler HandlerFunc, opts ...RouteOption) error {
	full := joinRoutePrefix(g.prefix, strings.TrimSpace(pattern))
	allOpts := make([]RouteOption, 0, len(g.meta)+len(opts))
	for k, v := range g.meta {
		allOpts = append(allOpts, WithRouteMeta(k, v))
	}
	allOpts = append(allOpts, opts...)
	return g.router.registerInternal(full, false, 0, handler, g.mw, allOpts...)
}

// Route registers a route inside the group and panics on conflict.
func (g *RouteGroup) Route(pattern string, handler HandlerFunc, mw ...Middleware) {
	if err := g.RegisterRoute(pattern, handler, WithMiddleware(mw...)); err != nil {
		panic(err)
	}
}

func joinRoutePrefix(prefix, suffix string) string {
	if prefix == "" {
		return suffix
	}
	if suffix == "" {
		return prefix
	}
	if strings.HasSuffix(prefix, ".") || strings.HasSuffix(prefix, "/") || strings.HasPrefix(suffix, ".") || strings.HasPrefix(suffix, "/") {
		return prefix + suffix
	}
	return prefix + " " + suffix
}

func (r *Router) registerInternal(pattern string, isOpcode bool, opcode uint16, handler HandlerFunc, groupMW []Middleware, opts ...RouteOption) error {
	if r.frozen.Load() {
		return NewTCPError(ErrCodeClosed, StageNotSent, "rawtcp: cannot register route on frozen router", ErrClosed)
	}
	norm := strings.Join(strings.Fields(strings.TrimSpace(pattern)), " ")
	if norm == "" {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: route pattern cannot be empty", ErrBadRequest)
	}
	if handler == nil {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: route handler cannot be nil", ErrBadRequest)
	}

	toks, sig, staticCnt, paramCnt, hasRest, err := parsePattern(norm)
	if err != nil {
		return err
	}

	entry := &routeEntry{
		pattern:     norm,
		signature:   sig,
		tokens:      toks,
		isOpcode:    isOpcode,
		opcode:      opcode,
		staticCount: staticCnt,
		paramCount:  paramCnt,
		hasRest:     hasRest,
		handler:     handler,
		groupMW:     append([]Middleware(nil), groupMW...),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(entry)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if existingPattern, exists := r.signatures[sig]; exists {
		if !r.allowRouteOverwrite {
			return NewTCPError(ErrCodeRouteConflict, StageNotSent,
				fmt.Sprintf("rawtcp: route %q conflicts with existing route %q (signature %s)", norm, existingPattern, sig),
				ErrRouteConflict)
		}
		// Overwrite existing entry with the same structural signature.
		for i, prev := range r.routes {
			if prev.signature == sig {
				entry.order = prev.order
				r.routes[i] = entry
				r.signatures[sig] = norm
				r.invalidate()
				return nil
			}
		}
	}

	entry.order = len(r.routes)
	r.routes = append(r.routes, entry)
	r.signatures[sig] = norm
	r.invalidate()
	return nil
}

// Routes returns a deterministic snapshot of registered routes.
func (r *Router) Routes() []RouteInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RouteInfo, 0, len(r.routes))
	for _, e := range r.routes {
		var metaCopy map[string]any
		if len(e.meta) > 0 {
			metaCopy = make(map[string]any, len(e.meta))
			for k, v := range e.meta {
				metaCopy[k] = v
			}
		}
		out = append(out, RouteInfo{
			Pattern:   e.pattern,
			Signature: e.signature,
			IsOpcode:  e.isOpcode,
			Opcode:    e.opcode,
			Metadata:  metaCopy,
		})
	}
	return out
}

func (r *Router) connMiddlewares() []ConnMiddleware {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.connMW) == 0 {
		return nil
	}
	cp := make([]ConnMiddleware, len(r.connMW))
	copy(cp, r.connMW)
	return cp
}

func (r *Router) ensureCompiled() *compiledTable {
	if c := r.compiled.Load(); c != nil {
		return c
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.compiled.Load(); c != nil {
		return c
	}

	table := &compiledTable{
		staticExact: make(map[string]*compiledRoute),
	}

	if r.fallback != nil {
		allFallbackMW := make([]Middleware, 0, len(r.globalMW)+len(r.fallbackMW))
		allFallbackMW = append(allFallbackMW, r.globalMW...)
		allFallbackMW = append(allFallbackMW, r.fallbackMW...)
		table.fallback = Chain(r.fallback, allFallbackMW...)
	}

	sorted := make([]*routeEntry, len(r.routes))
	copy(sorted, r.routes)
	// Deterministic precedence:
	// 1. More static tokens/segments first.
	// 2. Routes without catch-all (*rest) before routes with *rest.
	// 3. Fewer parameter tokens before more parameter tokens.
	// 4. Registration order for non-conflicting ties.
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.staticCount != b.staticCount {
			return a.staticCount > b.staticCount
		}
		if a.hasRest != b.hasRest {
			return !a.hasRest && b.hasRest
		}
		if a.paramCount != b.paramCount {
			return a.paramCount < b.paramCount
		}
		return a.order < b.order
	})

	for _, e := range sorted {
		mws := make([]Middleware, 0, len(r.globalMW)+len(e.groupMW)+len(e.routeMW))
		mws = append(mws, r.globalMW...)
		mws = append(mws, e.groupMW...)
		mws = append(mws, e.routeMW...)
		chained := Chain(e.handler, mws...)

		var metaCopy map[string]any
		if len(e.meta) > 0 {
			metaCopy = make(map[string]any, len(e.meta))
			for k, v := range e.meta {
				metaCopy[k] = v
			}
		}

		cr := &compiledRoute{
			pattern: e.pattern,
			tokens:  e.tokens,
			handler: chained,
			meta:    metaCopy,
		}

		if e.paramCount == 0 && !e.hasRest {
			table.staticExact[e.pattern] = cr
			if len(e.tokens) == 1 {
				cr.isPureOne = true
				continue
			}
		}
		table.patterns = append(table.patterns, cr)
	}

	r.compiled.Store(table)
	return table
}

// Match resolves a route string against the compiled router table, returning the matched
// route pattern, extracted parameters, route metadata, and compiled handler chain.
func (r *Router) Match(routeLine string) (pattern string, params map[string]string, meta map[string]any, restPayload string, handler HandlerFunc, matched bool) {
	comp := r.ensureCompiled()
	trimmed := strings.TrimSpace(routeLine)

	// 1. Fast O(1) exact static match.
	if cr, ok := comp.staticExact[trimmed]; ok {
		return cr.pattern, nil, cr.meta, "", cr.handler, true
	}

	// 2. Deterministic tokenized pattern match.
	for _, cand := range comp.patterns {
		if p, rest, ok := matchTokens(cand.tokens, trimmed); ok {
			return cand.pattern, p, cand.meta, rest, cand.handler, true
		}
	}

	// 3. Fallback handler if configured.
	if comp.fallback != nil {
		return "*", nil, nil, "", comp.fallback, false
	}

	return "", nil, nil, "", nil, false
}

// Dispatch executes the matched route (or fallback / unknown-route error response) for ctx.
func (r *Router) Dispatch(ctx *Context) error {
	if ctx == nil || ctx.Envelope == nil {
		return ErrBadRequest
	}
	pattern, params, meta, rest, handler, matched := r.Match(ctx.Envelope.Route)
	if handler == nil {
		return NewTCPError(ErrCodeRouteNotFound, StageNotSent,
			fmt.Sprintf("rawtcp: unknown route %q", ctx.Envelope.Route), ErrRouteNotFound)
	}
	ctx.MatchedPattern = pattern
	ctx.Params = params
	ctx.RouteMeta = meta
	if matched && rest != "" && bytes.Equal(ctx.Envelope.Payload, []byte(ctx.Envelope.Route)) {
		ctx.Envelope.Payload = []byte(rest)
	}
	return handler(ctx)
}

func parsePattern(norm string) (tokens []parsedToken, sig string, staticCnt int, paramCnt int, hasRest bool, err error) {
	fields := strings.Fields(norm)
	tokens = make([]parsedToken, 0, len(fields))
	var sigBuilder strings.Builder
	seenParams := make(map[string]struct{})

	for i, f := range fields {
		if i > 0 {
			sigBuilder.WriteByte(' ')
		}
		switch {
		case strings.HasPrefix(f, "*"):
			if i != len(fields)-1 {
				return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent,
					fmt.Sprintf("rawtcp: catch-all token %q must be the final token in pattern %q", f, norm), ErrBadRequest)
			}
			name := strings.TrimPrefix(f, "*")
			if name == "" {
				name = "rest"
			}
			if _, dup := seenParams[name]; dup {
				return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent,
					fmt.Sprintf("rawtcp: duplicate parameter name %q in pattern %q", name, norm), ErrBadRequest)
			}
			seenParams[name] = struct{}{}
			tokens = append(tokens, parsedToken{kind: tokRest, paramName: name})
			sigBuilder.WriteString("*")
			hasRest = true

		case (strings.HasPrefix(f, ":") || (strings.HasPrefix(f, "{") && strings.HasSuffix(f, "}"))) && !strings.Contains(f, "/"):
			name := strings.TrimPrefix(f, ":")
			if strings.HasPrefix(f, "{") {
				name = f[1 : len(f)-1]
			}
			if name == "" {
				return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: empty parameter name in pattern", ErrBadRequest)
			}
			if _, dup := seenParams[name]; dup {
				return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent,
					fmt.Sprintf("rawtcp: duplicate parameter name %q in pattern %q", name, norm), ErrBadRequest)
			}
			seenParams[name] = struct{}{}
			tokens = append(tokens, parsedToken{kind: tokParam, paramName: name})
			sigBuilder.WriteString(":")
			paramCnt++

		case strings.Contains(f, "/") && (strings.Contains(f, ":") || strings.Contains(f, "{") || strings.Contains(f, "*")):
			parts := strings.Split(f, "/")
			subSegs := make([]subSegment, 0, len(parts))
			for si, part := range parts {
				if si > 0 {
					sigBuilder.WriteByte('/')
				}
				if strings.HasPrefix(part, ":") || (strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")) {
					pName := strings.TrimPrefix(part, ":")
					if strings.HasPrefix(part, "{") {
						pName = part[1 : len(part)-1]
					}
					if pName == "" {
						return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: empty sub-segment parameter name", ErrBadRequest)
					}
					if _, dup := seenParams[pName]; dup {
						return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent,
							fmt.Sprintf("rawtcp: duplicate parameter name %q in pattern %q", pName, norm), ErrBadRequest)
					}
					seenParams[pName] = struct{}{}
					subSegs = append(subSegs, subSegment{kind: tokParam, paramName: pName})
					sigBuilder.WriteString(":")
					paramCnt++
				} else if strings.HasPrefix(part, "*") {
					if si != len(parts)-1 {
						return nil, "", 0, 0, false, NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: sub-segment wildcard must be last", ErrBadRequest)
					}
					pName := strings.TrimPrefix(part, "*")
					if pName == "" {
						pName = "rest"
					}
					seenParams[pName] = struct{}{}
					subSegs = append(subSegs, subSegment{kind: tokRest, paramName: pName})
					sigBuilder.WriteString("*")
					hasRest = true
				} else {
					subSegs = append(subSegs, subSegment{kind: tokStatic, literal: part})
					sigBuilder.WriteString(part)
					staticCnt++
				}
			}
			tokens = append(tokens, parsedToken{kind: tokSubSeg, subSegs: subSegs})

		default:
			tokens = append(tokens, parsedToken{kind: tokStatic, literal: f})
			sigBuilder.WriteString(f)
			staticCnt++
		}
	}
	return tokens, sigBuilder.String(), staticCnt, paramCnt, hasRest, nil
}

type kvPair struct {
	k string
	v string
}

func matchTokens(tokens []parsedToken, line string) (map[string]string, string, bool) {
	var stack [8]kvPair
	kvs := stack[:0]
	pos := 0
	var capturedRest string

	for _, pt := range tokens {
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
			pos++
		}
		if pt.kind == tokRest {
			if pos > len(line) {
				pos = len(line)
			}
			capturedRest = line[pos:]
			kvs = append(kvs, kvPair{k: pt.paramName, v: capturedRest})
			pos = len(line)
			break
		}
		if pos >= len(line) {
			return nil, "", false
		}
		end := pos
		for end < len(line) && line[end] != ' ' && line[end] != '\t' {
			end++
		}
		word := line[pos:end]
		pos = end

		switch pt.kind {
		case tokStatic:
			if word != pt.literal {
				return nil, "", false
			}
		case tokParam:
			kvs = append(kvs, kvPair{k: pt.paramName, v: word})
		case tokSubSeg:
			var ok bool
			kvs, ok = matchSubSegments(pt.subSegs, word, kvs)
			if !ok {
				return nil, "", false
			}
		}
	}

	for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
		pos++
	}
	if pos != len(line) {
		return nil, "", false
	}

	if len(kvs) == 0 {
		return nil, capturedRest, true
	}
	out := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		out[kv.k] = kv.v
	}
	return out, capturedRest, true
}

func matchSubSegments(segs []subSegment, word string, kvs []kvPair) ([]kvPair, bool) {
	pos := 0
	for i, seg := range segs {
		if seg.kind == tokRest {
			kvs = append(kvs, kvPair{k: seg.paramName, v: word[pos:]})
			return kvs, true
		}
		if pos >= len(word) {
			return kvs, false
		}
		slash := strings.IndexByte(word[pos:], '/')
		var part string
		if slash < 0 {
			if i != len(segs)-1 {
				return kvs, false
			}
			part = word[pos:]
			pos = len(word)
		} else {
			if i == len(segs)-1 {
				return kvs, false
			}
			part = word[pos : pos+slash]
			pos += slash + 1
		}
		if part == "" {
			return kvs, false
		}
		switch seg.kind {
		case tokStatic:
			if part != seg.literal {
				return kvs, false
			}
		case tokParam:
			kvs = append(kvs, kvPair{k: seg.paramName, v: part})
		}
	}
	if pos != len(word) {
		return kvs, false
	}
	return kvs, true
}
