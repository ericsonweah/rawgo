package router

import (
	"bytes"
	"container/list"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// UDP routing errors.
var (
	ErrUDPPacketTooLarge      = errors.New("router/udp: datagram exceeds MaxPayloadBytes")
	ErrUDPAmplificationLimit  = errors.New("router/udp: response exceeds anti-amplification ratio")
	ErrUDPClosed              = errors.New("router/udp: dispatcher closed")
	ErrUDPValidationRejected  = errors.New("router/udp: datagram failed ValidationHook")
)

// UDPClassifier extracts a route key and payload slice from a single UDP datagram.
type UDPClassifier interface {
	Classify(packet []byte, addr net.Addr) (routeLine string, payload []byte, err error)
}

// UDPClassifierFunc adapts an ordinary function to UDPClassifier.
type UDPClassifierFunc func(packet []byte, addr net.Addr) (string, []byte, error)

// Classify invokes fn(packet, addr).
func (fn UDPClassifierFunc) Classify(packet []byte, addr net.Addr) (string, []byte, error) {
	return fn(packet, addr)
}

// PrefixUDPClassifier classifies UTF-8 / ASCII datagrams for command/topic pattern matching
// (e.g. "METRIC host.cpu 0.74" or "DISCOVER node-1").
type PrefixUDPClassifier struct{}

// Classify trims outer ASCII whitespace and returns the datagram line.
func (PrefixUDPClassifier) Classify(packet []byte, _ net.Addr) (string, []byte, error) {
	trimmed := bytes.TrimSpace(packet)
	return string(trimmed), trimmed, nil
}

// OpcodeUDPClassifier classifies binary UDP datagrams using an optional magic header and a 1- or 2-byte big-endian opcode.
type OpcodeUDPClassifier struct {
	Magic []byte // Optional required magic prefix bytes
	Width int    // 1 or 2 bytes (default 2)
}

// Classify validates Magic (if set) and extracts a canonical opcode route key.
func (c OpcodeUDPClassifier) Classify(packet []byte, _ net.Addr) (string, []byte, error) {
	w := c.Width
	if w != 1 && w != 2 {
		w = 2
	}
	minLen := len(c.Magic) + w
	if len(packet) < minLen {
		return "", nil, errors.New("router/udp: packet shorter than binary header")
	}
	if len(c.Magic) > 0 && !bytes.Equal(packet[:len(c.Magic)], c.Magic) {
		return "", nil, errors.New("router/udp: magic header mismatch")
	}
	rem := packet[len(c.Magic):]
	var op uint16
	if w == 1 {
		op = uint16(rem[0])
	} else {
		op = binary.BigEndian.Uint16(rem[:2])
	}
	return formatOpcodeKey(op), rem[w:], nil
}

// JSONFieldUDPClassifier classifies JSON datagrams by a top-level string field (default "op" or "type").
type JSONFieldUDPClassifier struct {
	Field string
}

// Classify extracts the routing field and returns packet as the raw JSON payload.
func (c JSONFieldUDPClassifier) Classify(packet []byte, _ net.Addr) (string, []byte, error) {
	field := c.Field
	if field == "" {
		field = "op"
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(packet, &m); err != nil {
		return "", nil, err
	}
	raw, ok := m[field]
	if !ok && c.Field == "" {
		raw, ok = m["type"]
	}
	if !ok {
		return "", packet, nil
	}
	var key string
	if err := json.Unmarshal(raw, &key); err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(key), packet, nil
}

type peerEntry struct {
	key       string
	state     map[string]any
	expiresAt time.Time
	elem      *list.Element
}

// UDPPeerTable is an OPTIONAL, strictly bounded LRU + TTL table for applications that explicitly
// opt into tracking lightweight per-peer state across stateless UDP datagrams.
// By default UDPRouter keeps zero per-peer state so spoofed source addresses cannot exhaust memory.
type UDPPeerTable struct {
	mu       sync.Mutex
	maxPeers int
	ttl      time.Duration
	items    map[string]*peerEntry
	lru      *list.List
}

// NewUDPPeerTable creates a bounded LRU peer state table with capacity maxPeers and entry lifetime ttl.
func NewUDPPeerTable(maxPeers int, ttl time.Duration) *UDPPeerTable {
	if maxPeers <= 0 {
		maxPeers = 1024
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &UDPPeerTable{
		maxPeers: maxPeers,
		ttl:      ttl,
		items:    make(map[string]*peerEntry, minInt(maxPeers, 256)),
		lru:      list.New(),
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Set stores a key/value attribute for peerAddr, evicting the least-recently-used peer if full.
func (pt *UDPPeerTable) Set(peerAddr, key string, val any) {
	now := time.Now()
	pt.mu.Lock()
	defer pt.mu.Unlock()

	if ent, ok := pt.items[peerAddr]; ok {
		ent.expiresAt = now.Add(pt.ttl)
		ent.state[key] = val
		pt.lru.MoveToFront(ent.elem)
		return
	}
	if len(pt.items) >= pt.maxPeers {
		if oldest := pt.lru.Back(); oldest != nil {
			ev := oldest.Value.(*peerEntry)
			pt.lru.Remove(oldest)
			delete(pt.items, ev.key)
		}
	}
	ent := &peerEntry{
		key:       peerAddr,
		state:     map[string]any{key: val},
		expiresAt: now.Add(pt.ttl),
	}
	ent.elem = pt.lru.PushFront(ent)
	pt.items[peerAddr] = ent
}

// Get retrieves an attribute for peerAddr if present and unexpired.
func (pt *UDPPeerTable) Get(peerAddr, key string) (any, bool) {
	now := time.Now()
	pt.mu.Lock()
	defer pt.mu.Unlock()

	ent, ok := pt.items[peerAddr]
	if !ok {
		return nil, false
	}
	if now.After(ent.expiresAt) {
		pt.lru.Remove(ent.elem)
		delete(pt.items, peerAddr)
		return nil, false
	}
	ent.expiresAt = now.Add(pt.ttl)
	pt.lru.MoveToFront(ent.elem)
	v, exists := ent.state[key]
	return v, exists
}

// Len returns the current number of tracked peers in the bounded table.
func (pt *UDPPeerTable) Len() int {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	return len(pt.items)
}

// UDPContext represents a single incoming stateless UDP datagram and its source address.
type UDPContext struct {
	ctx        context.Context
	PacketConn net.PacketConn
	RemoteAddr net.Addr
	RouteLine  string
	Packet     []byte
	Payload    []byte
	Params     Params
	Truncated  bool
	PeerTable  *UDPPeerTable
	maxAmp     int
	writeTO    time.Duration
}

// Context returns the datagram dispatch context.Context.
func (c *UDPContext) Context() context.Context { return c.ctx }

// WithContext returns a shallow copy of UDPContext with ctx replaced.
func (c *UDPContext) WithContext(ctx context.Context) *UDPContext {
	cp := *c
	cp.ctx = ctx
	return &cp
}

// Param retrieves a parameter extracted from a command/topic pattern.
func (c *UDPContext) Param(name string) string {
	if c.Params == nil {
		return ""
	}
	return c.Params[name]
}

// Reply sends a UDP datagram back to RemoteAddr via PacketConn, enforcing optional anti-amplification limits.
func (c *UDPContext) Reply(data []byte) (int, error) {
	if c.PacketConn == nil || c.RemoteAddr == nil {
		return 0, errors.New("router/udp: missing PacketConn or RemoteAddr for Reply")
	}
	if c.maxAmp > 0 && len(c.Packet) > 0 && len(data) > len(c.Packet)*c.maxAmp {
		return 0, ErrUDPAmplificationLimit
	}
	if c.writeTO > 0 {
		_ = c.PacketConn.SetWriteDeadline(time.Now().Add(c.writeTO))
	}
	return c.PacketConn.WriteTo(data, c.RemoteAddr)
}

// ReplyJSON marshals v as JSON and sends it back to RemoteAddr.
func (c *UDPContext) ReplyJSON(v any) (int, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return 0, err
	}
	return c.Reply(b)
}

// UDPHandlerFunc handles a single dispatched UDP datagram.
type UDPHandlerFunc func(ctx *UDPContext) error

// UDPMiddleware wraps per-datagram UDPHandlerFunc execution.
type UDPMiddleware func(next UDPHandlerFunc) UDPHandlerFunc

// UDPOptions configures a UDPRouter.
type UDPOptions struct {
	Classifier               UDPClassifier
	MaxPayloadBytes          int  // Maximum accepted datagram payload (default 65507; e.g. 1472 for MTU-safe protocols)
	AllowTruncated           bool // Deliver truncated payload with Truncated=true instead of dropping oversized packets
	MaxInFlight              int  // 0 or 1 = zero-copy synchronous reader loop; >1 = bounded worker pool
	DropOnOverload           bool // When MaxInFlight > 1 and full, drop packet immediately rather than blocking ReadFrom
	MaxResponseAmplification int  // Optional anti-amplification factor (e.g. 3 limits Reply to 3x request size)
	HandlerTimeout           time.Duration
	WriteTimeout             time.Duration
	SourceFilter             func(addr net.Addr) bool
	ValidationHook           func(packet []byte, addr net.Addr) error
	PeerTable                *UDPPeerTable
	PanicHandler             func(ctx *UDPContext, recovered any)
	ErrorHandler             func(ctx *UDPContext, err error)
}

// UDPStats reports live operational telemetry for a UDPRouter.
type UDPStats struct {
	PacketsReceived  uint64
	PacketsRouted    uint64
	OversizedDropped uint64
	SourceFiltered   uint64
	ValidationFailed uint64
	OverloadDropped  uint64
	PanicsRecovered  uint64
}

type udpRouteEntry struct {
	pattern string
	tokens  []tcpParsedToken
	isOp    bool
	opcode  uint16
	handler UDPHandlerFunc
	groupMW []UDPMiddleware
	routeMW []UDPMiddleware
}

type udpCompiledRoute struct {
	pattern string
	tokens  []tcpParsedToken
	handler UDPHandlerFunc
}

type udpCompiled struct {
	staticExact map[string]UDPHandlerFunc
	opcodeExact map[uint16]UDPHandlerFunc
	patterns    []*udpCompiledRoute
	fallback    UDPHandlerFunc
}

// UDPRouter dispatches connectionless UDP datagrams from standard net.PacketConn instances.
type UDPRouter struct {
	mu               sync.RWMutex
	classifier       UDPClassifier
	maxPayloadBytes  int
	allowTruncated   bool
	maxInFlight      int
	dropOnOverload   bool
	maxAmp           int
	handlerTimeout   time.Duration
	writeTimeout     time.Duration
	sourceFilter     func(addr net.Addr) bool
	validationHook   func(packet []byte, addr net.Addr) error
	peerTable        *UDPPeerTable
	panicHandler     func(ctx *UDPContext, recovered any)
	errorHandler     func(ctx *UDPContext, err error)

	middlewares []UDPMiddleware
	routes      []*udpRouteEntry
	fallback    UDPHandlerFunc
	fallbackMW  []UDPMiddleware
	compiledPtr atomic.Pointer[udpCompiled]

	bufPool sync.Pool

	activeMu     sync.Mutex
	conns        map[net.PacketConn]struct{}
	shuttingDown atomic.Bool
	wg           sync.WaitGroup

	packetsReceived  atomic.Uint64
	packetsRouted    atomic.Uint64
	oversizedDropped atomic.Uint64
	sourceFiltered   atomic.Uint64
	validationFailed atomic.Uint64
	overloadDropped  atomic.Uint64
	panicsRecovered  atomic.Uint64
}

// NewUDPRouter creates a connectionless UDP datagram router with pooled buffers and explicit bounds.
func NewUDPRouter(opts ...UDPOptions) *UDPRouter {
	var o UDPOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	cls := o.Classifier
	if cls == nil {
		cls = PrefixUDPClassifier{}
	}
	maxPayload := o.MaxPayloadBytes
	if maxPayload <= 0 {
		maxPayload = 65507 // Max IPv4 UDP payload bytes
	}
	readCap := maxPayload + 1 // +1 sentinel byte detects oversized/truncated datagrams cleanly
	ur := &UDPRouter{
		classifier:      cls,
		maxPayloadBytes: maxPayload,
		allowTruncated:  o.AllowTruncated,
		maxInFlight:     o.MaxInFlight,
		dropOnOverload:  o.DropOnOverload,
		maxAmp:          o.MaxResponseAmplification,
		handlerTimeout:  o.HandlerTimeout,
		writeTimeout:    o.WriteTimeout,
		sourceFilter:    o.SourceFilter,
		validationHook:  o.ValidationHook,
		peerTable:       o.PeerTable,
		panicHandler:    o.PanicHandler,
		errorHandler:    o.ErrorHandler,
		conns:           make(map[net.PacketConn]struct{}),
	}
	ur.bufPool.New = func() any {
		b := make([]byte, readCap)
		return &b
	}
	return ur
}

func (ur *UDPRouter) invalidate() {
	ur.compiledPtr.Store(nil)
}

// Use appends global per-datagram interceptors.
func (ur *UDPRouter) Use(mw ...UDPMiddleware) {
	ur.mu.Lock()
	defer ur.mu.Unlock()
	ur.middlewares = append(ur.middlewares, mw...)
	ur.invalidate()
}

// Route registers a datagram command/topic pattern (e.g. "PING", "METRIC :name *val", "SYNC :region/:node").
func (ur *UDPRouter) Route(pattern string, handler UDPHandlerFunc, mw ...UDPMiddleware) {
	ur.registerRoute(pattern, false, 0, handler, nil, mw)
}

// OpcodeRoute registers an O(1) binary opcode datagram handler for use with OpcodeUDPClassifier.
func (ur *UDPRouter) OpcodeRoute(opcode uint16, handler UDPHandlerFunc, mw ...UDPMiddleware) {
	ur.registerRoute(formatOpcodeKey(opcode), true, opcode, handler, nil, mw)
}

// Fallback registers a catch-all handler for unmatched UDP datagrams.
func (ur *UDPRouter) Fallback(handler UDPHandlerFunc, mw ...UDPMiddleware) {
	ur.mu.Lock()
	defer ur.mu.Unlock()
	ur.fallback = handler
	ur.fallbackMW = append([]UDPMiddleware(nil), mw...)
	ur.invalidate()
}

// Group creates a prefix-scoped UDP datagram group.
func (ur *UDPRouter) Group(prefix string, mw ...UDPMiddleware) *UDPGroup {
	return &UDPGroup{
		router: ur,
		prefix: strings.TrimSpace(prefix),
		mw:     append([]UDPMiddleware(nil), mw...),
	}
}

// UDPGroup scopes UDP routes under a shared command/topic prefix and interceptor chain.
type UDPGroup struct {
	router *UDPRouter
	prefix string
	mw     []UDPMiddleware
}

// Route registers a pattern within the UDPGroup.
func (g *UDPGroup) Route(pattern string, handler UDPHandlerFunc, mw ...UDPMiddleware) {
	clean := strings.TrimSpace(pattern)
	full := g.prefix
	if full == "" {
		full = clean
	} else if clean != "" {
		full = full + " " + clean
	}
	g.router.registerRoute(full, false, 0, handler, g.mw, mw)
}

func (ur *UDPRouter) registerRoute(pattern string, isOp bool, op uint16, handler UDPHandlerFunc, groupMW, routeMW []UDPMiddleware) {
	toks := parseTCPCommandPattern(pattern)
	ur.mu.Lock()
	defer ur.mu.Unlock()
	ur.routes = append(ur.routes, &udpRouteEntry{
		pattern: strings.TrimSpace(pattern),
		tokens:  toks,
		isOp:    isOp,
		opcode:  op,
		handler: handler,
		groupMW: append([]UDPMiddleware(nil), groupMW...),
		routeMW: append([]UDPMiddleware(nil), routeMW...),
	})
	ur.invalidate()
}

func (ur *UDPRouter) ensureCompiled() *udpCompiled {
	if c := ur.compiledPtr.Load(); c != nil {
		return c
	}
	ur.mu.Lock()
	defer ur.mu.Unlock()
	if c := ur.compiledPtr.Load(); c != nil {
		return c
	}
	comp := &udpCompiled{
		staticExact: make(map[string]UDPHandlerFunc),
		opcodeExact: make(map[uint16]UDPHandlerFunc),
	}
	if ur.fallback != nil {
		comp.fallback = wrapUDPChain(ur.fallback, ur.middlewares, ur.fallbackMW)
	}
	for _, e := range ur.routes {
		chained := wrapUDPChain(e.handler, ur.middlewares, e.groupMW, e.routeMW)
		if e.isOp {
			comp.opcodeExact[e.opcode] = chained
			comp.staticExact[e.pattern] = chained
			continue
		}
		isPureStatic := len(e.tokens) == 1 && e.tokens[0].kind == tcpTokStatic
		if isPureStatic {
			comp.staticExact[e.tokens[0].literal] = chained
			continue
		}
		comp.patterns = append(comp.patterns, &udpCompiledRoute{
			pattern: e.pattern,
			tokens:  e.tokens,
			handler: chained,
		})
	}
	ur.compiledPtr.Store(comp)
	return comp
}

// ServePacketConn reads datagrams from pc using pooled buffers and dispatches them until ctx expires or Shutdown is called.
func (ur *UDPRouter) ServePacketConn(ctx context.Context, pc net.PacketConn) error {
	if pc == nil {
		return errors.New("router/udp: nil net.PacketConn")
	}
	ur.activeMu.Lock()
	if ur.shuttingDown.Load() {
		ur.activeMu.Unlock()
		return ErrUDPClosed
	}
	ur.conns[pc] = struct{}{}
	ur.activeMu.Unlock()

	defer func() {
		ur.activeMu.Lock()
		delete(ur.conns, pc)
		ur.activeMu.Unlock()
	}()

	stopDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = pc.Close()
		case <-stopDone:
		}
	}()
	defer close(stopDone)

	var sem chan struct{}
	if ur.maxInFlight > 1 {
		sem = make(chan struct{}, ur.maxInFlight)
	}

	for {
		bufPtr := ur.bufPool.Get().(*[]byte)
		buf := *bufPtr

		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			ur.bufPool.Put(bufPtr)
			if ur.shuttingDown.Load() || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}

		// Synchronous single-reader fast path (zero extra packet copy).
		if sem == nil {
			ur.wg.Add(1)
			ur.dispatchRaw(ctx, pc, buf[:n], addr)
			ur.wg.Done()
			ur.bufPool.Put(bufPtr)
			continue
		}

		// Bounded concurrent worker dispatch.
		if ur.dropOnOverload {
			select {
			case sem <- struct{}{}:
				ur.wg.Add(1)
				go func(bp *[]byte, size int, peer net.Addr) {
					defer func() {
						ur.bufPool.Put(bp)
						<-sem
						ur.wg.Done()
					}()
					ur.dispatchRaw(ctx, pc, (*bp)[:size], peer)
				}(bufPtr, n, addr)
			default:
				ur.overloadDropped.Add(1)
				ur.bufPool.Put(bufPtr)
			}
		} else {
			select {
			case sem <- struct{}{}:
				ur.wg.Add(1)
				go func(bp *[]byte, size int, peer net.Addr) {
					defer func() {
						ur.bufPool.Put(bp)
						<-sem
						ur.wg.Done()
					}()
					ur.dispatchRaw(ctx, pc, (*bp)[:size], peer)
				}(bufPtr, n, addr)
			case <-ctx.Done():
				ur.bufPool.Put(bufPtr)
				return nil
			}
		}
	}
}

// DispatchPacket validates, classifies, and dispatches a single in-memory datagram (ideal for unit tests and benchmarks).
func (ur *UDPRouter) DispatchPacket(ctx context.Context, pc net.PacketConn, packet []byte, addr net.Addr) {
	ur.dispatchRaw(ctx, pc, packet, addr)
}

func (ur *UDPRouter) dispatchRaw(parentCtx context.Context, pc net.PacketConn, raw []byte, addr net.Addr) {
	ur.packetsReceived.Add(1)

	if ur.sourceFilter != nil && !ur.sourceFilter(addr) {
		ur.sourceFiltered.Add(1)
		return
	}

	truncated := false
	pkt := raw
	if len(raw) > ur.maxPayloadBytes {
		if !ur.allowTruncated {
			ur.oversizedDropped.Add(1)
			return
		}
		truncated = true
		pkt = raw[:ur.maxPayloadBytes]
	}

	if ur.validationHook != nil {
		if err := ur.validationHook(pkt, addr); err != nil {
			ur.validationFailed.Add(1)
			return
		}
	}

	dCtx := parentCtx
	var cancel context.CancelFunc
	if ur.handlerTimeout > 0 {
		dCtx, cancel = context.WithTimeout(parentCtx, ur.handlerTimeout)
		defer cancel()
	}

	uc := &UDPContext{
		ctx:        dCtx,
		PacketConn: pc,
		RemoteAddr: addr,
		Packet:     pkt,
		Truncated:  truncated,
		PeerTable:  ur.peerTable,
		maxAmp:     ur.maxAmp,
		writeTO:    ur.writeTimeout,
	}

	defer func() {
		if rec := recover(); rec != nil {
			ur.panicsRecovered.Add(1)
			if ur.panicHandler != nil {
				ur.panicHandler(uc, rec)
			}
		}
	}()

	routeLine, payload, err := ur.classifier.Classify(pkt, addr)
	if err != nil {
		ur.validationFailed.Add(1)
		if ur.errorHandler != nil {
			ur.errorHandler(uc, err)
		}
		return
	}
	uc.RouteLine = routeLine
	uc.Payload = payload

	comp := ur.ensureCompiled()

	var target UDPHandlerFunc
	if fn, ok := comp.staticExact[routeLine]; ok {
		target = fn
	}
	if target == nil {
		for _, cand := range comp.patterns {
			if params, rest, ok := matchTCPCommandTokens(cand.tokens, routeLine); ok {
				uc.Params = params
				if rest != "" {
					uc.Payload = []byte(rest)
				}
				target = cand.handler
				break
			}
		}
	}
	if target == nil {
		target = comp.fallback
	}
	if target == nil {
		return
	}

	ur.packetsRouted.Add(1)
	if err := target(uc); err != nil && ur.errorHandler != nil {
		ur.errorHandler(uc, err)
	}
}

// Stats returns a point-in-time snapshot of UDP dispatcher telemetry.
func (ur *UDPRouter) Stats() UDPStats {
	return UDPStats{
		PacketsReceived:  ur.packetsReceived.Load(),
		PacketsRouted:    ur.packetsRouted.Load(),
		OversizedDropped: ur.oversizedDropped.Load(),
		SourceFiltered:   ur.sourceFiltered.Load(),
		ValidationFailed: ur.validationFailed.Load(),
		OverloadDropped:  ur.overloadDropped.Load(),
		PanicsRecovered:  ur.panicsRecovered.Load(),
	}
}

// Shutdown closes active PacketConns and waits for in-flight datagram handlers until ctx expires.
func (ur *UDPRouter) Shutdown(ctx context.Context) error {
	ur.shuttingDown.Store(true)

	ur.activeMu.Lock()
	for pc := range ur.conns {
		_ = pc.Close()
	}
	ur.activeMu.Unlock()

	done := make(chan struct{})
	go func() {
		ur.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wrapUDPChain(base UDPHandlerFunc, groups ...[]UDPMiddleware) UDPHandlerFunc {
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
