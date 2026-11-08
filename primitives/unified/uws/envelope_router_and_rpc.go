package uws

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion1 is the default RawGo WebSocket application envelope version.
const ProtocolVersion1 = 1

// MessageKind identifies the semantic role of an application-level Envelope.
type MessageKind string

const (
	KindEvent       MessageKind = "event"
	KindRequest     MessageKind = "request"
	KindResponse    MessageKind = "response"
	KindCancel      MessageKind = "cancel"
	KindSubscribe   MessageKind = "subscribe"
	KindUnsubscribe MessageKind = "unsubscribe"
	KindPublish     MessageKind = "publish"
	KindAck         MessageKind = "ack"
	KindHeartbeat   MessageKind = "heartbeat"
	KindError       MessageKind = "error"
)

// IsValid checks whether k is a known MessageKind.
func (k MessageKind) IsValid() bool {
	switch k {
	case KindEvent, KindRequest, KindResponse, KindCancel,
		KindSubscribe, KindUnsubscribe, KindPublish, KindAck,
		KindHeartbeat, KindError:
		return true
	default:
		return false
	}
}

// Envelope is the versioned application-level message envelope used by RawGo
// WebSocket servers, Go clients, and browser clients for routing, RPC
// correlation, room subscriptions, and structured error reporting.
type Envelope struct {
	Version   int               `json:"v,omitempty"`
	Kind      MessageKind       `json:"kind"`
	ID        string            `json:"id,omitempty"`
	Route     string            `json:"route,omitempty"`
	Room      string            `json:"room,omitempty"`
	Namespace string            `json:"namespace,omitempty"`
	Status    int               `json:"status,omitempty"`
	Code      ErrorCode         `json:"code,omitempty"`
	Error     string            `json:"error,omitempty"`
	Meta      map[string]string `json:"meta,omitempty"`
	Payload   json.RawMessage   `json:"payload,omitempty"`
	RawBinary []byte            `json:"-"`
	BinaryOp  uint16            `json:"-"`
}

func marshalPayload(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	switch x := v.(type) {
	case json.RawMessage:
		cp := make(json.RawMessage, len(x))
		copy(cp, x)
		return cp, nil
	case []byte:
		if json.Valid(x) {
			cp := make(json.RawMessage, len(x))
			copy(cp, x)
			return cp, nil
		}
		return json.Marshal(string(x))
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(b), nil
	}
}

// DecodePayload unmarshals the envelope's JSON payload into dest.
func (e *Envelope) DecodePayload(dest any) error {
	if e == nil || len(e.Payload) == 0 {
		return &WSError{Code: CodeInvalidEnvelope, Message: "empty envelope payload"}
	}
	if err := json.Unmarshal(e.Payload, dest); err != nil {
		return &WSError{Code: CodeInvalidEnvelope, Message: "invalid envelope payload JSON", Cause: err}
	}
	return nil
}

// NewEventEnvelope constructs a one-way event Envelope.
func NewEventEnvelope(route string, payload any) (Envelope, error) {
	raw, err := marshalPayload(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{
		Version: ProtocolVersion1,
		Kind:    KindEvent,
		Route:   route,
		Payload: raw,
	}, nil
}

// NewRequestEnvelope constructs an RPC request Envelope.
func NewRequestEnvelope(id, route string, payload any) (Envelope, error) {
	raw, err := marshalPayload(payload)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{
		Version: ProtocolVersion1,
		Kind:    KindRequest,
		ID:      id,
		Route:   route,
		Payload: raw,
	}, nil
}

// NewResponseEnvelope constructs an RPC response Envelope correlated by id.
func NewResponseEnvelope(id, route string, status int, payload any) (Envelope, error) {
	raw, err := marshalPayload(payload)
	if err != nil {
		return Envelope{}, err
	}
	if status == 0 {
		status = 200
	}
	return Envelope{
		Version: ProtocolVersion1,
		Kind:    KindResponse,
		ID:      id,
		Route:   route,
		Status:  status,
		Payload: raw,
	}, nil
}

// NewErrorEnvelope constructs a structured error response or error event Envelope.
func NewErrorEnvelope(id, route string, status int, code ErrorCode, message string) Envelope {
	if status == 0 {
		status = 400
	}
	kind := KindError
	if id != "" {
		kind = KindResponse
	}
	return Envelope{
		Version: ProtocolVersion1,
		Kind:    kind,
		ID:      id,
		Route:   route,
		Status:  status,
		Code:    code,
		Error:   message,
	}
}

// NewCancelEnvelope constructs an explicit RPC cancellation Envelope for an in-flight request ID.
func NewCancelEnvelope(id, route string) Envelope {
	return Envelope{
		Version: ProtocolVersion1,
		Kind:    KindCancel,
		ID:      id,
		Route:   route,
	}
}

// Codec encodes and decodes application Envelopes over WebSocket frames.
type Codec interface {
	Encode(env Envelope) (Opcode, []byte, error)
	Decode(op Opcode, data []byte) (Envelope, error)
}

// JSONCodec encodes and decodes Envelopes as UTF-8 JSON text frames.
type JSONCodec struct {
	MaxFieldBytes  int
	MaxMetaEntries int
}

// DefaultJSONCodec returns a JSONCodec with safe production limits.
func DefaultJSONCodec() *JSONCodec {
	return &JSONCodec{
		MaxFieldBytes:  1024,
		MaxMetaEntries: 64,
	}
}

// Encode serializes env as JSON for transmission over OpcodeText.
func (c *JSONCodec) Encode(env Envelope) (Opcode, []byte, error) {
	if env.Version == 0 {
		env.Version = ProtocolVersion1
	}
	if env.Kind == "" {
		env.Kind = KindEvent
	}
	b, err := json.Marshal(env)
	if err != nil {
		return OpcodeText, nil, &WSError{Code: CodeInvalidEnvelope, Message: "failed to marshal envelope", Cause: err}
	}
	return OpcodeText, b, nil
}

// Decode parses and validates a JSON Envelope from data.
func (c *JSONCodec) Decode(op Opcode, data []byte) (Envelope, error) {
	if op != OpcodeText && op != OpcodeBinary {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "unsupported opcode for JSON envelope"}
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "malformed JSON envelope", Cause: err}
	}
	if env.Version == 0 {
		env.Version = ProtocolVersion1
	}
	if env.Version != ProtocolVersion1 {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: fmt.Sprintf("unsupported envelope version %d", env.Version)}
	}
	if !env.Kind.IsValid() {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: fmt.Sprintf("invalid envelope kind %q", env.Kind)}
	}
	maxField := 1024
	maxMeta := 64
	if c != nil {
		if c.MaxFieldBytes > 0 {
			maxField = c.MaxFieldBytes
		}
		if c.MaxMetaEntries > 0 {
			maxMeta = c.MaxMetaEntries
		}
	}
	if len(env.ID) > maxField || len(env.Route) > maxField || len(env.Room) > maxField || len(env.Namespace) > maxField {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "envelope identifier or route exceeds maximum length"}
	}
	if len(env.Meta) > maxMeta {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "envelope meta exceeds maximum entry count"}
	}
	for k, v := range env.Meta {
		if len(k) > maxField || len(v) > maxField*4 {
			return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "envelope meta key or value exceeds maximum length"}
		}
	}
	return env, nil
}

// BinaryOpcodeCodec encodes binary frames with a compact 2-byte big-endian
// opcode prefix followed by raw binary payload bytes: [2B BinaryOp][RawBinary...].
type BinaryOpcodeCodec struct{}

// Encode packs env.BinaryOp and env.RawBinary into an OpcodeBinary payload.
func (BinaryOpcodeCodec) Encode(env Envelope) (Opcode, []byte, error) {
	out := make([]byte, 2+len(env.RawBinary))
	binary.BigEndian.PutUint16(out[0:2], env.BinaryOp)
	copy(out[2:], env.RawBinary)
	return OpcodeBinary, out, nil
}

// Decode unpacks a 2-byte big-endian BinaryOp and RawBinary slice from a binary frame.
func (BinaryOpcodeCodec) Decode(op Opcode, data []byte) (Envelope, error) {
	if op != OpcodeBinary {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "expected binary frame for BinaryOpcodeCodec"}
	}
	if len(data) < 2 {
		return Envelope{}, &WSError{Code: CodeInvalidEnvelope, Message: "binary opcode frame shorter than 2 bytes"}
	}
	binOp := binary.BigEndian.Uint16(data[0:2])
	payload := make([]byte, len(data)-2)
	copy(payload, data[2:])
	return Envelope{
		Version:   ProtocolVersion1,
		Kind:      KindEvent,
		BinaryOp:  binOp,
		RawBinary: payload,
	}, nil
}

// sensitiveMetaKeys defines metadata/header keys that are automatically redacted in logs and hooks.
var sensitiveMetaKeys = map[string]struct{}{
	"authorization": {},
	"cookie":        {},
	"set-cookie":    {},
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"api_key":       {},
	"apikey":        {},
	"x-api-key":     {},
	"secret":        {},
	"password":      {},
}

// RedactSensitiveMeta returns a copy of meta with sensitive credential values replaced by "[REDACTED]".
func RedactSensitiveMeta(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		if _, secret := sensitiveMetaKeys[strings.ToLower(strings.TrimSpace(k))]; secret {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// HandlerFunc handles an incoming routed WebSocket message or RPC request.
type HandlerFunc func(ctx *Context) error

// MiddlewareFunc wraps a HandlerFunc in the message routing pipeline.
type MiddlewareFunc func(next HandlerFunc) HandlerFunc

// ConnHandlerFunc handles a connection lifecycle stage.
type ConnHandlerFunc func(ctx context.Context, session *Session) error

// ConnMiddlewareFunc wraps connection establishment before the session enters the read loop.
type ConnMiddlewareFunc func(next ConnHandlerFunc) ConnHandlerFunc

// RawTextHandler handles unstructured text frames when raw text handling is enabled.
type RawTextHandler func(ctx context.Context, session *Session, text string) error

// RawBinaryHandler handles unstructured binary frames.
type RawBinaryHandler func(ctx context.Context, session *Session, data []byte) error

// BinaryOpcodeHandler handles binary frames dispatched by a 16-bit binary opcode.
type BinaryOpcodeHandler func(ctx context.Context, session *Session, op uint16, payload []byte) error

// Context carries per-message state, route parameters, request-scoped context,
// and reply helpers for a routed WebSocket message or RPC call.
type Context struct {
	ctx          context.Context
	session      *Session
	conn         *Conn
	envelope     Envelope
	params       map[string]string
	ResponseMeta map[string]string
	replied      *atomic.Bool
	startTime    time.Time
}

// NewContext creates a new message Context.
func NewContext(ctx context.Context, session *Session, conn *Conn, env Envelope, params map[string]string) *Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return &Context{
		ctx:       ctx,
		session:   session,
		conn:      conn,
		envelope:  env,
		params:    params,
		replied:   &atomic.Bool{},
		startTime: time.Now(),
	}
}

// Context returns the request-scoped context.Context (cancelled on connection close,
// message timeout, or remote KindCancel frame).
func (c *Context) Context() context.Context {
	return c.ctx
}

// WithContext returns a shallow copy of Context with ctx replaced.
func (c *Context) WithContext(ctx context.Context) *Context {
	if ctx == nil {
		return c
	}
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

// SetResponseMeta attaches a key/value header to the outbound response Envelope.
func (c *Context) SetResponseMeta(key, val string) {
	if c == nil || key == "" {
		return
	}
	if c.ResponseMeta == nil {
		c.ResponseMeta = make(map[string]string)
	}
	c.ResponseMeta[key] = val
}

// Session returns the Session associated with the message.
func (c *Context) Session() *Session {
	return c.session
}

// Conn returns the underlying low-level WebSocket Conn.
func (c *Context) Conn() *Conn {
	if c.conn != nil {
		return c.conn
	}
	if c.session != nil {
		return c.session.Conn()
	}
	return nil
}

// Envelope returns the decoded application Envelope.
func (c *Context) Envelope() Envelope {
	return c.envelope
}

// Route returns the matched target route name.
func (c *Context) Route() string {
	return c.envelope.Route
}

// RequestID returns the correlation ID for RPC requests.
func (c *Context) RequestID() string {
	return c.envelope.ID
}

// Kind returns the message kind (e.g., KindEvent, KindRequest).
func (c *Context) Kind() MessageKind {
	return c.envelope.Kind
}

// Param returns a named route parameter extracted from the route pattern.
func (c *Context) Param(name string) string {
	if c.params == nil {
		return ""
	}
	return c.params[name]
}

// Params returns a copy of all extracted route parameters.
func (c *Context) Params() map[string]string {
	if len(c.params) == 0 {
		return nil
	}
	out := make(map[string]string, len(c.params))
	for k, v := range c.params {
		out[k] = v
	}
	return out
}

// Bind decodes the JSON payload of the message into dest.
func (c *Context) Bind(dest any) error {
	return c.envelope.DecodePayload(dest)
}

// Reply sends a correlated RPC response (or event acknowledgment) back to the caller.
func (c *Context) Reply(status int, payload any) error {
	c.replied.Store(true)
	resp, err := NewResponseEnvelope(c.envelope.ID, c.envelope.Route, status, payload)
	if err != nil {
		return err
	}
	if len(c.ResponseMeta) > 0 {
		resp.Meta = make(map[string]string, len(c.ResponseMeta))
		for k, v := range c.ResponseMeta {
			resp.Meta[k] = v
		}
	}
	return c.sendEnvelope(resp)
}

// ReplyError sends a structured error response correlated to the current message ID.
func (c *Context) ReplyError(status int, code ErrorCode, message string) error {
	c.replied.Store(true)
	resp := NewErrorEnvelope(c.envelope.ID, c.envelope.Route, status, code, message)
	return c.sendEnvelope(resp)
}

// SendEvent sends an outbound event Envelope on the current connection.
func (c *Context) SendEvent(route string, payload any) error {
	env, err := NewEventEnvelope(route, payload)
	if err != nil {
		return err
	}
	return c.sendEnvelope(env)
}

// Replied reports whether Reply or ReplyError has already been invoked on this Context.
func (c *Context) Replied() bool {
	return c.replied.Load()
}

func (c *Context) sendEnvelope(env Envelope) error {
	if c.session != nil {
		return c.session.SendEnvelope(env)
	}
	if c.conn != nil {
		_, data, err := DefaultJSONCodec().Encode(env)
		if err != nil {
			return err
		}
		return c.conn.WriteText(c.ctx, string(data))
	}
	return ErrClosed
}

type segmentKind uint8

const (
	segStatic segmentKind = iota
	segParam
	segWildcardSingle
	segWildcardMulti
)

type routeSegment struct {
	kind segmentKind
	val  string
}

type compiledPatternRoute struct {
	pattern        string
	normalizedSig  string
	segments       []routeSegment
	staticCount    int
	paramCount     int
	hasMultiWild   bool
	handler        HandlerFunc
}

func splitRouteTokens(route string) []string {
	trimmed := strings.TrimSpace(route)
	trimmed = strings.Trim(trimmed, "/.")
	if trimmed == "" {
		return nil
	}
	var tokens []string
	start := 0
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == '/' || trimmed[i] == '.' {
			if i > start {
				tokens = append(tokens, trimmed[start:i])
			}
			start = i + 1
		}
	}
	if start < len(trimmed) {
		tokens = append(tokens, trimmed[start:])
	}
	return tokens
}

func parseRoutePattern(pattern string) ([]routeSegment, string, bool, error) {
	tokens := splitRouteTokens(pattern)
	if len(tokens) == 0 {
		return nil, "", false, &WSError{Code: CodeRouteConflict, Message: "empty route pattern"}
	}
	segments := make([]routeSegment, 0, len(tokens))
	sigParts := make([]string, 0, len(tokens))
	isPattern := false
	hasMulti := false

	for i, tok := range tokens {
		if hasMulti {
			return nil, "", false, &WSError{
				Code:    CodeRouteConflict,
				Message: fmt.Sprintf("multi-segment wildcard must be the final segment in %q", pattern),
			}
		}
		switch {
		case tok == "**" || tok == "#":
			isPattern = true
			hasMulti = true
			segments = append(segments, routeSegment{kind: segWildcardMulti, val: "*"})
			sigParts = append(sigParts, "**")
		case strings.HasPrefix(tok, "*") && len(tok) > 1:
			isPattern = true
			hasMulti = true
			segments = append(segments, routeSegment{kind: segWildcardMulti, val: tok[1:]})
			sigParts = append(sigParts, "**")
		case tok == "*":
			isPattern = true
			segments = append(segments, routeSegment{kind: segWildcardSingle, val: "*"})
			sigParts = append(sigParts, "*")
		case strings.HasPrefix(tok, ":") && len(tok) > 1:
			isPattern = true
			segments = append(segments, routeSegment{kind: segParam, val: tok[1:]})
			sigParts = append(sigParts, ":param")
		case strings.HasPrefix(tok, "{") && strings.HasSuffix(tok, "}") && len(tok) > 2:
			isPattern = true
			segments = append(segments, routeSegment{kind: segParam, val: tok[1 : len(tok)-1]})
			sigParts = append(sigParts, ":param")
		default:
			segments = append(segments, routeSegment{kind: segStatic, val: tok})
			sigParts = append(sigParts, tok)
		}
		_ = i
	}
	return segments, strings.Join(sigParts, "."), isPattern, nil
}

// Router dispatches incoming WebSocket Envelopes, raw text/binary messages,
// and binary opcodes to registered handlers with deterministic route precedence
// and middleware chains.
type Router struct {
	mu               sync.RWMutex
	frozen           bool
	staticRoutes     map[string]HandlerFunc
	staticNormalized map[string]string
	patternRoutes    []compiledPatternRoute
	middlewares      []MiddlewareFunc
	connMiddlewares  []ConnMiddlewareFunc
	rawTextHandler   RawTextHandler
	rawBinaryHandler RawBinaryHandler
	binaryOpRoutes   map[uint16]BinaryOpcodeHandler
	fallbackHandler  HandlerFunc
}

// NewRouter creates a new WebSocket message Router.
func NewRouter() *Router {
	return &Router{
		staticRoutes:     make(map[string]HandlerFunc),
		staticNormalized: make(map[string]string),
		binaryOpRoutes:   make(map[uint16]BinaryOpcodeHandler),
	}
}

// Use appends message-level middleware executed for every routed Envelope.
func (r *Router) Use(mws ...MiddlewareFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		panic("rawws: cannot add middleware to frozen router")
	}
	r.middlewares = append(r.middlewares, mws...)
}

// UseConn appends connection-level middleware executed when a session starts.
func (r *Router) UseConn(mws ...ConnMiddlewareFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		panic("rawws: cannot add connection middleware to frozen router")
	}
	r.connMiddlewares = append(r.connMiddlewares, mws...)
}

// On registers a handler for pattern. It panics if pattern conflicts with an existing route.
// Use RegisterRoute for non-panicking error return.
func (r *Router) On(pattern string, handler HandlerFunc, mws ...MiddlewareFunc) {
	if err := r.RegisterRoute(pattern, handler, mws...); err != nil {
		panic(err)
	}
}

// RegisterRoute registers a handler for pattern, returning ErrRouteConflict if
// an identical or structurally ambiguous route is already registered.
func (r *Router) RegisterRoute(pattern string, handler HandlerFunc, mws ...MiddlewareFunc) error {
	if handler == nil {
		return &WSError{Code: CodeRouteConflict, Message: "route handler must not be nil"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return &WSError{Code: CodeRouteConflict, Message: "cannot register route on frozen router", Cause: ErrRouteConflict}
	}

	segments, normSig, isPattern, err := parseRoutePattern(pattern)
	if err != nil {
		return err
	}

	wrapped := chainMiddleware(mws, handler)

	if !isPattern {
		exactKey := strings.TrimSpace(pattern)
		if _, exists := r.staticRoutes[exactKey]; exists {
			return &WSError{
				Code:    CodeRouteConflict,
				Message: fmt.Sprintf("duplicate static route %q", pattern),
				Cause:   ErrRouteConflict,
			}
		}
		if prev, exists := r.staticNormalized[normSig]; exists {
			return &WSError{
				Code:    CodeRouteConflict,
				Message: fmt.Sprintf("static route %q conflicts with %q", pattern, prev),
				Cause:   ErrRouteConflict,
			}
		}
		r.staticRoutes[exactKey] = wrapped
		r.staticNormalized[normSig] = exactKey
		return nil
	}

	for _, existing := range r.patternRoutes {
		if existing.normalizedSig == normSig {
			return &WSError{
				Code:    CodeRouteConflict,
				Message: fmt.Sprintf("ambiguous pattern route %q conflicts with %q", pattern, existing.pattern),
				Cause:   ErrRouteConflict,
			}
		}
	}

	staticCount := 0
	paramCount := 0
	hasMulti := false
	for _, seg := range segments {
		switch seg.kind {
		case segStatic:
			staticCount++
		case segParam:
			paramCount++
		case segWildcardMulti:
			hasMulti = true
		}
	}

	r.patternRoutes = append(r.patternRoutes, compiledPatternRoute{
		pattern:       pattern,
		normalizedSig: normSig,
		segments:      segments,
		staticCount:   staticCount,
		paramCount:    paramCount,
		hasMultiWild:  hasMulti,
		handler:       wrapped,
	})

	// Sort pattern routes from most specific to least specific:
	// 1. Non-multi-wildcard before multi-wildcard
	// 2. More static segments first
	// 3. More total segments first
	// 4. More named parameters before anonymous single wildcards
	// 5. Lexicographical pattern tie-breaker for determinism
	sort.SliceStable(r.patternRoutes, func(i, j int) bool {
		a, b := r.patternRoutes[i], r.patternRoutes[j]
		if a.hasMultiWild != b.hasMultiWild {
			return !a.hasMultiWild
		}
		if a.staticCount != b.staticCount {
			return a.staticCount > b.staticCount
		}
		if len(a.segments) != len(b.segments) {
			return len(a.segments) > len(b.segments)
		}
		if a.paramCount != b.paramCount {
			return a.paramCount > b.paramCount
		}
		return a.pattern < b.pattern
	})

	return nil
}

// Group creates a RouteGroup with a shared route prefix and group-scoped middleware.
func (r *Router) Group(prefix string, mws ...MiddlewareFunc) *RouteGroup {
	return &RouteGroup{
		router:      r,
		prefix:      prefix,
		middlewares: append([]MiddlewareFunc(nil), mws...),
	}
}

// OnText registers a handler for raw unstructured text messages.
func (r *Router) OnText(handler RawTextHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rawTextHandler = handler
}

// OnBinary registers a handler for raw unstructured binary messages.
func (r *Router) OnBinary(handler RawBinaryHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rawBinaryHandler = handler
}

// OnBinaryOpcode registers a handler for binary frames prefixed with a 16-bit opcode.
func (r *Router) OnBinaryOpcode(op uint16, handler BinaryOpcodeHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.binaryOpRoutes[op] = handler
}

// Fallback sets the handler invoked when an incoming Envelope's Route does not match any registered route.
func (r *Router) Fallback(handler HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fallbackHandler = handler
}

// Freeze seals the router so no further routes or middlewares can be added.
func (r *Router) Freeze() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frozen = true
}

// Match resolves a route name to a HandlerFunc and extracted parameters.
func (r *Router) Match(route string) (HandlerFunc, map[string]string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	trimmed := strings.TrimSpace(route)
	if h, ok := r.staticRoutes[trimmed]; ok {
		return h, nil, true
	}

	tokens := splitRouteTokens(trimmed)
	if len(tokens) == 0 {
		return nil, nil, false
	}
	normKey := strings.Join(tokens, ".")
	if exactKey, ok := r.staticNormalized[normKey]; ok {
		if h, exists := r.staticRoutes[exactKey]; exists {
			return h, nil, true
		}
	}

	sep := "."
	if strings.Contains(trimmed, "/") {
		sep = "/"
	}
	for _, pr := range r.patternRoutes {
		if params, ok := matchSegments(pr.segments, tokens, sep); ok {
			return pr.handler, params, true
		}
	}
	return nil, nil, false
}

func matchSegments(segs []routeSegment, tokens []string, sep string) (map[string]string, bool) {
	var params map[string]string
	ti := 0
	for si := 0; si < len(segs); si++ {
		seg := segs[si]
		if seg.kind == segWildcardMulti {
			if seg.val != "" && seg.val != "*" {
				if params == nil {
					params = make(map[string]string, 2)
				}
				params[seg.val] = strings.Join(tokens[ti:], sep)
			} else {
				if params == nil {
					params = make(map[string]string, 2)
				}
				params["*"] = strings.Join(tokens[ti:], sep)
			}
			return params, true
		}
		if ti >= len(tokens) {
			return nil, false
		}
		switch seg.kind {
		case segStatic:
			if tokens[ti] != seg.val {
				return nil, false
			}
		case segParam:
			if params == nil {
				params = make(map[string]string, 2)
			}
			params[seg.val] = tokens[ti]
		case segWildcardSingle:
			if params == nil {
				params = make(map[string]string, 2)
			}
			params["*"] = tokens[ti]
		}
		ti++
	}
	if ti != len(tokens) {
		return nil, false
	}
	return params, true
}

// Dispatch executes the matched route (or fallback) wrapped in router-level middlewares.
func (r *Router) Dispatch(ctx *Context) error {
	h, params, ok := r.Match(ctx.Route())
	if ok {
		ctx.params = params
	} else {
		r.mu.RLock()
		fb := r.fallbackHandler
		r.mu.RUnlock()
		if fb != nil {
			h = fb
		} else {
			h = func(c *Context) error {
				if c.Kind() == KindRequest && c.RequestID() != "" {
					return c.ReplyError(404, CodeUnknownRoute, fmt.Sprintf("unknown route %q", c.Route()))
				}
				return &WSError{
					Code:    CodeUnknownRoute,
					Message: fmt.Sprintf("unknown route %q", c.Route()),
					Cause:   ErrUnknownRoute,
				}
			}
		}
	}

	r.mu.RLock()
	mws := r.middlewares
	r.mu.RUnlock()

	finalHandler := chainMiddleware(mws, h)
	return finalHandler(ctx)
}

// RouteGroup scopes route registrations under a common prefix and middleware list.
type RouteGroup struct {
	router      *Router
	prefix      string
	middlewares []MiddlewareFunc
}

// Use appends middleware to the RouteGroup.
func (g *RouteGroup) Use(mws ...MiddlewareFunc) {
	g.middlewares = append(g.middlewares, mws...)
}

// Group creates a nested sub-group.
func (g *RouteGroup) Group(subPrefix string, mws ...MiddlewareFunc) *RouteGroup {
	combinedMws := make([]MiddlewareFunc, 0, len(g.middlewares)+len(mws))
	combinedMws = append(combinedMws, g.middlewares...)
	combinedMws = append(combinedMws, mws...)
	return &RouteGroup{
		router:      g.router,
		prefix:      joinRoutePrefix(g.prefix, subPrefix),
		middlewares: combinedMws,
	}
}

// On registers a route under the group's prefix.
func (g *RouteGroup) On(pattern string, handler HandlerFunc, mws ...MiddlewareFunc) {
	if err := g.RegisterRoute(pattern, handler, mws...); err != nil {
		panic(err)
	}
}

// RegisterRoute registers a route under the group's prefix and returns any conflict error.
func (g *RouteGroup) RegisterRoute(pattern string, handler HandlerFunc, mws ...MiddlewareFunc) error {
	combined := make([]MiddlewareFunc, 0, len(g.middlewares)+len(mws))
	combined = append(combined, g.middlewares...)
	combined = append(combined, mws...)
	fullPattern := joinRoutePrefix(g.prefix, pattern)
	return g.router.RegisterRoute(fullPattern, handler, combined...)
}

func joinRoutePrefix(prefix, pattern string) string {
	p := strings.TrimSpace(prefix)
	s := strings.TrimSpace(pattern)
	if p == "" {
		return s
	}
	if s == "" {
		return p
	}
	sep := "."
	if strings.Contains(p, "/") || strings.Contains(s, "/") {
		sep = "/"
	}
	p = strings.TrimRight(p, "/.")
	s = strings.TrimLeft(s, "/.")
	return p + sep + s
}

func chainMiddleware(mws []MiddlewareFunc, final HandlerFunc) HandlerFunc {
	if len(mws) == 0 {
		return final
	}
	wrapped := final
	for i := len(mws) - 1; i >= 0; i-- {
		mw := mws[i]
		if mw == nil {
			continue
		}
		wrapped = mw(wrapped)
	}
	return wrapped
}

func chainConnMiddleware(mws []ConnMiddlewareFunc, final ConnHandlerFunc) ConnHandlerFunc {
	if len(mws) == 0 {
		return final
	}
	wrapped := final
	for i := len(mws) - 1; i >= 0; i-- {
		mw := mws[i]
		if mw == nil {
			continue
		}
		wrapped = mw(wrapped)
	}
	return wrapped
}

// rpcTracker manages bidirectional in-flight request correlation, bounded pending
// queues, timeouts, and remote request cancellation for both Sessions and Clients.
type rpcTracker struct {
	mu           sync.Mutex
	maxPending   int
	seq          atomic.Uint64
	pending      map[string]chan Envelope
	inFlight     map[string]context.CancelFunc
	lateDraws    atomic.Uint64
	closed       bool
}

func newRPCTracker(maxPending int) *rpcTracker {
	if maxPending <= 0 {
		maxPending = 256
	}
	return &rpcTracker{
		maxPending: maxPending,
		pending:    make(map[string]chan Envelope),
		inFlight:   make(map[string]context.CancelFunc),
	}
}

func (t *rpcTracker) nextID(prefix string) string {
	n := t.seq.Add(1)
	if prefix == "" {
		prefix = "rpc"
	}
	return fmt.Sprintf("%s-%d", prefix, n)
}

func (t *rpcTracker) registerPending(id string) (chan Envelope, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, ErrClosed
	}
	if len(t.pending) >= t.maxPending {
		return nil, &WSError{
			Code:    CodeRateLimited,
			Message: fmt.Sprintf("exceeded maximum pending RPC calls (%d)", t.maxPending),
			Cause:   ErrQueueFull,
		}
	}
	if _, exists := t.pending[id]; exists {
		return nil, &WSError{
			Code:    CodeInvalidEnvelope,
			Message: fmt.Sprintf("duplicate in-flight RPC ID %q", id),
		}
	}
	ch := make(chan Envelope, 1)
	t.pending[id] = ch
	return ch, nil
}

func (t *rpcTracker) removePending(id string) {
	t.mu.Lock()
	delete(t.pending, id)
	t.mu.Unlock()
}

func (t *rpcTracker) resolve(env Envelope) bool {
	if env.ID == "" {
		return false
	}
	t.mu.Lock()
	ch, ok := t.pending[env.ID]
	if ok {
		delete(t.pending, env.ID)
	}
	t.mu.Unlock()
	if !ok {
		t.lateDraws.Add(1)
		return false
	}
	select {
	case ch <- env:
	default:
	}
	return true
}

func (t *rpcTracker) registerInFlight(id string, cancel context.CancelFunc) {
	if id == "" || cancel == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		cancel()
		return
	}
	t.inFlight[id] = cancel
	t.mu.Unlock()
}

func (t *rpcTracker) finishInFlight(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	delete(t.inFlight, id)
	t.mu.Unlock()
}

func (t *rpcTracker) cancelInFlight(id string) bool {
	if id == "" {
		return false
	}
	t.mu.Lock()
	cancel, ok := t.inFlight[id]
	if ok {
		delete(t.inFlight, id)
	}
	t.mu.Unlock()
	if ok && cancel != nil {
		cancel()
		return true
	}
	return false
}

func (t *rpcTracker) closeAll() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	pending := t.pending
	inFlight := t.inFlight
	t.pending = make(map[string]chan Envelope)
	t.inFlight = make(map[string]context.CancelFunc)
	t.mu.Unlock()

	for _, ch := range pending {
		close(ch)
	}
	for _, cancel := range inFlight {
		if cancel != nil {
			cancel()
		}
	}
}

func (t *rpcTracker) pendingCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pending)
}

func (t *rpcTracker) lateResponseCount() uint64 {
	return t.lateDraws.Load()
}
