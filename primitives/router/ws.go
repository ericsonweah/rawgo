package router

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// WebSocket errors.
var (
	ErrWSClosed          = errors.New("router/ws: connection closed")
	ErrWSMessageTooLarge = errors.New("router/ws: frame exceeds maximum message size")
	ErrWSOriginRejected  = errors.New("router/ws: origin not allowed")
	ErrWSProtocolError   = errors.New("router/ws: protocol violation")
	ErrWSOverloaded      = errors.New("router/ws: maximum concurrent connections reached")
)

// WSMessageType identifies a WebSocket data frame payload type.
type WSMessageType uint8

const (
	WSText   WSMessageType = 1
	WSBinary WSMessageType = 2
)

// WSConn abstracts an upgraded WebSocket transport connection so WSRouter remains
// decoupled from concrete wire implementations and easily testable in memory.
type WSConn interface {
	ReadMessage(ctx context.Context) (WSMessageType, []byte, error)
	WriteMessage(ctx context.Context, msgType WSMessageType, payload []byte) error
	Subprotocol() string
	RemoteAddr() string
	Close(code uint16, reason string) error
}

// WSUpgrader performs an HTTP->WebSocket handshake upgrade and returns a WSConn.
type WSUpgrader interface {
	Upgrade(w http.ResponseWriter, r *http.Request, subprotocol string) (WSConn, error)
}

// WSEnvelope represents a decoded structured WebSocket message for event/topic routing.
type WSEnvelope struct {
	Event   string          `json:"type"`
	Topic   string          `json:"topic,omitempty"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// WSCodec decodes incoming text/binary frames into a routeable event key and payload.
type WSCodec interface {
	Decode(msgType WSMessageType, raw []byte) (routeKey string, env WSEnvelope, ok bool)
}

// JSONWSCodec decodes JSON messages of shape {"type":"...", "topic":"...", "id":"...", "payload":...}.
// If "topic" and "type" are both present and distinct, routeKey prefers "topic" when Event is empty,
// or joins "topic.type" if Topic is set and Event does not already start with Topic.
type JSONWSCodec struct{}

// Decode parses a JSON text frame into a routeKey and WSEnvelope.
func (JSONWSCodec) Decode(msgType WSMessageType, raw []byte) (string, WSEnvelope, bool) {
	if msgType != WSText || len(raw) == 0 {
		return "", WSEnvelope{}, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return "", WSEnvelope{}, false
	}
	var env WSEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return "", WSEnvelope{}, false
	}
	key := strings.TrimSpace(env.Event)
	topic := strings.TrimSpace(env.Topic)
	if key == "" && topic != "" {
		key = topic
	} else if key != "" && topic != "" && !strings.HasPrefix(key, topic+".") && !strings.HasPrefix(key, topic+"/") {
		key = topic + "." + key
	}
	if key == "" {
		return "", WSEnvelope{}, false
	}
	return key, env, true
}

// DefaultWSUpgrader implements a zero-dependency RFC 6455 WebSocket handshake upgrader and frame codec.
type DefaultWSUpgrader struct {
	MaxMessageBytes int64
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	AllowedOrigins  []string
	CheckOrigin     func(r *http.Request) bool
}

// Upgrade validates the RFC 6455 handshake, enforces origin checks, hijacks the connection, and returns a WSConn.
func (u *DefaultWSUpgrader) Upgrade(w http.ResponseWriter, r *http.Request, subprotocol string) (WSConn, error) {
	if r.Method != http.MethodGet {
		http.Error(w, "405 method not allowed", http.StatusMethodNotAllowed)
		return nil, fmt.Errorf("%w: method must be GET", ErrWSProtocolError)
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") || !headerContainsToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "400 bad websocket upgrade headers", http.StatusBadRequest)
		return nil, fmt.Errorf("%w: missing Upgrade/Connection headers", ErrWSProtocolError)
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "426 upgrade required", http.StatusUpgradeRequired)
		return nil, fmt.Errorf("%w: unsupported Sec-WebSocket-Version", ErrWSProtocolError)
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	decodedKey, err := base64.StdEncoding.DecodeString(key)
	if key == "" || err != nil || len(decodedKey) != 16 {
		http.Error(w, "400 invalid Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, fmt.Errorf("%w: invalid Sec-WebSocket-Key", ErrWSProtocolError)
	}

	if !u.isOriginAllowed(r) {
		http.Error(w, "403 origin forbidden", http.StatusForbidden)
		return nil, ErrWSOriginRejected
	}

	conn, rw, err := hijackResponseWriter(w)
	if err != nil {
		http.Error(w, "500 hijack unsupported", http.StatusInternalServerError)
		return nil, err
	}

	accept := computeWSAcceptKey(key)
	var resp strings.Builder
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: websocket\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	resp.WriteString("Sec-WebSocket-Accept: ")
	resp.WriteString(accept)
	resp.WriteString("\r\n")
	if subprotocol != "" {
		resp.WriteString("Sec-WebSocket-Protocol: ")
		resp.WriteString(sanitizeHeaderToken(subprotocol))
		resp.WriteString("\r\n")
	}
	resp.WriteString("\r\n")

	if _, err := rw.WriteString(resp.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	maxMsg := u.MaxMessageBytes
	if maxMsg <= 0 {
		maxMsg = 1 << 20 // 1 MiB default
	}
	writeTO := u.WriteTimeout
	if writeTO <= 0 {
		writeTO = 10 * time.Second
	}

	return &rfc6455Conn{
		conn:            conn,
		rw:              rw,
		subprotocol:     subprotocol,
		remoteAddr:      r.RemoteAddr,
		maxMessageBytes: maxMsg,
		readTimeout:     u.ReadTimeout,
		writeTimeout:    writeTO,
	}, nil
}

func (u *DefaultWSUpgrader) isOriginAllowed(r *http.Request) bool {
	if u.CheckOrigin != nil {
		return u.CheckOrigin(r)
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true // Non-browser clients frequently omit Origin.
	}
	if len(u.AllowedOrigins) > 0 {
		for _, allowed := range u.AllowedOrigins {
			if allowed == "*" || strings.EqualFold(strings.TrimSpace(allowed), origin) {
				return true
			}
		}
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(stripHostPort(parsed.Host), stripHostPort(r.Host))
}

func hijackResponseWriter(w http.ResponseWriter) (net.Conn, *bufio.ReadWriter, error) {
	rc := http.NewResponseController(w)
	conn, rw, err := rc.Hijack()
	if err == nil {
		return conn, rw, nil
	}
	if hj, ok := w.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, err
}

func computeWSAcceptKey(clientKey string) string {
	sum := sha1.Sum([]byte(clientKey + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func headerContainsToken(h http.Header, key, tokenLower string) bool {
	for _, line := range h.Values(key) {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), tokenLower) {
				return true
			}
		}
	}
	return false
}

func sanitizeHeaderToken(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
}

type rfc6455Conn struct {
	conn            net.Conn
	rw              *bufio.ReadWriter
	subprotocol     string
	remoteAddr      string
	maxMessageBytes int64
	readTimeout     time.Duration
	writeTimeout    time.Duration
	writeMu         sync.Mutex
	closed          atomic.Bool
}

func (c *rfc6455Conn) Subprotocol() string { return c.subprotocol }
func (c *rfc6455Conn) RemoteAddr() string  { return c.remoteAddr }

func (c *rfc6455Conn) ReadMessage(ctx context.Context) (WSMessageType, []byte, error) {
	var assembled []byte
	var messageOpcode byte
	inFragment := false

	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		if c.readTimeout > 0 {
			_ = c.conn.SetReadDeadline(time.Now().Add(c.readTimeout))
		} else if dl, ok := ctx.Deadline(); ok {
			_ = c.conn.SetReadDeadline(dl)
		} else {
			_ = c.conn.SetReadDeadline(time.Time{})
		}

		var hdr [2]byte
		if _, err := io.ReadFull(c.rw, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return 0, nil, ErrWSClosed
			}
			return 0, nil, err
		}

		fin := (hdr[0] & 0x80) != 0
		rsv := hdr[0] & 0x70
		opcode := hdr[0] & 0x0F
		masked := (hdr[1] & 0x80) != 0
		payloadLen := int64(hdr[1] & 0x7F)

		if rsv != 0 {
			_ = c.Close(1002, "nonzero RSV bits unsupported")
			return 0, nil, fmt.Errorf("%w: nonzero RSV bits", ErrWSProtocolError)
		}
		// RFC 6455 Section 5.1: client-to-server frames MUST be masked.
		if !masked {
			_ = c.Close(1002, "client frames must be masked")
			return 0, nil, fmt.Errorf("%w: unmasked client frame", ErrWSProtocolError)
		}

		switch payloadLen {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.rw, ext[:]); err != nil {
				return 0, nil, err
			}
			payloadLen = int64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.rw, ext[:]); err != nil {
				return 0, nil, err
			}
			u := binary.BigEndian.Uint64(ext[:])
			if u > uint64(c.maxMessageBytes) {
				_ = c.Close(1009, "message too big")
				return 0, nil, ErrWSMessageTooLarge
			}
			payloadLen = int64(u)
		}

		if opcode >= 0x8 && (!fin || payloadLen > 125) {
			_ = c.Close(1002, "invalid control frame")
			return 0, nil, fmt.Errorf("%w: fragmented or oversized control frame", ErrWSProtocolError)
		}
		if payloadLen+int64(len(assembled)) > c.maxMessageBytes {
			_ = c.Close(1009, "message too big")
			return 0, nil, ErrWSMessageTooLarge
		}

		var maskKey [4]byte
		if _, err := io.ReadFull(c.rw, maskKey[:]); err != nil {
			return 0, nil, err
		}

		frameBuf := make([]byte, payloadLen)
		if payloadLen > 0 {
			if _, err := io.ReadFull(c.rw, frameBuf); err != nil {
				return 0, nil, err
			}
			for i := range frameBuf {
				frameBuf[i] ^= maskKey[i&3]
			}
		}

		switch opcode {
		case 0x8: // Close
			code := uint16(1000)
			if len(frameBuf) >= 2 {
				code = binary.BigEndian.Uint16(frameBuf[:2])
			}
			_ = c.Close(code, "")
			return 0, nil, ErrWSClosed
		case 0x9: // Ping -> reply Pong
			_ = c.writeFrame(ctx, 0xA, frameBuf)
			continue
		case 0xA: // Pong -> ignore and read next frame
			continue
		case 0x1, 0x2: // Text or Binary start
			if inFragment {
				_ = c.Close(1002, "unexpected data opcode during fragmentation")
				return 0, nil, fmt.Errorf("%w: unexpected data opcode during fragmentation", ErrWSProtocolError)
			}
			if fin {
				if opcode == 0x1 {
					return WSText, frameBuf, nil
				}
				return WSBinary, frameBuf, nil
			}
			inFragment = true
			messageOpcode = opcode
			assembled = append(assembled[:0], frameBuf...)
		case 0x0: // Continuation
			if !inFragment {
				_ = c.Close(1002, "unexpected continuation frame")
				return 0, nil, fmt.Errorf("%w: unexpected continuation frame", ErrWSProtocolError)
			}
			assembled = append(assembled, frameBuf...)
			if fin {
				out := assembled
				assembled = nil
				inFragment = false
				if messageOpcode == 0x1 {
					return WSText, out, nil
				}
				return WSBinary, out, nil
			}
		default:
			_ = c.Close(1002, "unknown opcode")
			return 0, nil, fmt.Errorf("%w: unknown opcode 0x%x", ErrWSProtocolError, opcode)
		}
	}
}

func (c *rfc6455Conn) WriteMessage(ctx context.Context, msgType WSMessageType, payload []byte) error {
	if c.closed.Load() {
		return ErrWSClosed
	}
	opcode := byte(0x1)
	if msgType == WSBinary {
		opcode = 0x2
	}
	return c.writeFrame(ctx, opcode, payload)
}

func (c *rfc6455Conn) writeFrame(ctx context.Context, opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if dl, ok := ctx.Deadline(); ok {
		_ = c.conn.SetWriteDeadline(dl)
	} else if c.writeTimeout > 0 {
		_ = c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}

	var hdr [10]byte
	hdr[0] = 0x80 | (opcode & 0x0F)
	hdrLen := 2
	n := len(payload)
	switch {
	case n <= 125:
		hdr[1] = byte(n)
	case n <= 65535:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hdrLen = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hdrLen = 10
	}

	if _, err := c.conn.Write(hdr[:hdrLen]); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *rfc6455Conn) Close(code uint16, reason string) error {
	if !c.closed.CompareAndSwap(false, true) {
		return c.conn.Close()
	}
	reasonBytes := []byte(reason)
	if len(reasonBytes) > 123 {
		reasonBytes = reasonBytes[:123]
	}
	payload := make([]byte, 2+len(reasonBytes))
	binary.BigEndian.PutUint16(payload[:2], code)
	copy(payload[2:], reasonBytes)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = c.writeFrame(ctx, 0x8, payload)
	cancel()
	return c.conn.Close()
}

// WSSession represents an active upgraded WebSocket connection managed by WSRouter.
type WSSession struct {
	ID              string
	Conn            WSConn
	Request         *http.Request
	HandshakeParams Params
	Principal       any

	stateMu sync.RWMutex
	state   map[string]any
}

// Set stores per-connection state safely across concurrent message handlers.
func (s *WSSession) Set(key string, val any) {
	s.stateMu.Lock()
	if s.state == nil {
		s.state = make(map[string]any)
	}
	s.state[key] = val
	s.stateMu.Unlock()
}

// Get retrieves per-connection state stored on the session.
func (s *WSSession) Get(key string) (any, bool) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.state == nil {
		return nil, false
	}
	v, ok := s.state[key]
	return v, ok
}

// SendJSON serializes v as UTF-8 JSON and sends it over the WebSocket session as a WSText frame.
func (s *WSSession) SendJSON(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Conn.WriteMessage(ctx, WSText, data)
}

// WSContext carries context, session state, handshake + event parameters, and decoded payload to a WSHandlerFunc.
type WSContext struct {
	ctx         context.Context
	Session     *WSSession
	MessageType WSMessageType
	RouteKey    string
	Envelope    WSEnvelope
	Raw         []byte
	EventParams Params
}

// Context returns the request/message context.Context.
func (c *WSContext) Context() context.Context { return c.ctx }

// WithContext returns a shallow copy of WSContext with an updated context.Context.
func (c *WSContext) WithContext(ctx context.Context) *WSContext {
	cp := *c
	cp.ctx = ctx
	return &cp
}

// Param looks up an event/topic parameter first, falling back to HTTP handshake path parameters.
func (c *WSContext) Param(name string) string {
	if c.EventParams != nil {
		if v, ok := c.EventParams[name]; ok {
			return v
		}
	}
	if c.Session != nil {
		if c.Session.HandshakeParams != nil {
			if v, ok := c.Session.HandshakeParams[name]; ok {
				return v
			}
		}
		if c.Session.Request != nil {
			return Param(c.Session.Request, name)
		}
	}
	return ""
}

// DecodePayload unmarshals the JSON Envelope.Payload (or Raw frame if Payload is empty) into dst.
func (c *WSContext) DecodePayload(dst any) error {
	if len(c.Envelope.Payload) > 0 {
		return json.Unmarshal(c.Envelope.Payload, dst)
	}
	return json.Unmarshal(c.Raw, dst)
}

// ReplyJSON sends a structured JSON envelope back to the client, preserving correlation ID if present.
func (c *WSContext) ReplyJSON(eventType string, payload any) error {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp := WSEnvelope{
		Event:   eventType,
		ID:      c.Envelope.ID,
		Payload: rawPayload,
	}
	return c.Session.SendJSON(c.ctx, resp)
}

// WSHandlerFunc handles a routed WebSocket message or event.
type WSHandlerFunc func(ctx *WSContext) error

// WSMessageMiddleware wraps a WSHandlerFunc with cross-cutting per-message behavior.
type WSMessageMiddleware func(next WSHandlerFunc) WSHandlerFunc

// WSConnMiddleware wraps the lifecycle of an upgraded WSSession.
type WSConnMiddleware func(next func(ctx context.Context, session *WSSession) error) func(ctx context.Context, session *WSSession) error

// WSOptions configures a WSRouter.
type WSOptions struct {
	Upgrader            WSUpgrader
	Codec               WSCodec
	Subprotocols        []string
	AuthHook            func(r *http.Request) (any, error)
	MaxConcurrentConns  int
	MaxInFlightMessages int // Per-connection concurrent message limit (default 1 = sequential in-order)
	MessageTimeout      time.Duration
	PanicHandler        func(ctx *WSContext, recovered any)
	ErrorHandler        func(ctx *WSContext, err error)
}

// WSStats reports live operational counters for a WSRouter.
type WSStats struct {
	ActiveConns      int64
	TotalUpgrades    uint64
	RejectedUpgrades uint64
	MessagesRouted   uint64
	PanicsRecovered  uint64
	OverloadDrops    uint64
}

type wsEventRoute struct {
	rawPattern  string
	subprotocol string
	segments    []parsedSegment
	handler     WSHandlerFunc
	routeMW     []WSMessageMiddleware
}

type wsCompiledEvent struct {
	subprotocol string
	segments    []parsedSegment
	handler     WSHandlerFunc
}

type wsCompiled struct {
	staticEvents map[string][]*wsCompiledEvent
	dynEvents    []*wsCompiledEvent
	binOpcodes   map[uint16]WSHandlerFunc
	textHandler  WSHandlerFunc
	binHandler   WSHandlerFunc
	fallback     WSHandlerFunc
}

// WSRouter coordinates HTTP->WebSocket handshake upgrades, connection lifecycle hooks,
// subprotocol negotiation, and hierarchical message/event/topic routing.
type WSRouter struct {
	mu                  sync.RWMutex
	upgrader            WSUpgrader
	codec               WSCodec
	subprotocols        []string
	authHook            func(r *http.Request) (any, error)
	maxConns            int
	maxInFlightMessages int
	messageTimeout      time.Duration
	panicHandler        func(ctx *WSContext, recovered any)
	errorHandler        func(ctx *WSContext, err error)

	connMW       []WSConnMiddleware
	msgMW        []WSMessageMiddleware
	onConnect    []func(session *WSSession) error
	onDisconnect []func(session *WSSession, err error)

	eventRoutes  []*wsEventRoute
	binaryOpcode map[uint16]WSHandlerFunc
	textHandler  WSHandlerFunc
	binHandler   WSHandlerFunc
	fallback     WSHandlerFunc
	compiledPtr  atomic.Pointer[wsCompiled]

	activeConnsMu sync.Mutex
	activeConns   map[uint64]WSConn
	nextConnSeq   atomic.Uint64
	shuttingDown  atomic.Bool
	wg            sync.WaitGroup

	activeCount      atomic.Int64
	totalUpgrades    atomic.Uint64
	rejectedUpgrades atomic.Uint64
	messagesRouted   atomic.Uint64
	panicsRecovered  atomic.Uint64
	overloadDrops    atomic.Uint64
}

// NewWSRouter constructs an independent WebSocket router with safe defaults.
func NewWSRouter(opts ...WSOptions) *WSRouter {
	var o WSOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	upg := o.Upgrader
	if upg == nil {
		upg = &DefaultWSUpgrader{MaxMessageBytes: 1 << 20}
	}
	codec := o.Codec
	if codec == nil {
		codec = JSONWSCodec{}
	}
	maxInFlight := o.MaxInFlightMessages
	if maxInFlight <= 0 {
		maxInFlight = 1 // Default strictly ordered per-connection execution
	}
	return &WSRouter{
		upgrader:            upg,
		codec:               codec,
		subprotocols:        append([]string(nil), o.Subprotocols...),
		authHook:            o.AuthHook,
		maxConns:            o.MaxConcurrentConns,
		maxInFlightMessages: maxInFlight,
		messageTimeout:      o.MessageTimeout,
		panicHandler:        o.PanicHandler,
		errorHandler:        o.ErrorHandler,
		binaryOpcode:        make(map[uint16]WSHandlerFunc),
		activeConns:         make(map[uint64]WSConn),
	}
}

// UseConn registers connection-level middlewares executed once per upgraded WebSocket session.
func (ws *WSRouter) UseConn(mw ...WSConnMiddleware) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.connMW = append(ws.connMW, mw...)
}

func (ws *WSRouter) invalidate() {
	ws.compiledPtr.Store(nil)
}

// Use registers message-level middlewares executed around every dispatched message or event.
func (ws *WSRouter) Use(mw ...WSMessageMiddleware) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.msgMW = append(ws.msgMW, mw...)
	ws.invalidate()
}

// OnConnect registers a hook executed immediately after handshake upgrade succeeds.
func (ws *WSRouter) OnConnect(fn func(session *WSSession) error) {
	if fn == nil {
		return
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.onConnect = append(ws.onConnect, fn)
}

// OnDisconnect registers a hook executed when a WebSocket session closes.
func (ws *WSRouter) OnDisconnect(fn func(session *WSSession, err error)) {
	if fn == nil {
		return
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.onDisconnect = append(ws.onDisconnect, fn)
}

// On registers a handler for a dot- or slash-delimited event/topic pattern
// (e.g. "ping", "room.:roomID.message", "chat/{channel}/typing", "metrics.*").
func (ws *WSRouter) On(pattern string, handler WSHandlerFunc, mw ...WSMessageMiddleware) {
	ws.registerEvent("", pattern, handler, mw)
}

// OnText registers a handler for unstructured WSText messages (when no structured event matches).
func (ws *WSRouter) OnText(handler WSHandlerFunc, mw ...WSMessageMiddleware) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.textHandler = wrapWSMiddleware(handler, mw)
	ws.invalidate()
}

// OnBinary registers a default handler for WSBinary messages.
func (ws *WSRouter) OnBinary(handler WSHandlerFunc, mw ...WSMessageMiddleware) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.binHandler = wrapWSMiddleware(handler, mw)
	ws.invalidate()
}

// OnBinaryOpcode registers a fast O(1) handler for binary frames prefixed with a 2-byte big-endian opcode.
func (ws *WSRouter) OnBinaryOpcode(opcode uint16, handler WSHandlerFunc, mw ...WSMessageMiddleware) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.binaryOpcode[opcode] = wrapWSMiddleware(handler, mw)
	ws.invalidate()
}

// Fallback registers a catch-all handler when an incoming message matches no registered event or frame handler.
func (ws *WSRouter) Fallback(handler WSHandlerFunc, mw ...WSMessageMiddleware) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.fallback = wrapWSMiddleware(handler, mw)
	ws.invalidate()
}

// Group creates a scoped event/topic prefix group (e.g. ws.Group("room.:roomID")).
func (ws *WSRouter) Group(prefix string, mw ...WSMessageMiddleware) *WSGroup {
	return &WSGroup{
		router: ws,
		prefix: strings.Trim(strings.TrimSpace(prefix), "./"),
		mw:     append([]WSMessageMiddleware(nil), mw...),
	}
}

// Subprotocol scopes event registrations to connections that negotiated subprotocol proto.
func (ws *WSRouter) Subprotocol(proto string, fn func(g *WSGroup)) {
	if fn == nil {
		return
	}
	clean := strings.TrimSpace(proto)
	ws.mu.Lock()
	has := false
	for _, p := range ws.subprotocols {
		if strings.EqualFold(p, clean) {
			has = true
			break
		}
	}
	if !has && clean != "" {
		ws.subprotocols = append(ws.subprotocols, clean)
	}
	ws.mu.Unlock()
	fn(&WSGroup{router: ws, subprotocol: clean})
}

func (ws *WSRouter) registerEvent(subproto, pattern string, handler WSHandlerFunc, mw []WSMessageMiddleware) {
	segs := parseTopicPattern(pattern)
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.eventRoutes = append(ws.eventRoutes, &wsEventRoute{
		rawPattern:  pattern,
		subprotocol: subproto,
		segments:    segs,
		handler:     handler,
		routeMW:     append([]WSMessageMiddleware(nil), mw...),
	})
	ws.invalidate()
}

func (ws *WSRouter) ensureCompiled() *wsCompiled {
	if c := ws.compiledPtr.Load(); c != nil {
		return c
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if c := ws.compiledPtr.Load(); c != nil {
		return c
	}
	comp := &wsCompiled{
		staticEvents: make(map[string][]*wsCompiledEvent),
		binOpcodes:   make(map[uint16]WSHandlerFunc, len(ws.binaryOpcode)),
		textHandler:  wrapWSMiddleware(ws.textHandler, ws.msgMW),
		binHandler:   wrapWSMiddleware(ws.binHandler, ws.msgMW),
		fallback:     wrapWSMiddleware(ws.fallback, ws.msgMW),
	}
	for op, fn := range ws.binaryOpcode {
		comp.binOpcodes[op] = wrapWSMiddleware(fn, ws.msgMW)
	}
	for _, er := range ws.eventRoutes {
		chained := wrapWSMiddleware(wrapWSMiddleware(er.handler, er.routeMW), ws.msgMW)
		ce := &wsCompiledEvent{
			subprotocol: er.subprotocol,
			segments:    er.segments,
			handler:     chained,
		}
		isStatic := len(er.segments) > 0
		for _, s := range er.segments {
			if s.kind != segStatic {
				isStatic = false
				break
			}
		}
		if isStatic {
			var kb strings.Builder
			for i, s := range er.segments {
				if i > 0 {
					kb.WriteByte('.')
				}
				kb.WriteString(s.literal)
			}
			key := kb.String()
			comp.staticEvents[key] = append(comp.staticEvents[key], ce)
			if strings.Contains(key, ".") {
				slashKey := strings.ReplaceAll(key, ".", "/")
				comp.staticEvents[slashKey] = append(comp.staticEvents[slashKey], ce)
			}
			continue
		}
		comp.dynEvents = append(comp.dynEvents, ce)
	}
	ws.compiledPtr.Store(comp)
	return comp
}

// WSGroup scopes WebSocket event patterns under a topic prefix, subprotocol, and middleware chain.
type WSGroup struct {
	router      *WSRouter
	prefix      string
	subprotocol string
	mw          []WSMessageMiddleware
}

// Group creates a nested WebSocket topic group.
func (g *WSGroup) Group(prefix string, mw ...WSMessageMiddleware) *WSGroup {
	clean := strings.Trim(strings.TrimSpace(prefix), "./")
	joined := g.prefix
	if joined == "" {
		joined = clean
	} else if clean != "" {
		joined = joined + "." + clean
	}
	combinedMW := append([]WSMessageMiddleware(nil), g.mw...)
	combinedMW = append(combinedMW, mw...)
	return &WSGroup{
		router:      g.router,
		prefix:      joined,
		subprotocol: g.subprotocol,
		mw:          combinedMW,
	}
}

// On registers an event pattern within the WSGroup.
func (g *WSGroup) On(pattern string, handler WSHandlerFunc, mw ...WSMessageMiddleware) {
	clean := strings.Trim(strings.TrimSpace(pattern), "./")
	full := g.prefix
	if full == "" {
		full = clean
	} else if clean != "" {
		full = full + "." + clean
	}
	combinedMW := append([]WSMessageMiddleware(nil), g.mw...)
	combinedMW = append(combinedMW, mw...)
	g.router.registerEvent(g.subprotocol, full, handler, combinedMW)
}

// Handler returns WSRouter as a standard net/http.Handler for mounting on Router or http.ServeMux.
func (ws *WSRouter) Handler() http.Handler {
	return ws
}

// ServeHTTP performs pre-upgrade authentication, concurrency admission control, subprotocol negotiation,
// HTTP 101 WebSocket upgrade, and session message routing.
func (ws *WSRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if ws.shuttingDown.Load() {
		http.Error(w, "503 server shutting down", http.StatusServiceUnavailable)
		ws.rejectedUpgrades.Add(1)
		return
	}

	if ws.maxConns > 0 && ws.activeCount.Load() >= int64(ws.maxConns) {
		http.Error(w, "503 websocket capacity reached", http.StatusServiceUnavailable)
		ws.rejectedUpgrades.Add(1)
		ws.overloadDrops.Add(1)
		return
	}

	var principal any
	if ws.authHook != nil {
		p, err := ws.authHook(r)
		if err != nil {
			http.Error(w, "401 unauthorized", http.StatusUnauthorized)
			ws.rejectedUpgrades.Add(1)
			return
		}
		principal = p
	}

	negotiated := ws.negotiateSubprotocol(r)
	conn, err := ws.upgrader.Upgrade(w, r, negotiated)
	if err != nil {
		ws.rejectedUpgrades.Add(1)
		return
	}

	_ = ws.ServeConn(r.Context(), conn, r, principal)
}

// ServeConn runs the connection lifecycle and message dispatch loop over an already-established WSConn.
func (ws *WSRouter) ServeConn(ctx context.Context, conn WSConn, r *http.Request, principal any) error {
	if ws.shuttingDown.Load() {
		_ = conn.Close(1001, "going away")
		return ErrWSClosed
	}

	seq := ws.nextConnSeq.Add(1)
	ws.activeCount.Add(1)
	ws.totalUpgrades.Add(1)
	ws.wg.Add(1)

	ws.activeConnsMu.Lock()
	ws.activeConns[seq] = conn
	ws.activeConnsMu.Unlock()

	defer func() {
		ws.activeConnsMu.Lock()
		delete(ws.activeConns, seq)
		ws.activeConnsMu.Unlock()
		ws.activeCount.Add(-1)
		ws.wg.Done()
	}()

	var hsParams Params
	if r != nil {
		hsParams = ParamsFromContext(r.Context())
	}

	session := &WSSession{
		ID:              fmt.Sprintf("ws-%d", seq),
		Conn:            conn,
		Request:         r,
		HandshakeParams: hsParams,
		Principal:       principal,
	}

	ws.mu.RLock()
	connMWs := append([]WSConnMiddleware(nil), ws.connMW...)
	connectHooks := append(([]func(*WSSession) error)(nil), ws.onConnect...)
	disconnectHooks := append(([]func(*WSSession, error))(nil), ws.onDisconnect...)
	ws.mu.RUnlock()

	runLoop := func(loopCtx context.Context, sess *WSSession) error {
		for _, hook := range connectHooks {
			if err := hook(sess); err != nil {
				_ = sess.Conn.Close(1008, "connection rejected")
				return err
			}
		}
		loopErr := ws.readPump(loopCtx, sess)
		for _, dhook := range disconnectHooks {
			dhook(sess, loopErr)
		}
		return loopErr
	}

	for i := len(connMWs) - 1; i >= 0; i-- {
		if connMWs[i] != nil {
			runLoop = connMWs[i](runLoop)
		}
	}

	err := runLoop(ctx, session)
	_ = conn.Close(1000, "")
	if errors.Is(err, ErrWSClosed) {
		return nil
	}
	return err
}

func (ws *WSRouter) readPump(ctx context.Context, session *WSSession) error {
	if ws.maxInFlightMessages <= 1 {
		for {
			msgType, raw, err := session.Conn.ReadMessage(ctx)
			if err != nil {
				return err
			}
			ws.dispatchFrame(ctx, session, msgType, raw)
		}
	}

	sem := make(chan struct{}, ws.maxInFlightMessages)
	var msgWG sync.WaitGroup
	defer msgWG.Wait()

	for {
		msgType, raw, err := session.Conn.ReadMessage(ctx)
		if err != nil {
			return err
		}
		select {
		case sem <- struct{}{}:
			msgWG.Add(1)
			go func(mt WSMessageType, payload []byte) {
				defer func() {
					<-sem
					msgWG.Done()
				}()
				ws.dispatchFrame(ctx, session, mt, payload)
			}(msgType, raw)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// DispatchMessage routes a single decoded or raw WebSocket frame on session (ideal for in-memory tests and benchmarks).
func (ws *WSRouter) DispatchMessage(ctx context.Context, session *WSSession, msgType WSMessageType, raw []byte) {
	ws.dispatchFrame(ctx, session, msgType, raw)
}

func (ws *WSRouter) dispatchFrame(parentCtx context.Context, session *WSSession, msgType WSMessageType, raw []byte) {
	msgCtx := parentCtx
	var cancel context.CancelFunc
	if ws.messageTimeout > 0 {
		msgCtx, cancel = context.WithTimeout(parentCtx, ws.messageTimeout)
		defer cancel()
	}

	wsc := &WSContext{
		ctx:         msgCtx,
		Session:     session,
		MessageType: msgType,
		Raw:         raw,
	}

	defer func() {
		if rec := recover(); rec != nil {
			ws.panicsRecovered.Add(1)
			if ws.panicHandler != nil {
				ws.panicHandler(wsc, rec)
			}
		}
	}()

	comp := ws.ensureCompiled()

	var target WSHandlerFunc
	var subproto string
	if session != nil && session.Conn != nil {
		subproto = session.Conn.Subprotocol()
	}

	// 1. Binary opcode dispatch when configured.
	if msgType == WSBinary && len(raw) >= 2 && len(comp.binOpcodes) > 0 {
		op := binary.BigEndian.Uint16(raw[:2])
		if fn, ok := comp.binOpcodes[op]; ok {
			wsc.RouteKey = formatOpcodeKey(op)
			wsc.Raw = raw[2:]
			target = fn
		}
	}

	// 2. Structured event/topic routing via WSCodec.
	if target == nil && ws.codec != nil {
		if key, env, ok := ws.codec.Decode(msgType, raw); ok {
			wsc.RouteKey = key
			wsc.Envelope = env
			if candidates, hasStatic := comp.staticEvents[key]; hasStatic {
				for _, ce := range candidates {
					if ce.subprotocol == "" || strings.EqualFold(ce.subprotocol, subproto) {
						target = ce.handler
						break
					}
				}
			}
			if target == nil {
				for _, ce := range comp.dynEvents {
					if ce.subprotocol != "" && !strings.EqualFold(ce.subprotocol, subproto) {
						continue
					}
					if params, matched := matchTopicSegments(ce.segments, key); matched {
						wsc.EventParams = params
						target = ce.handler
						break
					}
				}
			}
		}
	}

	// 3. Raw frame type handlers (OnText / OnBinary).
	if target == nil {
		if msgType == WSText && comp.textHandler != nil {
			target = comp.textHandler
		} else if msgType == WSBinary && comp.binHandler != nil {
			target = comp.binHandler
		}
	}

	// 4. Fallback handler.
	if target == nil && comp.fallback != nil {
		target = comp.fallback
	}

	if target == nil {
		return
	}

	ws.messagesRouted.Add(1)
	if err := target(wsc); err != nil && ws.errorHandler != nil {
		ws.errorHandler(wsc, err)
	}
}

func (ws *WSRouter) negotiateSubprotocol(r *http.Request) string {
	ws.mu.RLock()
	supported := ws.subprotocols
	ws.mu.RUnlock()
	if len(supported) == 0 {
		return ""
	}
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, offered := range strings.Split(line, ",") {
			cand := strings.TrimSpace(offered)
			for _, sup := range supported {
				if strings.EqualFold(cand, sup) {
					return sup
				}
			}
		}
	}
	return ""
}

// Stats returns a point-in-time snapshot of WebSocket routing metrics.
func (ws *WSRouter) Stats() WSStats {
	return WSStats{
		ActiveConns:      ws.activeCount.Load(),
		TotalUpgrades:    ws.totalUpgrades.Load(),
		RejectedUpgrades: ws.rejectedUpgrades.Load(),
		MessagesRouted:   ws.messagesRouted.Load(),
		PanicsRecovered:  ws.panicsRecovered.Load(),
		OverloadDrops:    ws.overloadDrops.Load(),
	}
}

// Shutdown marks the router as shutting down, sends Going Away (1001) close frames to all
// active connections, and waits for in-flight handlers until ctx expires.
func (ws *WSRouter) Shutdown(ctx context.Context) error {
	ws.shuttingDown.Store(true)

	ws.activeConnsMu.Lock()
	conns := make([]WSConn, 0, len(ws.activeConns))
	for _, c := range ws.activeConns {
		conns = append(conns, c)
	}
	ws.activeConnsMu.Unlock()

	for _, c := range conns {
		_ = c.Close(1001, "server shutting down")
	}

	done := make(chan struct{})
	go func() {
		ws.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wrapWSMiddleware(base WSHandlerFunc, mws []WSMessageMiddleware) WSHandlerFunc {
	if base == nil || len(mws) == 0 {
		return base
	}
	h := base
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			h = mws[i](h)
		}
	}
	return h
}

func splitTopicTokens(s string) []string {
	var tokens []string
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' || c == '/' || c == ':' && start == -1 {
			// Note: leading ':' in segment like "room.:id" starts a param token after '.' or '/'!
		}
		if c == '.' || c == '/' {
			if start >= 0 {
				tokens = append(tokens, s[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		tokens = append(tokens, s[start:])
	}
	return tokens
}

func parseTopicPattern(pattern string) []parsedSegment {
	tokens := splitTopicTokens(strings.TrimSpace(pattern))
	segs := make([]parsedSegment, 0, len(tokens))
	for _, tok := range tokens {
		switch {
		case tok == "*" || strings.HasPrefix(tok, "*"):
			name := strings.TrimPrefix(tok, "*")
			if name == "" {
				name = "wildcard"
			}
			segs = append(segs, parsedSegment{kind: segWildcard, paramName: name})
		case strings.HasPrefix(tok, ":"):
			segs = append(segs, parsedSegment{kind: segParam, paramName: tok[1:]})
		case strings.HasPrefix(tok, "{") && strings.HasSuffix(tok, "}") && len(tok) >= 3:
			segs = append(segs, parsedSegment{kind: segParam, paramName: tok[1 : len(tok)-1]})
		default:
			segs = append(segs, parsedSegment{kind: segStatic, literal: tok})
		}
	}
	return segs
}

func matchTopicSegments(segs []parsedSegment, key string) (Params, bool) {
	// Zero-split fast scan over '.' and '/' delimiters.
	var stack [6]paramKV
	kvs := stack[:0]
	pos := 0
	for i, seg := range segs {
		for pos < len(key) && (key[pos] == '.' || key[pos] == '/') {
			pos++
		}
		if seg.kind == segWildcard {
			rem := ""
			if pos < len(key) {
				rem = key[pos:]
			}
			kvs = append(kvs, paramKV{key: seg.paramName, val: rem})
			pos = len(key)
			break
		}
		if pos >= len(key) {
			return nil, false
		}
		end := pos
		for end < len(key) && key[end] != '.' && key[end] != '/' {
			end++
		}
		tok := key[pos:end]
		pos = end
		switch seg.kind {
		case segStatic:
			if tok != seg.literal {
				return nil, false
			}
		case segParam:
			kvs = append(kvs, paramKV{key: seg.paramName, val: tok})
		}
		_ = i
	}
	for pos < len(key) && (key[pos] == '.' || key[pos] == '/') {
		pos++
	}
	if pos != len(key) {
		return nil, false
	}
	if len(kvs) == 0 {
		return nil, true
	}
	p := make(Params, len(kvs))
	for _, kv := range kvs {
		p[kv.key] = kv.val
	}
	return p, true
}
