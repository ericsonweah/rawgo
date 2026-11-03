package router

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TCP routing and framing errors.
var (
	ErrTCPFrameTooLarge = errors.New("router/tcp: frame exceeds MaxFrameBytes")
	ErrTCPInvalidFramer = errors.New("router/tcp: invalid framer configuration")
	ErrTCPClosed        = errors.New("router/tcp: router shutting down or connection closed")
	ErrTCPOverloaded    = errors.New("router/tcp: maximum concurrent connections reached")
)

// TCPFramer defines explicit message framing over a raw TCP byte stream.
// ReadFrame MUST enforce maxFrameBytes before unbounded memory allocation.
type TCPFramer interface {
	ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error)
	WriteFrame(w io.Writer, payload []byte) error
}

// LineFramer frames UTF-8 / ASCII commands delimited by delim (typically '\n'),
// strictly bounding frame length to prevent memory-exhaustion attacks from missing delimiters.
type LineFramer struct {
	Delim   byte
	UseCRLF bool
}

// NewLineFramer constructs a delimiter-based TCPFramer (default '\n' if delim == 0).
func NewLineFramer(delim byte) *LineFramer {
	if delim == 0 {
		delim = '\n'
	}
	return &LineFramer{Delim: delim}
}

// ReadFrame reads up to Delim while strictly enforcing maxFrameBytes before growing buffers.
func (f *LineFramer) ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error) {
	delim := f.Delim
	if delim == 0 {
		delim = '\n'
	}
	if maxFrameBytes <= 0 {
		maxFrameBytes = 1 << 20
	}

	var accum []byte
	for {
		frag, err := r.ReadSlice(delim)
		if err == nil {
			if len(accum)+len(frag)-1 > maxFrameBytes {
				return nil, ErrTCPFrameTooLarge
			}
			var out []byte
			if len(accum) == 0 {
				out = make([]byte, len(frag)-1)
				copy(out, frag[:len(frag)-1])
			} else {
				accum = append(accum, frag[:len(frag)-1]...)
				out = accum
			}
			if delim == '\n' && len(out) > 0 && out[len(out)-1] == '\r' {
				out = out[:len(out)-1]
			}
			return out, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(accum)+len(frag) > maxFrameBytes {
				return nil, ErrTCPFrameTooLarge
			}
			accum = append(accum, frag...)
			continue
		}
		if errors.Is(err, io.EOF) && len(accum) == 0 && len(frag) == 0 {
			return nil, io.EOF
		}
		if errors.Is(err, io.EOF) {
			total := len(accum) + len(frag)
			if total > maxFrameBytes {
				return nil, ErrTCPFrameTooLarge
			}
			accum = append(accum, frag...)
			if delim == '\n' && len(accum) > 0 && accum[len(accum)-1] == '\r' {
				accum = accum[:len(accum)-1]
			}
			return accum, nil
		}
		return nil, err
	}
}

// WriteFrame writes payload followed by '\r\n' (when UseCRLF is true) or Delim.
func (f *LineFramer) WriteFrame(w io.Writer, payload []byte) error {
	delim := f.Delim
	if delim == 0 {
		delim = '\n'
	}
	suffix := []byte{delim}
	if f.UseCRLF && delim == '\n' {
		suffix = []byte{'\r', '\n'}
	}
	buf := make([]byte, len(payload)+len(suffix))
	copy(buf, payload)
	copy(buf[len(payload):], suffix)
	_, err := w.Write(buf)
	return err
}

// LengthPrefixedFramer frames binary or structured payloads using a 2-byte (uint16) or
// 4-byte (uint32) big-endian length header.
type LengthPrefixedFramer struct {
	PrefixBytes int // Must be 2 or 4 (defaults to 4)
}

// NewLengthPrefixedFramer returns a big-endian length-prefixed TCPFramer (2 or 4 byte header).
func NewLengthPrefixedFramer(prefixBytes int) *LengthPrefixedFramer {
	if prefixBytes != 2 && prefixBytes != 4 {
		prefixBytes = 4
	}
	return &LengthPrefixedFramer{PrefixBytes: prefixBytes}
}

// ReadFrame reads the fixed big-endian length header, validates it against maxFrameBytes BEFORE
// allocating the payload slice, and reads the exact frame bytes.
func (f *LengthPrefixedFramer) ReadFrame(r *bufio.Reader, maxFrameBytes int) ([]byte, error) {
	width := f.PrefixBytes
	if width == 0 {
		width = 4
	}
	if width != 2 && width != 4 {
		return nil, ErrTCPInvalidFramer
	}
	if maxFrameBytes <= 0 {
		maxFrameBytes = 1 << 20
	}

	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:width]); err != nil {
		return nil, err
	}

	var frameLen uint64
	if width == 2 {
		frameLen = uint64(binary.BigEndian.Uint16(hdr[:2]))
	} else {
		frameLen = uint64(binary.BigEndian.Uint32(hdr[:4]))
	}
	if frameLen > uint64(maxFrameBytes) {
		return nil, ErrTCPFrameTooLarge
	}

	payload := make([]byte, int(frameLen))
	if frameLen > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, err
		}
	}
	return payload, nil
}

// WriteFrame writes a 2- or 4-byte big-endian length header followed by payload.
func (f *LengthPrefixedFramer) WriteFrame(w io.Writer, payload []byte) error {
	width := f.PrefixBytes
	if width == 0 {
		width = 4
	}
	if width == 2 && len(payload) > 0xFFFF {
		return ErrTCPFrameTooLarge
	}
	buf := make([]byte, width+len(payload))
	if width == 2 {
		binary.BigEndian.PutUint16(buf[:2], uint16(len(payload)))
	} else {
		binary.BigEndian.PutUint32(buf[:4], uint32(len(payload)))
	}
	copy(buf[width:], payload)
	_, err := w.Write(buf)
	return err
}

// NewJSONLinesFramer returns a newline-delimited JSON framer with strict frame size enforcement.
func NewJSONLinesFramer() *LineFramer {
	return &LineFramer{Delim: '\n'}
}

// TCPClassifier extracts a routeable command/opcode key and payload slice from a decoded frame.
type TCPClassifier interface {
	Classify(frame []byte) (routeLine string, payload []byte, err error)
}

// TCPClassifierFunc adapts an ordinary function to TCPClassifier.
type TCPClassifierFunc func(frame []byte) (string, []byte, error)

// Classify invokes fn(frame).
func (fn TCPClassifierFunc) Classify(frame []byte) (string, []byte, error) {
	return fn(frame)
}

// CommandLineTCPClassifier treats a UTF-8 frame as a command line (e.g. "KV GET users/42" or "PING")
// for pattern matching against TCPRouter.Route("KV GET :ns/:key", ...).
type CommandLineTCPClassifier struct{}

// Classify trims leading/trailing whitespace and returns the line for token-pattern matching.
func (CommandLineTCPClassifier) Classify(frame []byte) (string, []byte, error) {
	trimmed := bytes.TrimSpace(frame)
	return string(trimmed), trimmed, nil
}

// OpcodeTCPClassifier classifies binary frames by a 1-byte or 2-byte big-endian opcode header.
type OpcodeTCPClassifier struct {
	Width int // 1 or 2 bytes (default 2)
}

// Classify extracts "opcode:<hex>" and returns the remaining binary body.
func (c OpcodeTCPClassifier) Classify(frame []byte) (string, []byte, error) {
	w := c.Width
	if w != 1 && w != 2 {
		w = 2
	}
	if len(frame) < w {
		return "", nil, errors.New("router/tcp: frame shorter than opcode header")
	}
	var op uint16
	if w == 1 {
		op = uint16(frame[0])
	} else {
		op = binary.BigEndian.Uint16(frame[:2])
	}
	return formatOpcodeKey(op), frame[w:], nil
}

// JSONFieldTCPClassifier extracts a string command field (default "type" or "cmd") from JSON frames.
type JSONFieldTCPClassifier struct {
	Field string
}

// Classify unmarshals the top-level routing field and passes the raw JSON frame as payload.
func (c JSONFieldTCPClassifier) Classify(frame []byte) (string, []byte, error) {
	field := c.Field
	if field == "" {
		field = "cmd"
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(frame, &m); err != nil {
		return "", nil, err
	}
	rawVal, ok := m[field]
	if !ok && c.Field == "" {
		rawVal, ok = m["type"]
	}
	if !ok {
		return "", frame, nil
	}
	var cmd string
	if err := json.Unmarshal(rawVal, &cmd); err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(cmd), frame, nil
}

func formatOpcodeKey(op uint16) string {
	const hex = "0123456789abcdef"
	var buf [11]byte
	copy(buf[:7], "opcode:")
	buf[7] = hex[(op>>12)&0xF]
	buf[8] = hex[(op>>8)&0xF]
	buf[9] = hex[(op>>4)&0xF]
	buf[10] = hex[op&0xF]
	return string(buf[:])
}

// TCPSession represents a single stateful TCP connection with thread-safe frame writes and metadata storage.
type TCPSession struct {
	ID         string
	Conn       net.Conn
	framer     TCPFramer
	writeTO    time.Duration
	writeMu    sync.Mutex
	stateMu    sync.RWMutex
	state      map[string]any
	closedFlag atomic.Bool
}

// RemoteAddr returns the remote peer network address.
func (s *TCPSession) RemoteAddr() net.Addr { return s.Conn.RemoteAddr() }

// LocalAddr returns the local listener network address.
func (s *TCPSession) LocalAddr() net.Addr { return s.Conn.LocalAddr() }

// Set stores a connection-scoped value (e.g. authenticated principal, protocol state, tenant ID).
func (s *TCPSession) Set(key string, val any) {
	s.stateMu.Lock()
	if s.state == nil {
		s.state = make(map[string]any)
	}
	s.state[key] = val
	s.stateMu.Unlock()
}

// Get retrieves a connection-scoped value from the session.
func (s *TCPSession) Get(key string) (any, bool) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.state == nil {
		return nil, false
	}
	v, ok := s.state[key]
	return v, ok
}

// Send writes a framed payload over the TCP connection safely under concurrent callers.
func (s *TCPSession) Send(payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeTO > 0 {
		_ = s.Conn.SetWriteDeadline(time.Now().Add(s.writeTO))
	}
	return s.framer.WriteFrame(s.Conn, payload)
}

// SendString writes a framed UTF-8 string response.
func (s *TCPSession) SendString(msg string) error {
	return s.Send([]byte(msg))
}

// SendJSON marshals v as JSON and writes it as a single framed response.
func (s *TCPSession) SendJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Send(data)
}

// Close closes the underlying net.Conn once.
func (s *TCPSession) Close() error {
	s.closedFlag.Store(true)
	return s.Conn.Close()
}

// TCPContext carries context, session state, extracted command parameters, and frame bytes to a TCPHandlerFunc.
type TCPContext struct {
	ctx       context.Context
	Session   *TCPSession
	RouteLine string
	Frame     []byte
	Payload   []byte
	Params    Params
}

// Context returns the per-frame context.Context.
func (c *TCPContext) Context() context.Context { return c.ctx }

// WithContext returns a shallow copy of TCPContext with ctx replaced.
func (c *TCPContext) WithContext(ctx context.Context) *TCPContext {
	cp := *c
	cp.ctx = ctx
	return &cp
}

// Param returns a named token/path parameter extracted from the command pattern.
func (c *TCPContext) Param(name string) string {
	if c.Params == nil {
		return ""
	}
	return c.Params[name]
}

// DecodeJSON unmarshals the classified Payload into dst.
func (c *TCPContext) DecodeJSON(dst any) error {
	return json.Unmarshal(c.Payload, dst)
}

// TCPHandlerFunc processes a single framed & classified TCP message.
type TCPHandlerFunc func(ctx *TCPContext) error

// TCPMiddleware wraps per-frame TCPHandlerFunc execution.
type TCPMiddleware func(next TCPHandlerFunc) TCPHandlerFunc

// TCPConnMiddleware wraps the connection lifecycle of a TCPSession.
type TCPConnMiddleware func(next func(ctx context.Context, session *TCPSession) error) func(ctx context.Context, session *TCPSession) error

// TCPOptions configures a TCPRouter.
type TCPOptions struct {
	Framer             TCPFramer
	Classifier         TCPClassifier
	MaxFrameBytes      int
	MaxConcurrentConns int
	ReadBufferSize     int
	IdleTimeout        time.Duration
	WriteTimeout       time.Duration
	HandlerTimeout     time.Duration
	PanicHandler       func(ctx *TCPContext, recovered any)
	ErrorHandler       func(ctx *TCPContext, err error)
}

// TCPStats reports operational telemetry for a TCPRouter.
type TCPStats struct {
	ActiveConns     int64
	TotalConns      uint64
	RejectedConns   uint64
	FramesRouted    uint64
	FramingErrors   uint64
	PanicsRecovered uint64
}

type tcpTokenKind uint8

const (
	tcpTokStatic tcpTokenKind = iota
	tcpTokParam
	tcpTokSubSegs // e.g. ":ns/:key" inside a whitespace token
	tcpTokRest    // "*rest" captures remaining raw command text
)

type tcpParsedToken struct {
	kind      tcpTokenKind
	literal   string
	paramName string
	subSegs   []parsedSegment
}

type tcpRouteEntry struct {
	pattern string
	tokens  []tcpParsedToken
	isOp    bool
	opcode  uint16
	handler TCPHandlerFunc
	groupMW []TCPMiddleware
	routeMW []TCPMiddleware
}

type tcpCompiledRoute struct {
	pattern string
	tokens  []tcpParsedToken
	handler TCPHandlerFunc
}

type tcpCompiled struct {
	staticExact map[string]TCPHandlerFunc
	opcodeExact map[uint16]TCPHandlerFunc
	patterns    []*tcpCompiledRoute
	fallback    TCPHandlerFunc
}

// TCPRouter routes framed messages over standard net.Listener and net.Conn byte streams.
type TCPRouter struct {
	mu                 sync.RWMutex
	framer             TCPFramer
	classifier         TCPClassifier
	maxFrameBytes      int
	maxConcurrentConns int
	readBufSize        int
	idleTimeout        time.Duration
	writeTimeout       time.Duration
	handlerTimeout     time.Duration
	panicHandler       func(ctx *TCPContext, recovered any)
	errorHandler       func(ctx *TCPContext, err error)

	connMW       []TCPConnMiddleware
	frameMW      []TCPMiddleware
	onConnect    []func(session *TCPSession) error
	onDisconnect []func(session *TCPSession, err error)

	routes      []*tcpRouteEntry
	fallback    TCPHandlerFunc
	fallbackMW  []TCPMiddleware
	compiledPtr atomic.Pointer[tcpCompiled]

	activeMu     sync.Mutex
	activeConns  map[uint64]net.Conn
	listeners    map[net.Listener]struct{}
	connSeq      atomic.Uint64
	shuttingDown atomic.Bool
	wg           sync.WaitGroup

	activeCount     atomic.Int64
	totalConns      atomic.Uint64
	rejectedConns   atomic.Uint64
	framesRouted    atomic.Uint64
	framingErrors   atomic.Uint64
	panicsRecovered atomic.Uint64
}

// NewTCPRouter constructs a standalone TCP stream router with explicit framing and bounds.
func NewTCPRouter(opts ...TCPOptions) *TCPRouter {
	var o TCPOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	framer := o.Framer
	if framer == nil {
		framer = NewLineFramer('\n')
	}
	classifier := o.Classifier
	if classifier == nil {
		classifier = CommandLineTCPClassifier{}
	}
	maxFrame := o.MaxFrameBytes
	if maxFrame <= 0 {
		maxFrame = 1 << 20 // 1 MiB default
	}
	readBuf := o.ReadBufferSize
	if readBuf <= 0 {
		readBuf = 4096
	}
	return &TCPRouter{
		framer:             framer,
		classifier:         classifier,
		maxFrameBytes:      maxFrame,
		maxConcurrentConns: o.MaxConcurrentConns,
		readBufSize:        readBuf,
		idleTimeout:        o.IdleTimeout,
		writeTimeout:       o.WriteTimeout,
		handlerTimeout:     o.HandlerTimeout,
		panicHandler:       o.PanicHandler,
		errorHandler:       o.ErrorHandler,
		activeConns:        make(map[uint64]net.Conn),
		listeners:          make(map[net.Listener]struct{}),
	}
}

func (tr *TCPRouter) invalidate() {
	tr.compiledPtr.Store(nil)
}

// UseConn registers connection-scoped middlewares.
func (tr *TCPRouter) UseConn(mw ...TCPConnMiddleware) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.connMW = append(tr.connMW, mw...)
}

// Use registers per-frame middlewares applied to all TCP routes and fallback handlers.
func (tr *TCPRouter) Use(mw ...TCPMiddleware) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.frameMW = append(tr.frameMW, mw...)
	tr.invalidate()
}

// OnConnect registers a callback executed when a TCP connection is accepted.
func (tr *TCPRouter) OnConnect(fn func(session *TCPSession) error) {
	if fn == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.onConnect = append(tr.onConnect, fn)
}

// OnDisconnect registers a callback executed when a TCP connection terminates.
func (tr *TCPRouter) OnDisconnect(fn func(session *TCPSession, err error)) {
	if fn == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.onDisconnect = append(tr.onDisconnect, fn)
}

// Route registers a command/token pattern such as "PING", "AUTH :token", "KV GET :ns/:key", or "PUB :topic *payload".
func (tr *TCPRouter) Route(pattern string, handler TCPHandlerFunc, mw ...TCPMiddleware) {
	tr.registerRoute(pattern, false, 0, handler, nil, mw)
}

// OpcodeRoute registers an O(1) binary opcode route for use with OpcodeTCPClassifier.
func (tr *TCPRouter) OpcodeRoute(opcode uint16, handler TCPHandlerFunc, mw ...TCPMiddleware) {
	tr.registerRoute(formatOpcodeKey(opcode), true, opcode, handler, nil, mw)
}

// Fallback registers a handler invoked when a classified frame matches no registered TCP route.
func (tr *TCPRouter) Fallback(handler TCPHandlerFunc, mw ...TCPMiddleware) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.fallback = handler
	tr.fallbackMW = append([]TCPMiddleware(nil), mw...)
	tr.invalidate()
}

// Group creates a command-prefix group (e.g. tr.Group("KV", authMW)).
func (tr *TCPRouter) Group(prefix string, mw ...TCPMiddleware) *TCPGroup {
	return &TCPGroup{
		router: tr,
		prefix: strings.TrimSpace(prefix),
		mw:     append([]TCPMiddleware(nil), mw...),
	}
}

// TCPGroup scopes TCP command patterns under a common command prefix and middleware chain.
type TCPGroup struct {
	router *TCPRouter
	prefix string
	mw     []TCPMiddleware
}

// Group creates a nested TCP command group.
func (g *TCPGroup) Group(prefix string, mw ...TCPMiddleware) *TCPGroup {
	clean := strings.TrimSpace(prefix)
	joined := g.prefix
	if joined == "" {
		joined = clean
	} else if clean != "" {
		joined = joined + " " + clean
	}
	combined := append([]TCPMiddleware(nil), g.mw...)
	combined = append(combined, mw...)
	return &TCPGroup{router: g.router, prefix: joined, mw: combined}
}

// Route registers a command pattern within the TCPGroup.
func (g *TCPGroup) Route(pattern string, handler TCPHandlerFunc, mw ...TCPMiddleware) {
	clean := strings.TrimSpace(pattern)
	full := g.prefix
	if full == "" {
		full = clean
	} else if clean != "" {
		full = full + " " + clean
	}
	g.router.registerRoute(full, false, 0, handler, g.mw, mw)
}

func (tr *TCPRouter) registerRoute(pattern string, isOp bool, op uint16, handler TCPHandlerFunc, groupMW, routeMW []TCPMiddleware) {
	toks := parseTCPCommandPattern(pattern)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.routes = append(tr.routes, &tcpRouteEntry{
		pattern: strings.TrimSpace(pattern),
		tokens:  toks,
		isOp:    isOp,
		opcode:  op,
		handler: handler,
		groupMW: append([]TCPMiddleware(nil), groupMW...),
		routeMW: append([]TCPMiddleware(nil), routeMW...),
	})
	tr.invalidate()
}

func (tr *TCPRouter) ensureCompiled() *tcpCompiled {
	if c := tr.compiledPtr.Load(); c != nil {
		return c
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if c := tr.compiledPtr.Load(); c != nil {
		return c
	}
	comp := &tcpCompiled{
		staticExact: make(map[string]TCPHandlerFunc),
		opcodeExact: make(map[uint16]TCPHandlerFunc),
	}
	if tr.fallback != nil {
		comp.fallback = wrapTCPChain(tr.fallback, tr.frameMW, tr.fallbackMW)
	}
	for _, e := range tr.routes {
		chained := wrapTCPChain(e.handler, tr.frameMW, e.groupMW, e.routeMW)
		if e.isOp {
			comp.opcodeExact[e.opcode] = chained
			comp.staticExact[e.pattern] = chained
			continue
		}
		isPureStatic := len(e.tokens) > 0
		for _, tok := range e.tokens {
			if tok.kind != tcpTokStatic {
				isPureStatic = false
				break
			}
		}
		if isPureStatic && len(e.tokens) == 1 {
			comp.staticExact[e.tokens[0].literal] = chained
			continue
		}
		comp.patterns = append(comp.patterns, &tcpCompiledRoute{
			pattern: e.pattern,
			tokens:  e.tokens,
			handler: chained,
		})
	}
	tr.compiledPtr.Store(comp)
	return comp
}

// Serve accepts incoming connections from ln until ctx is cancelled, Shutdown is called, or ln closes.
func (tr *TCPRouter) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return errors.New("router/tcp: nil net.Listener")
	}
	tr.activeMu.Lock()
	if tr.shuttingDown.Load() {
		tr.activeMu.Unlock()
		return ErrTCPClosed
	}
	tr.listeners[ln] = struct{}{}
	tr.activeMu.Unlock()

	defer func() {
		tr.activeMu.Lock()
		delete(tr.listeners, ln)
		tr.activeMu.Unlock()
	}()

	stopDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-stopDone:
		}
	}()
	defer close(stopDone)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if tr.shuttingDown.Load() || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go func(c net.Conn) {
			_ = tr.HandleConn(ctx, c)
		}(conn)
	}
}

// HandleConn runs connection admission control, lifecycle hooks, framed reads, classification, and route dispatch on conn.
func (tr *TCPRouter) HandleConn(ctx context.Context, conn net.Conn) error {
	if conn == nil {
		return nil
	}
	if tr.shuttingDown.Load() {
		_ = conn.Close()
		return ErrTCPClosed
	}
	if tr.maxConcurrentConns > 0 && tr.activeCount.Load() >= int64(tr.maxConcurrentConns) {
		tr.rejectedConns.Add(1)
		_ = conn.Close()
		return ErrTCPOverloaded
	}

	seq := tr.connSeq.Add(1)
	tr.activeCount.Add(1)
	tr.totalConns.Add(1)
	tr.wg.Add(1)

	tr.activeMu.Lock()
	tr.activeConns[seq] = conn
	tr.activeMu.Unlock()

	defer func() {
		tr.activeMu.Lock()
		delete(tr.activeConns, seq)
		tr.activeMu.Unlock()
		tr.activeCount.Add(-1)
		_ = conn.Close()
		tr.wg.Done()
	}()

	session := &TCPSession{
		ID:      fmt.Sprintf("tcp-%d", seq),
		Conn:    conn,
		framer:  tr.framer,
		writeTO: tr.writeTimeout,
	}

	tr.mu.RLock()
	connMWs := append([]TCPConnMiddleware(nil), tr.connMW...)
	connectHooks := append(([]func(*TCPSession) error)(nil), tr.onConnect...)
	disconnectHooks := append(([]func(*TCPSession, error))(nil), tr.onDisconnect...)
	tr.mu.RUnlock()

	run := func(loopCtx context.Context, sess *TCPSession) error {
		for _, h := range connectHooks {
			if err := h(sess); err != nil {
				return err
			}
		}
		err := tr.frameLoop(loopCtx, sess)
		for _, dh := range disconnectHooks {
			dh(sess, err)
		}
		return err
	}
	for i := len(connMWs) - 1; i >= 0; i-- {
		if connMWs[i] != nil {
			run = connMWs[i](run)
		}
	}
	return run(ctx, session)
}

func (tr *TCPRouter) frameLoop(ctx context.Context, session *TCPSession) error {
	br := bufio.NewReaderSize(session.Conn, tr.readBufSize)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if tr.shuttingDown.Load() {
			return ErrTCPClosed
		}
		if tr.idleTimeout > 0 {
			_ = session.Conn.SetReadDeadline(time.Now().Add(tr.idleTimeout))
		} else if dl, ok := ctx.Deadline(); ok {
			_ = session.Conn.SetReadDeadline(dl)
		}

		frame, err := tr.framer.ReadFrame(br, tr.maxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			tr.framingErrors.Add(1)
			return err
		}

		tr.DispatchFrame(ctx, session, frame)
	}
}

// DispatchFrame classifies and routes an already-framed byte slice on session (useful for unit tests and benchmarks).
func (tr *TCPRouter) DispatchFrame(parentCtx context.Context, session *TCPSession, frame []byte) {
	fCtx := parentCtx
	var cancel context.CancelFunc
	if tr.handlerTimeout > 0 {
		fCtx, cancel = context.WithTimeout(parentCtx, tr.handlerTimeout)
		defer cancel()
	}

	tc := &TCPContext{
		ctx:   fCtx,
		Session: session,
		Frame: frame,
	}

	defer func() {
		if rec := recover(); rec != nil {
			tr.panicsRecovered.Add(1)
			if tr.panicHandler != nil {
				tr.panicHandler(tc, rec)
			}
		}
	}()

	routeLine, payload, err := tr.classifier.Classify(frame)
	if err != nil {
		tr.framingErrors.Add(1)
		if tr.errorHandler != nil {
			tr.errorHandler(tc, err)
		}
		return
	}
	tc.RouteLine = routeLine
	tc.Payload = payload

	comp := tr.ensureCompiled()

	var target TCPHandlerFunc
	// 1. O(1) exact command/opcode lookup when routeLine has no spaces/params.
	if fn, ok := comp.staticExact[routeLine]; ok {
		target = fn
	}

	// 2. Tokenized command pattern lookup.
	if target == nil {
		for _, cand := range comp.patterns {
			if params, rest, ok := matchTCPCommandTokens(cand.tokens, routeLine); ok {
				tc.Params = params
				if rest != "" {
					tc.Payload = []byte(rest)
				}
				target = cand.handler
				break
			}
		}
	}

	// 3. Fallback handler.
	if target == nil {
		target = comp.fallback
	}
	if target == nil {
		return
	}

	tr.framesRouted.Add(1)
	if err := target(tc); err != nil && tr.errorHandler != nil {
		tr.errorHandler(tc, err)
	}
}

// Stats returns operational counters for this TCPRouter.
func (tr *TCPRouter) Stats() TCPStats {
	return TCPStats{
		ActiveConns:     tr.activeCount.Load(),
		TotalConns:      tr.totalConns.Load(),
		RejectedConns:   tr.rejectedConns.Load(),
		FramesRouted:    tr.framesRouted.Load(),
		FramingErrors:   tr.framingErrors.Load(),
		PanicsRecovered: tr.panicsRecovered.Load(),
	}
}

// Shutdown stops accepting new connections, closes active listeners and sockets, and waits for handlers until ctx expires.
func (tr *TCPRouter) Shutdown(ctx context.Context) error {
	tr.shuttingDown.Store(true)

	tr.activeMu.Lock()
	for ln := range tr.listeners {
		_ = ln.Close()
	}
	conns := make([]net.Conn, 0, len(tr.activeConns))
	for _, c := range tr.activeConns {
		conns = append(conns, c)
	}
	tr.activeMu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}

	done := make(chan struct{})
	go func() {
		tr.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wrapTCPChain(base TCPHandlerFunc, groups ...[]TCPMiddleware) TCPHandlerFunc {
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

func parseTCPCommandPattern(pattern string) []tcpParsedToken {
	fields := strings.Fields(strings.TrimSpace(pattern))
	out := make([]tcpParsedToken, 0, len(fields))
	for i, f := range fields {
		switch {
		case strings.HasPrefix(f, "*"):
			name := strings.TrimPrefix(f, "*")
			if name == "" {
				name = "rest"
			}
			out = append(out, tcpParsedToken{kind: tcpTokRest, paramName: name})
			return out
		case strings.HasPrefix(f, ":") && !strings.Contains(f, "/"):
			out = append(out, tcpParsedToken{kind: tcpTokParam, paramName: f[1:]})
		case strings.HasPrefix(f, "{") && strings.HasSuffix(f, "}") && !strings.Contains(f, "/"):
			out = append(out, tcpParsedToken{kind: tcpTokParam, paramName: f[1 : len(f)-1]})
		case strings.Contains(f, "/") && (strings.Contains(f, ":") || strings.Contains(f, "{") || strings.Contains(f, "*")):
			segs, _, _ := parsePatternSegments("/" + strings.TrimPrefix(f, "/"))
			out = append(out, tcpParsedToken{kind: tcpTokSubSegs, subSegs: segs})
		default:
			_ = i
			out = append(out, tcpParsedToken{kind: tcpTokStatic, literal: f})
		}
	}
	return out
}

func matchTCPCommandTokens(tokens []tcpParsedToken, line string) (Params, string, bool) {
	var stack [6]paramKV
	kvs := stack[:0]
	pos := 0
	var capturedRest string

	for _, pt := range tokens {
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
			pos++
		}
		if pt.kind == tcpTokRest {
			if pos > len(line) {
				pos = len(line)
			}
			capturedRest = line[pos:]
			kvs = append(kvs, paramKV{key: pt.paramName, val: capturedRest})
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
		case tcpTokStatic:
			if word != pt.literal {
				return nil, "", false
			}
		case tcpTokParam:
			kvs = append(kvs, paramKV{key: pt.paramName, val: word})
		case tcpTokSubSegs:
			subParams, ok := matchTopicSegments(pt.subSegs, word)
			if !ok {
				return nil, "", false
			}
			for k, v := range subParams {
				kvs = append(kvs, paramKV{key: k, val: v})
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
	p := make(Params, len(kvs))
	for _, kv := range kvs {
		p[kv.key] = kv.val
	}
	return p, capturedRest, true
}
