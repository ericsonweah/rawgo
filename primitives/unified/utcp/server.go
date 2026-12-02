package utcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Conn represents a managed server-side TCP connection with explicit lifecycle ownership,
// serialized frame writes, corruption tainting, peer identity tracking, and direct raw-stream access.
type Conn struct {
	id                  uint64
	raw                 net.Conn
	br                  *bufio.Reader
	framer              Framer
	envelopeMode        bool
	maxFrameBytes       int
	writeTimeout        time.Duration
	maxQueuedWriteBytes int64
	metrics             *MetricsCollector

	writeMu          sync.Mutex
	queuedWriteBytes atomic.Int64
	streamSeq        atomic.Uint32
	tainted          atomic.Bool
	closed           atomic.Bool
	draining         atomic.Bool
	readingFrame     atomic.Bool
	inFlight         atomic.Int64

	inFlightMu      sync.Mutex
	inFlightCancels map[uint64]context.CancelFunc

	identityPtr atomic.Pointer[PeerIdentity]
	stateMu     sync.RWMutex
	state       map[string]any

	captureMu      sync.Mutex
	captureEnabled bool
	capturedBody   []byte
	capturedStatus uint16
	hasCaptured    bool
}

// ID returns the server-unique connection sequence identifier.
func (c *Conn) ID() uint64 { return c.id }

// RawConn returns the underlying net.Conn for direct raw-stream protocol access.
func (c *Conn) RawConn() net.Conn { return c.raw }

// Reader returns the connection's buffered reader.
func (c *Conn) Reader() *bufio.Reader { return c.br }

// RemoteAddr returns the peer's network address.
func (c *Conn) RemoteAddr() net.Addr {
	if c == nil || c.raw == nil {
		return nil
	}
	return c.raw.RemoteAddr()
}

// LocalAddr returns the local listener's network address.
func (c *Conn) LocalAddr() net.Addr {
	if c == nil || c.raw == nil {
		return nil
	}
	return c.raw.LocalAddr()
}

// RemoteIP extracts the peer's IP address string (without port).
func (c *Conn) RemoteIP() string {
	addr := c.RemoteAddr()
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}

// IsEnvelopeMode reports whether this connection uses the RawGo Envelope v1 binary protocol.
func (c *Conn) IsEnvelopeMode() bool {
	return c != nil && c.envelopeMode
}

// IsTainted reports whether a partial write or protocol framing error has corrupted the stream.
func (c *Conn) IsTainted() bool {
	return c != nil && c.tainted.Load()
}

// MarkTainted marks the connection protocol state as corrupted and closes the socket.
func (c *Conn) MarkTainted() {
	if c == nil {
		return
	}
	if c.tainted.CompareAndSwap(false, true) && c.metrics != nil {
		c.metrics.CorruptedConnsEvicted.Add(1)
	}
	_ = c.Close()
}

// TLSConnectionState returns the TLS connection state if the connection is over TLS.
func (c *Conn) TLSConnectionState() (tls.ConnectionState, bool) {
	if c == nil || c.raw == nil {
		return tls.ConnectionState{}, false
	}
	return extractTLSStateFromConn(c.raw)
}

func extractTLSStateFromConn(conn net.Conn) (tls.ConnectionState, bool) {
	for conn != nil {
		if tc, ok := conn.(*tls.Conn); ok {
			st := tc.ConnectionState()
			if st.HandshakeComplete {
				return st, true
			}
		}
		if tp, ok := conn.(interface{ TLSConnectionState() (tls.ConnectionState, bool) }); ok {
			if st, ok := tp.TLSConnectionState(); ok {
				return st, true
			}
		}
		if uw, ok := conn.(interface{ Unwrap() net.Conn }); ok {
			conn = uw.Unwrap()
			continue
		}
		break
	}
	return tls.ConnectionState{}, false
}

// CloseWrite shuts down the writing side of the connection (TCP half-close FIN or TLS CloseNotify)
// when supported by the underlying transport.
func (c *Conn) CloseWrite() error {
	if c == nil || c.raw == nil {
		return ErrClosed
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	cur := c.raw
	for cur != nil {
		if cw, ok := cur.(interface{ CloseWrite() error }); ok {
			return cw.CloseWrite()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return errors.New("utcp: underlying connection does not support CloseWrite")
}

// CloseRead shuts down the reading side of the connection when supported by the underlying transport.
func (c *Conn) CloseRead() error {
	if c == nil || c.raw == nil {
		return ErrClosed
	}
	cur := c.raw
	for cur != nil {
		if cr, ok := cur.(interface{ CloseRead() error }); ok {
			return cr.CloseRead()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return errors.New("utcp: underlying connection does not support CloseRead")
}

// Identity returns the verified PeerIdentity associated with this connection, if any.
func (c *Conn) Identity() *PeerIdentity {
	if c == nil {
		return nil
	}
	return c.identityPtr.Load()
}

// SetIdentity atomically associates a verified PeerIdentity with this connection.
func (c *Conn) SetIdentity(id *PeerIdentity) {
	if c == nil {
		return
	}
	c.identityPtr.Store(id)
}

// Set stores a connection-scoped metadata value.
func (c *Conn) Set(key string, val any) {
	c.stateMu.Lock()
	if c.state == nil {
		c.state = make(map[string]any)
	}
	c.state[key] = val
	c.stateMu.Unlock()
}

// Get retrieves a connection-scoped metadata value.
func (c *Conn) Get(key string) (any, bool) {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if c.state == nil {
		return nil, false
	}
	v, ok := c.state[key]
	return v, ok
}

func (c *Conn) enableResponseCapture() {
	c.captureMu.Lock()
	c.captureEnabled = true
	c.hasCaptured = false
	c.capturedBody = nil
	c.captureMu.Unlock()
}

func (c *Conn) takeCapturedResponse() ([]byte, uint16, bool) {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	c.captureEnabled = false
	if !c.hasCaptured {
		return nil, 0, false
	}
	return c.capturedBody, c.capturedStatus, true
}

// SendFrame writes a single framed message over the connection safely under concurrent callers.
// It serializes writes via writeMu, enforces MaxQueuedWriteBytes backpressure, and marks the
// connection tainted and closed if a partial write occurs.
func (c *Conn) SendFrame(payload []byte) error {
	if c == nil || c.raw == nil || c.closed.Load() {
		return ErrClosed
	}
	if c.tainted.Load() {
		return ErrCorruptedConn
	}

	frameBytes := int64(len(payload))
	if c.maxQueuedWriteBytes > 0 {
		newQueued := c.queuedWriteBytes.Add(frameBytes)
		defer c.queuedWriteBytes.Add(-frameBytes)
		if newQueued > c.maxQueuedWriteBytes {
			if c.metrics != nil {
				c.metrics.QueueFullRejections.Add(1)
			}
			return ErrQueueFull
		}
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.closed.Load() {
		return ErrClosed
	}
	if c.tainted.Load() {
		return ErrCorruptedConn
	}
	if c.writeTimeout > 0 {
		_ = c.raw.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}

	err := c.framer.WriteFrame(c.raw, payload)
	if err != nil {
		if HasErrorCode(err, ErrCodeShortWrite) {
			c.MarkTainted()
		}
		return err
	}
	if c.metrics != nil {
		c.metrics.FramesWritten.Add(1)
		c.metrics.BytesWritten.Add(uint64(len(payload)))
	}
	return nil
}

// SendEnvelope encodes and writes an *Envelope frame safely under concurrent callers.
func (c *Conn) SendEnvelope(env *Envelope) error {
	if c == nil || env == nil {
		return ErrBadRequest
	}
	c.captureMu.Lock()
	if c.captureEnabled && env.Type == MsgResponse {
		c.capturedStatus = env.Status
		c.capturedBody = append([]byte(nil), env.Payload...)
		c.hasCaptured = true
	}
	c.captureMu.Unlock()

	encoded, err := EncodeEnvelope(env, c.maxFrameBytes)
	if err != nil {
		return err
	}
	return c.SendFrame(encoded)
}

// SendPush delivers a server-initiated push message (MsgServerPush) to the connected client.
func (c *Conn) SendPush(route string, payload []byte, meta map[string]string) error {
	if c == nil {
		return ErrClosed
	}
	if c.IsEnvelopeMode() {
		return c.SendEnvelope(&Envelope{
			Version: EnvelopeVersion1,
			Type:    MsgServerPush,
			Route:   route,
			Meta:    meta,
			Payload: payload,
		})
	}
	return c.SendFrame(payload)
}

// SendStream transmits a large io.Reader stream from the server to the connected client in
// bounded chunks (MsgStreamChunk + MsgStreamEnd) without buffering the entire stream in memory.
func (c *Conn) SendStream(ctx context.Context, route string, src io.Reader, chunkSize int) (int64, error) {
	if c == nil || c.raw == nil || c.closed.Load() {
		return 0, ErrClosed
	}
	streamID := c.streamSeq.Add(1)
	return WriteStreamChunks(streamID, route, src, chunkSize, func(env *Envelope) error {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return NewTCPError(ErrCodeCancelled, StageWriteInProgress, "rawtcp: server stream cancelled", err)
			}
		}
		if c.IsEnvelopeMode() {
			return c.SendEnvelope(env)
		}
		return c.SendFrame(env.Payload)
	})
}

func (c *Conn) registerInFlight(corrID uint64, cancel context.CancelFunc) bool {
	if c == nil || corrID == 0 || cancel == nil {
		return true
	}
	c.inFlightMu.Lock()
	defer c.inFlightMu.Unlock()
	if c.inFlightCancels == nil {
		c.inFlightCancels = make(map[uint64]context.CancelFunc)
	}
	if existing, exists := c.inFlightCancels[corrID]; exists && existing == nil {
		// Pre-cancelled by an inline MsgCancel frame before the worker goroutine started.
		delete(c.inFlightCancels, corrID)
		cancel()
		return false
	}
	c.inFlightCancels[corrID] = cancel
	return true
}

func (c *Conn) unregisterInFlight(corrID uint64) {
	if c == nil || corrID == 0 {
		return
	}
	c.inFlightMu.Lock()
	delete(c.inFlightCancels, corrID)
	c.inFlightMu.Unlock()
}

// CancelInFlight cancels an active in-flight request handler on this connection by CorrelationID.
func (c *Conn) CancelInFlight(corrID uint64) bool {
	if c == nil || corrID == 0 {
		return false
	}
	c.inFlightMu.Lock()
	if c.inFlightCancels == nil {
		c.inFlightCancels = make(map[uint64]context.CancelFunc)
	}
	fn, exists := c.inFlightCancels[corrID]
	if exists && fn != nil {
		delete(c.inFlightCancels, corrID)
		c.inFlightMu.Unlock()
		fn()
		return true
	}
	if !exists && len(c.inFlightCancels) < 64 {
		// Record a pre-cancelled tombstone in case the worker goroutine is still starting.
		c.inFlightCancels[corrID] = nil
	}
	c.inFlightMu.Unlock()
	return exists
}

// Close closes the underlying socket idempotently.
func (c *Conn) Close() error {
	if c == nil || c.raw == nil {
		return nil
	}
	if c.closed.CompareAndSwap(false, true) {
		return c.raw.Close()
	}
	return nil
}

// =============================================================================
// Server Configuration and Lifecycle
// =============================================================================

// ServerConfig defines operational, framing, security, and capacity parameters for a TCP Server.
type ServerConfig struct {
	Addr                   string
	Network                string // "tcp", "tcp4", or "tcp6" (default "tcp")
	ProductionMode         bool
	AllowInsecurePlaintext bool
	TLS                    *TLSConfig

	Framer     Framer
	Classifier Classifier
	Codec      Codec
	Router     *Router

	// RawHandler, when non-nil, bypasses the framed message router and gives the application
	// direct raw-stream ownership of each accepted *Conn.
	RawHandler func(ctx context.Context, conn *Conn) error

	MaxConns             int
	MaxConnsPerIP        int
	MaxPendingHandshakes int
	MaxFrameBytes        int
	PreAuthMaxFrameBytes int
	ReadBufferBytes      int
	MaxInFlightPerConn   int
	MaxGlobalInFlight    int
	MaxQueuedWriteBytes  int64

	HandshakeTimeout time.Duration
	IdleTimeout      time.Duration
	FrameReadTimeout time.Duration
	WriteTimeout     time.Duration
	HandlerTimeout   time.Duration

	KeepAliveEnabled bool
	KeepAlivePeriod  time.Duration
	TCPNoDelay       bool

	OnConnect    func(conn *Conn) error
	OnDisconnect func(conn *Conn, err error)
	PanicHandler func(ctx *Context, recovered any)
	ErrorHandler func(ctx *Context, err error)
	EventHook    EventHook
	Metrics      *MetricsCollector
}

// DefaultServerConfig returns a production-sensible baseline ServerConfig.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Addr:                   "127.0.0.1:0",
		Network:                "tcp",
		AllowInsecurePlaintext: true,
		Framer:                 NewEnvelopeFramer(),
		Classifier:             EnvelopeClassifier{},
		Codec:                  JSONCodec{DisallowUnknownFields: true},
		MaxConns:               4096,
		MaxConnsPerIP:          256,
		MaxPendingHandshakes:   256,
		MaxFrameBytes:          1 << 20, // 1 MiB
		PreAuthMaxFrameBytes:   0,       // 0 uses MaxFrameBytes; set >0 to cap pre-auth frame sizes
		ReadBufferBytes:        8192,
		MaxInFlightPerConn:     16,
		MaxGlobalInFlight:      2048,
		MaxQueuedWriteBytes:    4 << 20, // 4 MiB per connection
		HandshakeTimeout:       5 * time.Second,
		IdleTimeout:            60 * time.Second,
		FrameReadTimeout:       10 * time.Second,
		WriteTimeout:           10 * time.Second,
		HandlerTimeout:         30 * time.Second,
		KeepAliveEnabled:       true,
		KeepAlivePeriod:        30 * time.Second,
		TCPNoDelay:             true,
	}
}

// Validate checks ServerConfig for security or resource configuration errors.
func (cfg *ServerConfig) Validate() error {
	if cfg == nil {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: nil ServerConfig", nil)
	}
	if cfg.Network == "" {
		cfg.Network = "tcp"
	}
	switch cfg.Network {
	case "tcp", "tcp4", "tcp6":
	default:
		return NewTCPError(ErrCodeBadRequest, StageNotSent,
			fmt.Sprintf("rawtcp: unsupported network %q (must be tcp, tcp4, or tcp6)", cfg.Network), nil)
	}
	if cfg.ProductionMode && cfg.TLS == nil && !cfg.AllowInsecurePlaintext {
		return NewTCPError(ErrCodeHandshakeFailed, StageNotSent,
			"rawtcp: ProductionMode requires TLSConfig or explicit AllowInsecurePlaintext=true", nil)
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = 1 << 20
	}
	if cfg.PreAuthMaxFrameBytes < 0 || cfg.PreAuthMaxFrameBytes > cfg.MaxFrameBytes {
		cfg.PreAuthMaxFrameBytes = cfg.MaxFrameBytes
	}
	if cfg.ReadBufferBytes <= 0 {
		cfg.ReadBufferBytes = 8192
	}
	if cfg.MaxInFlightPerConn <= 0 {
		cfg.MaxInFlightPerConn = 1
	}
	if cfg.MaxGlobalInFlight == 0 {
		cfg.MaxGlobalInFlight = 2048
	}
	if cfg.Framer == nil {
		cfg.Framer = NewEnvelopeFramer()
	}
	if cfg.Classifier == nil {
		switch cfg.Framer.(type) {
		case *EnvelopeFramer:
			cfg.Classifier = EnvelopeClassifier{}
		default:
			cfg.Classifier = CommandLineClassifier{}
		}
	}
	if cfg.Codec == nil {
		cfg.Codec = JSONCodec{DisallowUnknownFields: true}
	}
	return nil
}

// Server manages TCP listeners, TLS handshakes, connection tracking, per-IP admission control,
// framed/raw dispatch, and cooperative graceful shutdown.
type Server struct {
	cfg     ServerConfig
	router  *Router
	metrics *MetricsCollector
	tlsCfg  *tls.Config
	brPool  sync.Pool

	mu          sync.Mutex
	listeners   map[net.Listener]struct{}
	activeConns map[uint64]*Conn
	connsByIP   map[string]int
	primaryAddr net.Addr

	handshakeSem      chan struct{}
	globalInFlightSem chan struct{}
	connSeq           atomic.Uint64
	shuttingDown      atomic.Bool
	closed            atomic.Bool
	wg                sync.WaitGroup
}

func (s *Server) acquireBufioReader(r io.Reader) *bufio.Reader {
	if v := s.brPool.Get(); v != nil {
		br := v.(*bufio.Reader)
		br.Reset(r)
		return br
	}
	return bufio.NewReaderSize(r, s.cfg.ReadBufferBytes)
}

func (s *Server) releaseBufioReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	s.brPool.Put(br)
}

// NewServer validates cfg and constructs a *Server without opening sockets or starting goroutines.
func NewServer(cfg ServerConfig) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	var tlsCfg *tls.Config
	if cfg.TLS != nil {
		var err error
		tlsCfg, err = cfg.TLS.BuildServerTLS()
		if err != nil {
			return nil, err
		}
	}
	rt := cfg.Router
	if rt == nil {
		rt = NewRouter()
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetricsCollector()
	}
	var hsSem chan struct{}
	if cfg.MaxPendingHandshakes > 0 {
		hsSem = make(chan struct{}, cfg.MaxPendingHandshakes)
	}
	var globalSem chan struct{}
	if cfg.MaxGlobalInFlight > 0 {
		globalSem = make(chan struct{}, cfg.MaxGlobalInFlight)
	}
	return &Server{
		cfg:               cfg,
		router:            rt,
		metrics:           metrics,
		tlsCfg:            tlsCfg,
		listeners:         make(map[net.Listener]struct{}),
		activeConns:       make(map[uint64]*Conn),
		connsByIP:         make(map[string]int),
		handshakeSem:      hsSem,
		globalInFlightSem: globalSem,
	}, nil
}

// Router returns the server's application-level message router.
func (s *Server) Router() *Router { return s.router }

// Metrics returns the server's MetricsCollector.
func (s *Server) Metrics() *MetricsCollector { return s.metrics }

// Addr returns the bound network address of the primary listener once started.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.primaryAddr
}

func (s *Server) emitEvent(ev Event) {
	if s.cfg.EventHook != nil {
		if ev.Timestamp.IsZero() {
			ev.Timestamp = time.Now()
		}
		if len(ev.Meta) > 0 {
			ev.Meta = RedactSensitiveMeta(ev.Meta)
		}
		s.cfg.EventHook(ev)
	}
}

// ListenAndServe binds s.cfg.Addr on s.cfg.Network and serves connections until ctx is cancelled
// or Shutdown is called.
func (s *Server) ListenAndServe(ctx context.Context) error {
	if s.shuttingDown.Load() || s.closed.Load() {
		return ErrClosed
	}
	addr := s.cfg.Addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, s.cfg.Network, addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// Serve accepts incoming connections on ln until ctx is cancelled, Shutdown is called, or ln fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return NewTCPError(ErrCodeBadRequest, StageNotSent, "rawtcp: nil net.Listener", nil)
	}
	s.mu.Lock()
	if s.shuttingDown.Load() || s.closed.Load() {
		s.mu.Unlock()
		_ = ln.Close()
		return ErrClosed
	}
	s.listeners[ln] = struct{}{}
	if s.primaryAddr == nil {
		s.primaryAddr = ln.Addr()
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	s.router.Freeze()
	s.emitEvent(Event{Type: EventServerStarted, RemoteAddr: ln.Addr().String()})

	defer func() {
		s.mu.Lock()
		delete(s.listeners, ln)
		s.mu.Unlock()
	}()

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	var tempDelay time.Duration
	for {
		rawConn, err := ln.Accept()
		if err != nil {
			if s.shuttingDown.Load() || s.closed.Load() || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				if tempDelay == 0 {
					tempDelay = 5 * time.Millisecond
				} else {
					tempDelay *= 2
					if tempDelay > 200*time.Millisecond {
						tempDelay = 200 * time.Millisecond
					}
				}
				time.Sleep(tempDelay)
				continue
			}
			return err
		}
		tempDelay = 0
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			_ = s.handleAcceptedConn(ctx, c)
		}(rawConn)
	}
}

func hasPrebufferedBytes(conn net.Conn) bool {
	for conn != nil {
		if pb, ok := conn.(interface{ PrebufferedBytesRemaining() int }); ok {
			if pb.PrebufferedBytesRemaining() > 0 {
				return true
			}
		}
		if uw, ok := conn.(interface{ Unwrap() net.Conn }); ok {
			conn = uw.Unwrap()
			continue
		}
		break
	}
	return false
}

// HandleConn runs admission control, optional TLS handshake, lifecycle hooks, and message
// dispatch on a caller-supplied net.Conn.
func (s *Server) HandleConn(ctx context.Context, rawConn net.Conn) error {
	return s.HandleConnWithAdmit(ctx, rawConn, nil)
}

// HandleConnWithAdmit runs HandleConn and invokes onAdmitted as soon as rawConn is registered
// in activeConns (or rejected during admission), allowing hitless listener drainers to synchronize
// handoff without racing Shutdown.
func (s *Server) HandleConnWithAdmit(ctx context.Context, rawConn net.Conn, onAdmitted func()) error {
	var once sync.Once
	notify := func() {
		if onAdmitted != nil {
			once.Do(onAdmitted)
		}
	}
	defer notify()

	s.mu.Lock()
	if s.shuttingDown.Load() || s.closed.Load() {
		s.mu.Unlock()
		if rawConn != nil {
			_ = rawConn.Close()
		}
		return ErrClosed
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	return s.handleAcceptedConnWithAdmit(ctx, rawConn, notify)
}

func (s *Server) configureTCPSocket(c net.Conn) {
	for c != nil {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(s.cfg.TCPNoDelay)
			_ = tc.SetKeepAlive(s.cfg.KeepAliveEnabled)
			if s.cfg.KeepAliveEnabled && s.cfg.KeepAlivePeriod > 0 {
				_ = tc.SetKeepAlivePeriod(s.cfg.KeepAlivePeriod)
			}
			return
		}
		if uw, ok := c.(interface{ Unwrap() net.Conn }); ok {
			c = uw.Unwrap()
			continue
		}
		return
	}
}

func extractRemoteIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	h, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return h
}

func (s *Server) handleAcceptedConn(ctx context.Context, rawConn net.Conn) error {
	return s.handleAcceptedConnWithAdmit(ctx, rawConn, nil)
}

func (s *Server) handleAcceptedConnWithAdmit(ctx context.Context, rawConn net.Conn, onAdmitted func()) error {
	if rawConn == nil {
		return nil
	}
	if s.shuttingDown.Load() || s.closed.Load() {
		_ = rawConn.Close()
		return ErrClosed
	}

	s.configureTCPSocket(rawConn)
	remoteIP := extractRemoteIP(rawConn.RemoteAddr())

	// 1. Global and per-IP connection admission control.
	s.mu.Lock()
	if s.shuttingDown.Load() || s.closed.Load() {
		s.mu.Unlock()
		_ = rawConn.Close()
		return ErrClosed
	}
	if s.cfg.MaxConns > 0 && len(s.activeConns) >= s.cfg.MaxConns {
		s.mu.Unlock()
		s.metrics.RejectedConns.Add(1)
		s.emitEvent(Event{Type: EventConnRejected, RemoteAddr: rawConn.RemoteAddr().String(), Error: ErrOverloaded})
		_ = rawConn.Close()
		return ErrOverloaded
	}
	if s.cfg.MaxConnsPerIP > 0 && remoteIP != "" && s.connsByIP[remoteIP] >= s.cfg.MaxConnsPerIP {
		s.mu.Unlock()
		s.metrics.RejectedConns.Add(1)
		s.emitEvent(Event{Type: EventConnRejected, RemoteAddr: rawConn.RemoteAddr().String(), Error: ErrRateLimited})
		_ = rawConn.Close()
		return ErrRateLimited
	}
	id := s.connSeq.Add(1)
	if remoteIP != "" {
		s.connsByIP[remoteIP]++
	}
	_, isEnv := s.cfg.Framer.(*EnvelopeFramer)
	conn := &Conn{
		id:                  id,
		raw:                 rawConn,
		framer:              s.cfg.Framer,
		envelopeMode:        isEnv,
		maxFrameBytes:       s.cfg.MaxFrameBytes,
		writeTimeout:        s.cfg.WriteTimeout,
		maxQueuedWriteBytes: s.cfg.MaxQueuedWriteBytes,
		metrics:             s.metrics,
	}
	if hasPrebufferedBytes(rawConn) {
		conn.readingFrame.Store(true)
	}
	s.activeConns[id] = conn
	s.mu.Unlock()
	if onAdmitted != nil {
		onAdmitted()
	}

	s.metrics.ActiveConns.Add(1)
	s.metrics.TotalConns.Add(1)

	defer func() {
		s.mu.Lock()
		delete(s.activeConns, id)
		if remoteIP != "" {
			s.connsByIP[remoteIP]--
			if s.connsByIP[remoteIP] <= 0 {
				delete(s.connsByIP, remoteIP)
			}
		}
		s.mu.Unlock()
		s.metrics.ActiveConns.Add(-1)
		_ = conn.Close()
	}()

	// 2. Bounded pending-handshake admission & TLS handshake with strict HandshakeTimeout.
	if st, alreadyTLS := extractTLSStateFromConn(rawConn); alreadyTLS {
		if idInfo := ExtractTLSIdentity(st); idInfo != nil {
			conn.SetIdentity(idInfo)
		}
	} else if s.tlsCfg != nil {
		if s.handshakeSem != nil {
			select {
			case s.handshakeSem <- struct{}{}:
			default:
				s.metrics.RejectedConns.Add(1)
				s.emitEvent(Event{Type: EventConnRejected, ConnID: id, RemoteAddr: conn.RemoteAddr().String(), Error: ErrOverloaded})
				return ErrOverloaded
			}
		}
		s.metrics.PendingHandshakes.Add(1)
		tlsConn := tls.Server(rawConn, s.tlsCfg)
		hsTimeout := s.cfg.HandshakeTimeout
		if hsTimeout <= 0 {
			hsTimeout = 5 * time.Second
		}
		hsCtx, hsCancel := context.WithTimeout(ctx, hsTimeout)
		_ = tlsConn.SetDeadline(time.Now().Add(hsTimeout))
		hsErr := tlsConn.HandshakeContext(hsCtx)
		hsCancel()
		_ = tlsConn.SetDeadline(time.Time{})
		s.metrics.PendingHandshakes.Add(-1)
		if s.handshakeSem != nil {
			<-s.handshakeSem
		}
		if hsErr != nil {
			s.metrics.TLSHandshakeFailures.Add(1)
			s.emitEvent(Event{Type: EventTLSHandshakeFail, ConnID: id, RemoteAddr: conn.RemoteAddr().String(), Error: hsErr})
			return NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: server TLS handshake failed", hsErr)
		}
		conn.raw = tlsConn
		if idInfo := ExtractTLSIdentity(tlsConn.ConnectionState()); idInfo != nil {
			conn.SetIdentity(idInfo)
		}
	}

	br := s.acquireBufioReader(conn.raw)
	conn.br = br
	defer func() {
		conn.br = nil
		s.releaseBufioReader(br)
	}()
	s.emitEvent(Event{Type: EventConnAccepted, ConnID: id, RemoteAddr: conn.RemoteAddr().String()})

	// 3. Execute connection-level middlewares, OnConnect hooks, main loop, and OnDisconnect hooks.
	baseRun := func(cCtx context.Context, c *Conn) error {
		if s.cfg.OnConnect != nil {
			if err := s.cfg.OnConnect(c); err != nil {
				return err
			}
		}
		var loopErr error
		if s.cfg.RawHandler != nil {
			loopErr = s.cfg.RawHandler(cCtx, c)
		} else {
			loopErr = s.serveFramedConn(cCtx, c)
		}
		if s.cfg.OnDisconnect != nil {
			s.cfg.OnDisconnect(c, loopErr)
		}
		s.emitEvent(Event{Type: EventConnClosed, ConnID: c.ID(), RemoteAddr: c.RemoteAddr().String(), Error: loopErr})
		return loopErr
	}

	connMWs := s.router.connMiddlewares()
	run := baseRun
	for i := len(connMWs) - 1; i >= 0; i-- {
		if connMWs[i] != nil {
			run = connMWs[i](run)
		}
	}
	return run(ctx, conn)
}

func (s *Server) serveFramedConn(ctx context.Context, conn *Conn) error {
	maxConc := s.cfg.MaxInFlightPerConn
	if maxConc <= 0 {
		maxConc = 1
	}
	var inFlightSem chan struct{}
	if maxConc > 1 || conn.IsEnvelopeMode() {
		inFlightSem = make(chan struct{}, maxConc)
	}
	var connWG sync.WaitGroup
	defer connWG.Wait()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if conn.closed.Load() {
			return nil
		}
		hasBuffered := conn.br.Buffered() > 0 || hasPrebufferedBytes(conn.raw)
		if (s.shuttingDown.Load() || conn.draining.Load()) && !hasBuffered {
			return nil
		}

		// Step 1: Wait for the first byte of the next frame under IdleTimeout.
		if !hasBuffered {
			conn.readingFrame.Store(false)
			if s.shuttingDown.Load() || conn.draining.Load() {
				return nil
			}
			if s.cfg.IdleTimeout > 0 {
				_ = conn.raw.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout))
			} else {
				_ = conn.raw.SetReadDeadline(time.Time{})
			}
		} else {
			conn.readingFrame.Store(true)
		}

		_, err := conn.br.Peek(1)
		if err != nil {
			conn.readingFrame.Store(false)
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || s.shuttingDown.Load() || conn.draining.Load() {
				return nil
			}
			return err
		}
		conn.readingFrame.Store(true)

		// Step 2: Once the first byte arrives, enforce a strict, non-resetting FrameReadTimeout
		// across the entire frame read so a slowloris peer dribbling 1 byte at a time cannot
		// hold the connection or buffer open past FrameReadTimeout.
		if s.cfg.FrameReadTimeout > 0 {
			_ = conn.raw.SetReadDeadline(time.Now().Add(s.cfg.FrameReadTimeout))
		}

		effectiveMaxFrame := s.cfg.MaxFrameBytes
		if id := conn.Identity(); (id == nil || !id.Authenticated) && s.cfg.PreAuthMaxFrameBytes > 0 && s.cfg.PreAuthMaxFrameBytes < effectiveMaxFrame {
			effectiveMaxFrame = s.cfg.PreAuthMaxFrameBytes
		}

		frame, err := conn.framer.ReadFrame(conn.br, effectiveMaxFrame)
		conn.readingFrame.Store(false)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				s.metrics.SlowPeerDisconnects.Add(1)
				s.emitEvent(Event{Type: EventSlowPeerAborted, ConnID: conn.ID(), RemoteAddr: conn.RemoteAddr().String(), Error: err})
				return NewTCPError(ErrCodeTimeout, StageNotSent, "rawtcp: frame completion deadline exceeded (slow peer)", err)
			}
			s.metrics.FramingErrors.Add(1)
			s.emitEvent(Event{Type: EventProtocolError, ConnID: conn.ID(), RemoteAddr: conn.RemoteAddr().String(), Error: err})
			if conn.IsEnvelopeMode() {
				var te *TCPError
				code := ErrCodeMalformedFrame
				if errors.As(err, &te) && te.Code != "" {
					code = te.Code
				}
				_ = conn.SendEnvelope(&Envelope{
					Version: EnvelopeVersion1,
					Flags:   FlagError,
					Type:    MsgResponse,
					Status:  ErrorCodeToStatus(code),
					Payload: []byte(err.Error()),
				})
			}
			conn.MarkTainted()
			return err
		}

		s.metrics.FramesRead.Add(1)
		s.metrics.BytesRead.Add(uint64(len(frame)))

		// Fast-path inline handling for wire-level MsgCancel and MsgPing on Envelope connections so
		// cancellation and liveness signals are processed immediately even if worker slots are full.
		if conn.IsEnvelopeMode() && len(frame) >= EnvelopeHeaderSize {
			switch MsgType(frame[4]) {
			case MsgCancel:
				corrID := binary.BigEndian.Uint64(frame[8:16])
				conn.CancelInFlight(corrID)
				s.metrics.RemoteCancelsReceived.Add(1)
				s.emitEvent(Event{Type: EventRequestCancelled, ConnID: conn.ID(), RemoteAddr: conn.RemoteAddr().String()})
				continue
			case MsgPing:
				if env, decErr := DecodeEnvelope(frame, effectiveMaxFrame); decErr == nil {
					_ = conn.SendEnvelope(&Envelope{
						Version:       EnvelopeVersion1,
						Type:          MsgPong,
						CorrelationID: env.CorrelationID,
						Payload:       env.Payload,
					})
					continue
				}
			}
		}

		// Preserve strict sequential wire order for multi-chunk stream frames (MsgStreamChunk / MsgStreamEnd).
		isOrderedStream := conn.IsEnvelopeMode() && len(frame) >= EnvelopeHeaderSize &&
			(MsgType(frame[4]) == MsgStreamChunk || MsgType(frame[4]) == MsgStreamEnd)

		if inFlightSem == nil || isOrderedStream {
			if !s.acquireGlobalInFlight(ctx) {
				return ctx.Err()
			}
			s.dispatchSingleFrame(ctx, conn, frame)
			s.releaseGlobalInFlight()
		} else {
			select {
			case inFlightSem <- struct{}{}:
				if !s.acquireGlobalInFlight(ctx) {
					<-inFlightSem
					return ctx.Err()
				}
				connWG.Add(1)
				go func(f []byte) {
					defer func() {
						s.releaseGlobalInFlight()
						<-inFlightSem
						connWG.Done()
					}()
					s.dispatchSingleFrame(ctx, conn, f)
				}(frame)
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func (s *Server) acquireGlobalInFlight(ctx context.Context) bool {
	if s.globalInFlightSem == nil {
		return true
	}
	select {
	case s.globalInFlightSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *Server) releaseGlobalInFlight() {
	if s.globalInFlightSem != nil {
		<-s.globalInFlightSem
	}
}

func (s *Server) dispatchSingleFrame(parentCtx context.Context, conn *Conn, frame []byte) {
	conn.inFlight.Add(1)
	s.metrics.InFlightRequests.Add(1)
	start := time.Now()
	defer func() {
		conn.inFlight.Add(-1)
		s.metrics.InFlightRequests.Add(-1)
		s.metrics.ObserveLatency(time.Since(start))
	}()

	var reqCtx context.Context
	var cancel context.CancelFunc
	if s.cfg.HandlerTimeout > 0 {
		reqCtx, cancel = context.WithTimeout(parentCtx, s.cfg.HandlerTimeout)
	} else {
		reqCtx, cancel = context.WithCancel(parentCtx)
	}
	defer cancel()

	env, err := s.cfg.Classifier.Classify(frame, s.cfg.MaxFrameBytes)
	if err != nil {
		s.metrics.ProtocolErrors.Add(1)
		tc := NewContext(reqCtx, conn, &Envelope{Version: EnvelopeVersion1, Type: MsgRequest, Payload: frame})
		var te *TCPError
		code := ErrCodeMalformedFrame
		if errors.As(err, &te) && te.Code != "" {
			code = te.Code
		}
		_ = tc.ReplyError(code, err.Error())
		if s.cfg.ErrorHandler != nil {
			s.cfg.ErrorHandler(tc, err)
		}
		return
	}

	// Built-in protocol-level Ping/Pong and Cancel handling for Envelope v1 connections.
	if env.Type == MsgPing {
		_ = conn.SendEnvelope(&Envelope{
			Version:       EnvelopeVersion1,
			Type:          MsgPong,
			CorrelationID: env.CorrelationID,
			Payload:       env.Payload,
		})
		return
	}
	if env.Type == MsgCancel {
		conn.CancelInFlight(env.CorrelationID)
		s.metrics.RemoteCancelsReceived.Add(1)
		s.emitEvent(Event{Type: EventRequestCancelled, ConnID: conn.ID(), RemoteAddr: conn.RemoteAddr().String(), Route: env.Route})
		return
	}

	// Emit protocol-level receipt acknowledgement (MsgAck) when FlagAckRequired is set.
	if conn.IsEnvelopeMode() && env.Flags&FlagAckRequired != 0 && env.CorrelationID != 0 {
		if ackErr := conn.SendEnvelope(&Envelope{
			Version:       EnvelopeVersion1,
			Type:          MsgAck,
			Status:        200,
			CorrelationID: env.CorrelationID,
			Route:         env.Route,
		}); ackErr == nil {
			s.metrics.AcksSent.Add(1)
		}
	}

	if env.CorrelationID != 0 {
		if !conn.registerInFlight(env.CorrelationID, cancel) {
			return
		}
		defer conn.unregisterInFlight(env.CorrelationID)
	}

	tc := &Context{
		ctx:      reqCtx,
		Conn:     conn,
		Envelope: env,
		Codec:    s.cfg.Codec,
	}

	defer func() {
		if rec := recover(); rec != nil {
			s.metrics.PanicsRecovered.Add(1)
			if s.cfg.PanicHandler != nil {
				s.cfg.PanicHandler(tc, rec)
			} else {
				_ = tc.ReplyError(ErrCodeInternal, "internal server error")
			}
		}
	}()

	if err := s.router.Dispatch(tc); err != nil {
		if HasErrorCode(err, ErrCodeRouteNotFound) {
			s.metrics.RouteNotFoundCount.Add(1)
			_ = tc.ReplyError(ErrCodeRouteNotFound, err.Error())
		} else if s.cfg.ErrorHandler != nil {
			s.cfg.ErrorHandler(tc, err)
		} else {
			var te *TCPError
			if errors.As(err, &te) && te.Code != "" {
				_ = tc.ReplyError(te.Code, te.Message)
			}
		}
	}
}

// Shutdown gracefully stops accepting new connections, signals active connections to drain
// in-flight handlers without starting new frame reads, and waits up to ctx's deadline before
// force-closing any remaining sockets. Repeated calls are safe.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.shuttingDown.Store(true)
	for ln := range s.listeners {
		_ = ln.Close()
	}
	conns := make([]*Conn, 0, len(s.activeConns))
	for _, c := range s.activeConns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	s.emitEvent(Event{Type: EventServerStopping})

	for _, c := range conns {
		c.draining.Store(true)
		if c.IsEnvelopeMode() && !c.IsTainted() {
			_ = c.SendEnvelope(&Envelope{
				Version: EnvelopeVersion1,
				Type:    MsgGoAway,
				Payload: []byte("server shutting down"),
			})
		}
		// Unblock any idle read waiting in Peek(1) without aborting in-flight frame reads or writes.
		if !c.readingFrame.Load() && !hasPrebufferedBytes(c.raw) {
			_ = c.raw.SetReadDeadline(time.Now())
		}
		if c.inFlight.Load() == 0 && s.cfg.RawHandler != nil {
			_ = c.Close()
		}
	}

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		s.closed.Store(true)
		s.emitEvent(Event{Type: EventServerStopped})
		return nil
	case <-ctx.Done():
		// Drain deadline expired: force-close any remaining sockets.
		s.mu.Lock()
		for _, c := range s.activeConns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.closed.Store(true)
		s.emitEvent(Event{Type: EventServerStopped, Error: ctx.Err()})
		return NewTCPError(ErrCodeTimeout, StageNotSent, "rawtcp: server graceful shutdown deadline exceeded", ctx.Err())
	}
}

// Close immediately closes all listeners and active connections without waiting for drain.
func (s *Server) Close() error {
	s.shuttingDown.Store(true)
	s.closed.Store(true)
	s.mu.Lock()
	for ln := range s.listeners {
		_ = ln.Close()
	}
	conns := make([]*Conn, 0, len(s.activeConns))
	for _, c := range s.activeConns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}
	return nil
}
