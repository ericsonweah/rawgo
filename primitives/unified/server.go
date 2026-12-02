package unified

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified/uhttp"
	"github.com/ericsonweah/rawgo/primitives/unified/utcp"
	"github.com/ericsonweah/rawgo/primitives/unified/uudp"
	"github.com/ericsonweah/rawgo/primitives/unified/uws"
)

type chanListener struct {
	addr        net.Addr
	mu          sync.Mutex
	closed      bool
	ch          chan net.Conn
	done        chan struct{}
	drainedCh   chan struct{}
	closeOnce   sync.Once
	drainedOnce sync.Once
}

func newChanListener(addr net.Addr, capacity int) *chanListener {
	if capacity <= 0 {
		capacity = 512
	}
	return &chanListener{
		addr:      addr,
		ch:        make(chan net.Conn, capacity+64),
		done:      make(chan struct{}),
		drainedCh: make(chan struct{}),
	}
}

func (l *chanListener) markDrained() {
	if l != nil {
		l.drainedOnce.Do(func() {
			close(l.drainedCh)
		})
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		l.markDrained()
		return nil, net.ErrClosed
	default:
	}
	select {
	case c, ok := <-l.ch:
		if !ok || c == nil {
			l.markDrained()
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.done:
		l.markDrained()
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Enqueue(c net.Conn) bool {
	if l == nil || c == nil {
		if c != nil {
			_ = c.Close()
		}
		return false
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = c.Close()
		return false
	}
	select {
	case l.ch <- c:
		l.mu.Unlock()
		return true
	case <-l.done:
		l.mu.Unlock()
		_ = c.Close()
		return false
	}
}

func (l *chanListener) DrainClose() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if !l.closed {
		l.closed = true
		close(l.ch)
	}
	l.mu.Unlock()
}

func (l *chanListener) ForceClose() {
	if l == nil {
		return
	}
	l.DrainClose()
	l.closeOnce.Do(func() {
		close(l.done)
		for c := range l.ch {
			if c != nil {
				_ = c.Close()
			}
		}
		l.markDrained()
	})
}

func (l *chanListener) Close() error {
	l.DrainClose()
	return nil
}

func (l *chanListener) Addr() net.Addr {
	if l == nil || l.addr == nil {
		return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0}
	}
	return l.addr
}

type registeredTCPService struct {
	def     TCPService
	matcher ProtocolMatcher
	server  *utcp.Server
	sem     chan struct{}

	drainCh   chan struct{}
	drainOnce sync.Once

	mu          sync.Mutex
	activeConns map[uint64]net.Conn
	connWG      sync.WaitGroup
}

func newRegisteredTCPService(def TCPService, matcher ProtocolMatcher, subSrv *utcp.Server) *registeredTCPService {
	var sem chan struct{}
	if def.MaxConcurrentConns > 0 {
		sem = make(chan struct{}, def.MaxConcurrentConns)
	}
	return &registeredTCPService{
		def:         def,
		matcher:     matcher,
		server:      subSrv,
		sem:         sem,
		drainCh:     make(chan struct{}),
		activeConns: make(map[uint64]net.Conn),
	}
}

func (r *registeredTCPService) signalDrain() {
	r.drainOnce.Do(func() {
		close(r.drainCh)
	})
}

type registeredUDPService struct {
	def        UDPService
	sem        chan struct{}
	inFlightWG sync.WaitGroup
}

func newRegisteredUDPService(def UDPService) *registeredUDPService {
	var sem chan struct{}
	if def.MaxInFlight > 0 {
		sem = make(chan struct{}, def.MaxInFlight)
	}
	return &registeredUDPService{
		def: def,
		sem: sem,
	}
}

type compiledMatcherSnapshot struct {
	matchers        []ProtocolMatcher
	serverFirstName string
	serverFirstWait time.Duration
	alpnMap         map[string]*registeredTCPService
	tcpByName       map[string]*registeredTCPService
	extraALPN       []string
	udpServices     []*registeredUDPService
}

type idleDeadlineConn struct {
	*PrebufferedConn
	idleTimeout time.Duration
	onTimeout   func()
}

func (c *idleDeadlineConn) Read(p []byte) (int, error) {
	if c.idleTimeout > 0 {
		_ = c.PrebufferedConn.SetReadDeadline(time.Now().Add(c.idleTimeout))
	}
	n, err := c.PrebufferedConn.Read(p)
	if err != nil && c.onTimeout != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			c.onTimeout()
		}
	}
	return n, err
}

func (c *idleDeadlineConn) Write(p []byte) (int, error) {
	if c.idleTimeout > 0 {
		_ = c.PrebufferedConn.SetWriteDeadline(time.Now().Add(c.idleTimeout))
	}
	n, err := c.PrebufferedConn.Write(p)
	if err != nil && c.onTimeout != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			c.onTimeout()
		}
	}
	return n, err
}

func (c *idleDeadlineConn) Unwrap() net.Conn {
	return c.PrebufferedConn
}

type boundedUDPPacketConn struct {
	net.PacketConn
	maxBytes  int
	onBlocked func()
}

func (b *boundedUDPPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if b.maxBytes > 0 && len(p) > b.maxBytes {
		if b.onBlocked != nil {
			b.onBlocked()
		}
		return 0, ErrAmplificationExceeded
	}
	return b.PacketConn.WriteTo(p, addr)
}

// Server is RawGo's self-contained multiprotocol server coordinating HTTP, WebSocket,
// custom TCP services, and UDP on the exact same configured local IP address and numeric port.
type Server struct {
	cfg       ServerConfig
	metrics   UnifiedMetrics
	cpuBudget *CPUExecutionBudget

	httpServer *uhttp.Server
	wsServer   *uws.Server
	tcpServer  *utcp.Server
	udpServer  *uudp.Server

	mu            sync.RWMutex
	tcpServices   map[string]*registeredTCPService
	tcpSvcOrder   []string
	alpnToService map[string]string
	udpServices   []*registeredUDPService
	matcherSnap   atomic.Pointer[compiledMatcherSnapshot]

	tcpLn       net.Listener
	udpPC       net.PacketConn
	ownSockets  bool
	httpChanLn  *chanListener
	boundAddr   string
	boundPort   int
	stdTLS           *tls.Config
	classifySem      chan struct{}
	trustedProxyNets []*net.IPNet
	trustedProxyIPs  []net.IP

	connMu       sync.Mutex
	activeConns  map[uint64]net.Conn
	pendingConns map[uint64]net.Conn
	connsByIP    map[string]int
	connSeq      atomic.Uint64

	started            atomic.Bool
	ready              atomic.Bool
	draining           atomic.Bool
	closed             atomic.Bool
	drainCtrl          atomic.Pointer[DrainController]
	fairQueueSched     atomic.Pointer[TenantFairQueueScheduler]
	deadlineBudgetCtrl atomic.Pointer[DeadlineBudgetController]
	readyCh            chan struct{}
	readyOnce      sync.Once
	drainCh        chan struct{}
	drainOnce      sync.Once
	acceptDoneCh   chan struct{}
	acceptDoneOnce sync.Once
	admitWG        sync.WaitGroup
	serveDoneCh    chan struct{}
	serveDoneOnce  sync.Once
	serveCtxCancel context.CancelFunc
	wg             sync.WaitGroup
}

// New constructs a validated multiprotocol Server modified by opts without opening any
// sockets or starting any background goroutines.
func New(opts ...ServerOption) (*Server, error) {
	cfg := DefaultServerConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return NewServer(cfg)
}

// NewServer constructs a validated multiprotocol Server from an explicit ServerConfig
// without opening sockets or starting goroutines.
func NewServer(cfg ServerConfig) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	// Ensure sub-servers do not run duplicate TLS handshakes when unified manages TLS on the listener.
	httpSubCfg := cfg.HTTPConfig
	httpSubCfg.TLS = nil
	httpRouter := uhttp.NewRouter()
	httpSrv, err := uhttp.NewServer(httpSubCfg, httpRouter)
	if err != nil {
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: "failed to construct HTTP engine", Cause: err}
	}

	wsRouter := uws.NewRouter()
	wsSrv := uws.NewServer(cfg.WSConfig, wsRouter)

	if cfg.EnableHTTP && cfg.EnableWS {
		httpRouter.Any(cfg.WSPath, wsSrv.ServeHTTP).Name("unified.ws")
		if cfg.WSBrowserClientPath != "" && cfg.WSBrowserClientPath != cfg.WSPath {
			httpRouter.Get(cfg.WSBrowserClientPath, uws.BrowserClientHandler().ServeHTTP).Name("unified.ws.browser_js")
		}
	}

	tcpSubCfg := cfg.TCPConfig
	tcpSubCfg.TLS = nil
	tcpSubCfg.AllowInsecurePlaintext = true
	tcpSrv, err := utcp.NewServer(tcpSubCfg)
	if err != nil {
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: "failed to construct TCP engine", Cause: err}
	}

	udpSrv, err := uudp.NewServer(cfg.UDPConfig)
	if err != nil {
		return nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: "failed to construct UDP engine", Cause: err}
	}

	cpuBudget := cfg.CPUBudget
	if cpuBudget == nil {
		cpuBudget = NewCPUExecutionBudget(cfg.CPUBudgetConfig)
	}

	s := &Server{
		cfg:           cfg,
		cpuBudget:     cpuBudget,
		httpServer:    httpSrv,
		wsServer:      wsSrv,
		tcpServer:     tcpSrv,
		udpServer:     udpSrv,
		tcpServices:   make(map[string]*registeredTCPService),
		alpnToService: make(map[string]string),
		activeConns:   make(map[uint64]net.Conn),
		pendingConns:  make(map[uint64]net.Conn),
		connsByIP:     make(map[string]int),
		classifySem:   make(chan struct{}, cfg.MaxPendingClassifications),
		readyCh:       make(chan struct{}),
		drainCh:       make(chan struct{}),
		acceptDoneCh:  make(chan struct{}),
		serveDoneCh:   make(chan struct{}),
	}
	s.compileTrustedProxyCIDRs()

	if cfg.Diagnostics.Enabled && (cfg.Diagnostics.BearerToken != "" || len(cfg.Diagnostics.AllowedCIDRs) > 0 || cfg.Diagnostics.RequireMTLSClientCert || cfg.Diagnostics.Authorizer != nil) {
		_ = s.MountAuthorizedDiagnostics("/_unified", cfg.Diagnostics)
	}

	udpSrv.SetPreDispatchHookWithMeta(s.dispatchCustomUDPServices)

	if err := s.rebuildMatcherSnapshotLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// ShutdownChan returns a read-only channel that closes immediately when graceful Shutdown begins.
func (s *Server) ShutdownChan() <-chan struct{} {
	return s.drainCh
}

// Config returns a copy of the Server's configuration.
func (s *Server) Config() ServerConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// HTTP returns the unified Server's HTTP router for registering HTTP routes, groups, and middleware.
func (s *Server) HTTP() *uhttp.Router {
	return s.httpServer.Router()
}

// HTTPServer returns the underlying *uhttp.Server engine.
func (s *Server) HTTPServer() *uhttp.Server {
	return s.httpServer
}

// HandleHTTP mounts an ordinary net/http.Handler at pattern on the unified HTTP router.
func (s *Server) HandleHTTP(pattern string, handler http.Handler) *uhttp.Route {
	if handler == nil {
		return nil
	}
	return s.HTTP().Any(pattern, handler.ServeHTTP)
}

// MountHTTPHandler mounts an ordinary net/http.Handler under a route prefix on the unified HTTP router.
func (s *Server) MountHTTPHandler(prefix string, handler http.Handler) {
	if handler == nil {
		return
	}
	s.HTTP().Mount(prefix, handler)
}

// SetHTTPHandler mounts a custom root http.Handler (such as a standard http.ServeMux or
// an external router adapter) on the HTTP engine. When EnableWS is true and handler is not
// already the integrated HTTPRouter, WSPath continues to be served alongside handler.
func (s *Server) SetHTTPHandler(handler http.Handler) error {
	if handler == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: "nil http.Handler"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started.Load() {
		return ErrAlreadyRunning
	}
	combined := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.EnableWS && r.URL.Path == s.cfg.WSPath {
			s.wsServer.ServeHTTP(w, r)
			return
		}
		if s.cfg.EnableWS && s.cfg.WSBrowserClientPath != "" && r.URL.Path == s.cfg.WSBrowserClientPath {
			uws.BrowserClientHandler().ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	})
	httpSubCfg := s.cfg.HTTPConfig
	httpSubCfg.TLS = nil
	newHTTPSrv, err := uhttp.NewServer(httpSubCfg, combined)
	if err != nil {
		return err
	}
	s.httpServer = newHTTPSrv
	s.rebuildHTTPOuterMiddlewareLocked()
	return nil
}

// WS returns the built-in WebSocket message router for registering real-time event and RPC handlers.
func (s *Server) WS() *uws.Router {
	return s.wsServer.Router()
}

// WSServer returns the underlying *uws.Server (providing access to Hub(), rooms, presence, and broadcast).
func (s *Server) WSServer() *uws.Server {
	return s.wsServer
}

// WSHub returns the multi-tenant WebSocket room & presence *uws.Hub.
func (s *Server) WSHub() *uws.Hub {
	return s.wsServer.Hub()
}

// MountWS mounts an additional *uws.Server or custom WebSocket http.Handler at path on the HTTP router.
func (s *Server) MountWS(path string, wsHandler http.Handler) error {
	if !strings.HasPrefix(path, "/") || wsHandler == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "ws", Message: "MountWS requires a valid '/...' path and non-nil handler"}
	}
	s.httpServer.Router().Any(path, wsHandler.ServeHTTP)
	return nil
}

// TCP returns the built-in RawGo TCP Envelope v1 router for registering correlated/multiplexed TCP routes.
func (s *Server) TCP() *utcp.Router {
	return s.tcpServer.Router()
}

// TCPServer returns the built-in RawGo TCP Envelope v1 *utcp.Server.
func (s *Server) TCPServer() *utcp.Server {
	return s.tcpServer
}

// UDP returns the built-in RawGo UDP Envelope v1 router for registering datagram and correlated UDP routes.
func (s *Server) UDP() *uudp.Router {
	return s.udpServer.Router()
}

// UDPServer returns the underlying *uudp.Server.
func (s *Server) UDPServer() *uudp.Server {
	return s.udpServer
}

// CPUBudget returns the Server's bounded *CPUExecutionBudget.
func (s *Server) CPUBudget() *CPUExecutionBudget {
	return s.cpuBudget
}

// ExecuteCPU executes a CPU-intensive function within the Server's bounded CPUExecutionBudget,
// enforcing concurrency limits, queue depth, QueueTimeout (ErrCPUExecutionOverloaded), and
// pre-admission / cooperative context cancellation.
func (s *Server) ExecuteCPU(ctx context.Context, fn func(context.Context) error) error {
	if s == nil || s.cpuBudget == nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if fn == nil {
			return nil
		}
		return fn(ctx)
	}
	return s.cpuBudget.Execute(ctx, fn)
}

// RegisterTCPService registers an independently selectable custom TCP service on the shared TCP listener.
// It may be called either prior to Start or dynamically while the server is running. It validates
// atomically that the service's byte prefixes, ALPN identifiers, and server-first policies do not
// conflict with HTTP, HTTP/2, RawGo TCP Envelope v1, TLS records, or any other registered TCP service;
// an invalid or conflicting registration is rejected without disturbing healthy active routes.
func (s *Server) RegisterTCPService(svc TCPService) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed.Load() || s.draining.Load() {
		return ErrServerClosed
	}
	if s.started.Load() && s.tcpLn == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: "cannot register TCPService dynamically when no TCP listener is bound"}
	}
	name := strings.TrimSpace(svc.Name)
	if name == "" {
		return &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Transport: "tcp", Message: "TCPService.Name must not be empty"}
	}
	if name == "http/1.1" || name == "h2" || name == "h2c" || name == "rawgo-tcp-v1" {
		return &UnifiedError{
			Code:      ErrCodeConflictingProtocolSelector,
			Transport: "tcp",
			Message:   fmt.Sprintf("TCPService.Name %q is reserved by a built-in protocol", name),
		}
	}
	if _, exists := s.tcpServices[name]; exists {
		return &UnifiedError{
			Code:      ErrCodeConflictingProtocolSelector,
			Transport: "tcp",
			Message:   fmt.Sprintf("duplicate TCPService name %q", name),
		}
	}
	if svc.MaxConcurrentConns < 0 || svc.IdleTimeout < 0 || svc.DrainTimeout < 0 {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tcp",
			Message:   fmt.Sprintf("TCPService %q limits/timeouts must not be negative", name),
		}
	}

	matcher := svc.effectiveMatcher()
	if matcher == nil && len(svc.ALPNProtos) == 0 && !svc.ServerFirst {
		return &UnifiedError{
			Code:      ErrCodeConflictingProtocolSelector,
			Transport: "tcp",
			Message:   fmt.Sprintf("TCPService %q must specify Prefix/Prefixes, Matcher, ALPNProtos, or ServerFirst=true", name),
		}
	}
	if svc.ServerFirst && len(svc.ALPNProtos) == 0 && svc.ServerFirstWait <= 0 {
		return &UnifiedError{
			Code:      ErrCodeConflictingProtocolSelector,
			Transport: "tcp",
			Message:   fmt.Sprintf("ServerFirst TCPService %q without ALPN requires a positive ServerFirstWait duration", name),
		}
	}
	if svc.ConnHandler == nil && svc.RawHandler == nil && svc.Router == nil {
		return &UnifiedError{
			Code:      ErrCodeInvalidConfig,
			Transport: "tcp",
			Message:   fmt.Sprintf("TCPService %q requires ConnHandler, RawHandler, or Router", name),
		}
	}

	for _, alpn := range svc.ALPNProtos {
		clean := strings.TrimSpace(alpn)
		if clean == "" {
			return &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Transport: "tcp", Message: "ALPN protocol string cannot be empty"}
		}
		if clean == "h2" || clean == "http/1.1" || clean == "rawgo-tcp-v1" {
			return &UnifiedError{
				Code:      ErrCodeConflictingProtocolSelector,
				Transport: "tcp",
				Message:   fmt.Sprintf("TCPService %q ALPN %q conflicts with reserved protocol identifier", name, clean),
			}
		}
		if existingOwner, taken := s.alpnToService[clean]; taken {
			return &UnifiedError{
				Code:      ErrCodeConflictingProtocolSelector,
				Transport: "tcp",
				Message:   fmt.Sprintf("ALPN %q already registered by TCPService %q", clean, existingOwner),
			}
		}
	}

	var subSrv *utcp.Server
	if svc.ConnHandler == nil {
		subCfg := s.cfg.TCPConfig
		subCfg.TLS = nil
		subCfg.AllowInsecurePlaintext = true
		if svc.MaxConcurrentConns > 0 {
			subCfg.MaxConns = svc.MaxConcurrentConns
		}
		if svc.IdleTimeout > 0 {
			subCfg.IdleTimeout = svc.IdleTimeout
		}
		if svc.Framer != nil {
			subCfg.Framer = svc.Framer
		} else if svc.RawHandler == nil {
			subCfg.Framer = utcp.NewLineFramer('\n')
		}
		if svc.Classifier != nil {
			subCfg.Classifier = svc.Classifier
		} else {
			subCfg.Classifier = utcp.CommandLineClassifier{}
		}
		if svc.Codec != nil {
			subCfg.Codec = svc.Codec
		}
		subCfg.Router = svc.Router
		subCfg.RawHandler = svc.RawHandler

		var err error
		subSrv, err = utcp.NewServer(subCfg)
		if err != nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: fmt.Sprintf("invalid TCPService %q config", name), Cause: err}
		}
		if s.started.Load() {
			subSrv.Router().Freeze()
		}
	}

	svc.Name = name
	reg := newRegisteredTCPService(svc, matcher, subSrv)
	s.tcpServices[name] = reg
	s.tcpSvcOrder = append(s.tcpSvcOrder, name)
	for _, alpn := range svc.ALPNProtos {
		s.alpnToService[strings.TrimSpace(alpn)] = name
	}

	if err := s.rebuildMatcherSnapshotLocked(); err != nil {
		delete(s.tcpServices, name)
		s.tcpSvcOrder = s.tcpSvcOrder[:len(s.tcpSvcOrder)-1]
		for _, alpn := range svc.ALPNProtos {
			delete(s.alpnToService, strings.TrimSpace(alpn))
		}
		return err
	}
	return nil
}

// UnregisterTCPService atomically withdraws a registered custom TCP service from new protocol
// classification and drains any in-flight connections owned by that service within ctx.
func (s *Server) UnregisterTCPService(ctx context.Context, name string) error {
	clean := strings.TrimSpace(name)
	s.mu.Lock()
	reg, exists := s.tcpServices[clean]
	if !exists {
		s.mu.Unlock()
		return ErrServiceNotFound
	}
	delete(s.tcpServices, clean)
	nextOrder := make([]string, 0, len(s.tcpSvcOrder))
	for _, n := range s.tcpSvcOrder {
		if n != clean {
			nextOrder = append(nextOrder, n)
		}
	}
	s.tcpSvcOrder = nextOrder
	for _, alpn := range reg.def.ALPNProtos {
		delete(s.alpnToService, strings.TrimSpace(alpn))
	}
	_ = s.rebuildMatcherSnapshotLocked()
	s.mu.Unlock()

	reg.signalDrain()
	if ctx == nil {
		timeout := reg.def.DrainTimeout
		if timeout <= 0 {
			timeout = s.cfg.ShutdownTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), timeout)
		defer cancel()
	}
	if reg.server != nil {
		return reg.server.Shutdown(ctx)
	}
	done := make(chan struct{})
	go func() {
		reg.connWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		reg.mu.Lock()
		for _, c := range reg.activeConns {
			_ = c.Close()
		}
		reg.mu.Unlock()
		return &UnifiedError{
			Code:      ErrCodeShutdownTimeout,
			Transport: "tcp",
			Message:   fmt.Sprintf("drain deadline exceeded unregistering TCPService %q", clean),
			Cause:     ctx.Err(),
			Timeout:   true,
		}
	}
}

// RegisterUDPService registers a custom datagram selector and handler on the shared UDP socket.
// It may be called either prior to Start or dynamically while the server is running; conflicting
// or invalid selectors are rejected without affecting healthy active routes.
func (s *Server) RegisterUDPService(svc UDPService) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed.Load() || s.draining.Load() {
		return ErrServerClosed
	}
	if s.started.Load() && s.udpPC == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: "cannot register UDPService dynamically when no UDP socket is bound"}
	}
	name := strings.TrimSpace(svc.Name)
	if name == "" {
		return &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Transport: "udp", Message: "UDPService.Name must not be empty"}
	}
	if len(svc.Prefix) == 0 && svc.Matcher == nil {
		return &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Transport: "udp", Message: fmt.Sprintf("UDPService %q requires a non-empty Prefix or Matcher", name)}
	}
	if svc.Handler == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: fmt.Sprintf("UDPService %q requires a non-nil Handler", name)}
	}
	if svc.MaxPacketBytes < 0 || svc.MaxInFlight < 0 || svc.MaxAmplificationFactor < 0 {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: fmt.Sprintf("UDPService %q limits must not be negative", name)}
	}

	udpEnvMagic := []byte{'R', 'U', 0x01}
	if len(svc.Prefix) > 0 {
		if bytes.HasPrefix(svc.Prefix, udpEnvMagic) || bytes.HasPrefix(udpEnvMagic, svc.Prefix) {
			return &UnifiedError{
				Code:      ErrCodeConflictingProtocolSelector,
				Transport: "udp",
				Message:   fmt.Sprintf("UDPService %q prefix collides with RawGo UDP Envelope v1 magic ('RU\\x01')", name),
			}
		}
		for _, existing := range s.udpServices {
			if existing.def.Name == name {
				return &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Transport: "udp", Message: fmt.Sprintf("duplicate UDPService name %q", name)}
			}
			if len(existing.def.Prefix) > 0 && (bytes.HasPrefix(svc.Prefix, existing.def.Prefix) || bytes.HasPrefix(existing.def.Prefix, svc.Prefix)) {
				return &UnifiedError{
					Code:      ErrCodeConflictingProtocolSelector,
					Transport: "udp",
					Message:   fmt.Sprintf("UDPService %q prefix overlaps with existing UDPService %q", name, existing.def.Name),
				}
			}
		}
	} else {
		for _, existing := range s.udpServices {
			if existing.def.Name == name {
				return &UnifiedError{Code: ErrCodeConflictingProtocolSelector, Transport: "udp", Message: fmt.Sprintf("duplicate UDPService name %q", name)}
			}
		}
	}

	svc.Name = name
	svc.Prefix = append([]byte(nil), svc.Prefix...)
	s.udpServices = append(s.udpServices, newRegisteredUDPService(svc))
	return s.rebuildMatcherSnapshotLocked()
}

// UnregisterUDPService atomically withdraws a custom UDP service from new datagram dispatch
// and waits within ctx for any in-flight datagram handlers on that service to finish.
func (s *Server) UnregisterUDPService(ctx context.Context, name string) error {
	clean := strings.TrimSpace(name)
	s.mu.Lock()
	var target *registeredUDPService
	next := make([]*registeredUDPService, 0, len(s.udpServices))
	for _, u := range s.udpServices {
		if u.def.Name == clean {
			target = u
			continue
		}
		next = append(next, u)
	}
	if target == nil {
		s.mu.Unlock()
		return ErrServiceNotFound
	}
	s.udpServices = next
	_ = s.rebuildMatcherSnapshotLocked()
	s.mu.Unlock()

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
	}
	done := make(chan struct{})
	go func() {
		target.inFlightWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return &UnifiedError{
			Code:      ErrCodeShutdownTimeout,
			Transport: "udp",
			Message:   fmt.Sprintf("drain deadline exceeded unregistering UDPService %q", clean),
			Cause:     ctx.Err(),
			Timeout:   true,
		}
	}
}

// RegisteredTCPServiceNames returns the ordered names of registered custom TCP services.
func (s *Server) RegisteredTCPServiceNames() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.tcpSvcOrder...)
}

// RegisteredUDPServiceNames returns the ordered names of registered custom UDP services.
func (s *Server) RegisteredUDPServiceNames() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.udpServices))
	for _, u := range s.udpServices {
		names = append(names, u.def.Name)
	}
	return names
}

func (s *Server) compileMatchersLocked() ([]ProtocolMatcher, string, time.Duration, error) {
	var matchers []ProtocolMatcher
	if s.cfg.EnableHTTP {
		if s.cfg.HTTPConfig.Protocols.EnableHTTP1 {
			matchers = append(matchers, HTTP1Matcher{})
		}
		if s.cfg.HTTPConfig.Protocols.EnableUnencryptedHTTP2 {
			matchers = append(matchers, HTTP2PrefaceMatcher{})
		}
	}
	if s.cfg.EnableTCP {
		matchers = append(matchers, TCPEnvelopeV1Matcher{})
	}

	var serverFirstName string
	var serverFirstWait time.Duration

	for _, name := range s.tcpSvcOrder {
		reg := s.tcpServices[name]
		if reg.def.ServerFirst && len(reg.def.ALPNProtos) == 0 {
			if serverFirstName != "" {
				return nil, "", 0, &UnifiedError{
					Code:      ErrCodeConflictingProtocolSelector,
					Transport: "tcp",
					Message:   fmt.Sprintf("cannot register multiple non-ALPN ServerFirst TCP services (%q and %q) on the same listener", serverFirstName, name),
				}
			}
			serverFirstName = name
			serverFirstWait = reg.def.ServerFirstWait
		}
		if reg.matcher != nil {
			matchers = append(matchers, reg.matcher)
		}
	}

	if err := validateProtocolMatchers(matchers, s.cfg.MaxClassificationBytes); err != nil {
		return nil, "", 0, err
	}
	return matchers, serverFirstName, serverFirstWait, nil
}

func (s *Server) rebuildMatcherSnapshotLocked() error {
	matchers, sfName, sfWait, err := s.compileMatchersLocked()
	if err != nil {
		return err
	}
	alpnMap := make(map[string]*registeredTCPService, len(s.alpnToService))
	for k, svcName := range s.alpnToService {
		if reg := s.tcpServices[svcName]; reg != nil {
			alpnMap[k] = reg
		}
	}
	tcpByName := make(map[string]*registeredTCPService, len(s.tcpServices))
	var extraALPN []string
	for _, name := range s.tcpSvcOrder {
		if reg := s.tcpServices[name]; reg != nil {
			tcpByName[name] = reg
			extraALPN = append(extraALPN, reg.def.ALPNProtos...)
		}
	}
	udpSnap := make([]*registeredUDPService, len(s.udpServices))
	copy(udpSnap, s.udpServices)

	s.matcherSnap.Store(&compiledMatcherSnapshot{
		matchers:        matchers,
		serverFirstName: sfName,
		serverFirstWait: sfWait,
		alpnMap:         alpnMap,
		tcpByName:       tcpByName,
		extraALPN:       extraALPN,
		udpServices:     udpSnap,
	})
	return nil
}

func (s *Server) dispatchCustomUDPServices(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte, truncated bool) (bool, error) {
	snap := s.matcherSnap.Load()
	if snap == nil || len(snap.udpServices) == 0 {
		return false, nil
	}
	for _, reg := range snap.udpServices {
		svc := &reg.def
		matched := false
		if svc.Matcher != nil {
			matched = svc.Matcher(packet)
		} else if len(svc.Prefix) > 0 && bytes.HasPrefix(packet, svc.Prefix) {
			matched = true
		}
		if !matched {
			continue
		}
		if (truncated && !svc.AllowTruncated) || (svc.MaxPacketBytes > 0 && len(packet) > svc.MaxPacketBytes) {
			s.metrics.CustomUDPTruncatedDropped.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventConnRejected,
				Transport:  "udp",
				Protocol:   svc.Name,
				RemoteAddr: remoteAddr.String(),
				ErrorCode:  ErrCodeTruncatedDatagram,
				Error:      ErrTruncatedDatagram.Error(),
			})
			return true, nil
		}
		if reg.sem != nil {
			select {
			case reg.sem <- struct{}{}:
				defer func() { <-reg.sem }()
			default:
				s.metrics.CustomUDPOverloadDropped.Add(1)
				s.emitDiagnostic(DiagnosticEvent{
					Type:       EventConnRejected,
					Transport:  "udp",
					Protocol:   svc.Name,
					RemoteAddr: remoteAddr.String(),
					ErrorCode:  ErrCodeOverloaded,
					Error:      "UDPService MaxInFlight limit reached",
				})
				return true, nil
			}
		}
		reg.inFlightWG.Add(1)
		defer reg.inFlightWG.Done()

		outPC := pc
		if svc.MaxAmplificationFactor > 0 {
			reqLen := len(packet)
			if reqLen < 1 {
				reqLen = 1
			}
			outPC = &boundedUDPPacketConn{
				PacketConn: pc,
				maxBytes:   svc.MaxAmplificationFactor * reqLen,
				onBlocked: func() {
					s.metrics.CustomUDPAmplificationBlocked.Add(1)
				},
			}
		}

		s.metrics.CustomUDPPacketsHandled.Add(1)
		handlerCtx := withServerDrainChan(ctx, s.drainCh)
		var handlerErr error
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					s.metrics.CustomUDPPanicsRecovered.Add(1)
					handlerErr = fmt.Errorf("unified(udp): recovered panic in UDPService %q: %v", svc.Name, rec)
				}
			}()
			handlerErr = svc.Handler(handlerCtx, outPC, remoteAddr, packet)
		}()
		return true, handlerErr
	}
	return false, nil
}

// =============================================================================
// Coordinated Endpoint Binding & Startup Rollback
// =============================================================================

func (s *Server) needsTCPLocked() bool {
	return s.cfg.EnableHTTP || s.cfg.EnableWS || s.cfg.EnableTCP || len(s.tcpSvcOrder) > 0
}

func (s *Server) needsUDPLocked() bool {
	return s.cfg.EnableUDP || len(s.udpServices) > 0
}

func (s *Server) bindCoordinatedEndpoints(ctx context.Context) (net.Listener, net.PacketConn, string, int, error) {
	s.mu.RLock()
	needTCP := s.needsTCPLocked()
	needUDP := s.needsUDPLocked()
	addr := s.cfg.Addr
	maxRetries := s.cfg.MaxPortZeroBindRetries
	tcpNet, udpNet, netErr := s.cfg.resolveNetworks()
	s.mu.RUnlock()

	if netErr != nil {
		return nil, nil, "", 0, netErr
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, nil, "", 0, &UnifiedError{Code: ErrCodeInvalidConfig, Addr: addr, Message: "invalid host:port", Cause: err}
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 0 || portNum > 65535 {
		return nil, nil, "", 0, &UnifiedError{Code: ErrCodeInvalidConfig, Addr: addr, Message: "port must be a numeric integer in 0..65535", Cause: err}
	}

	var lc net.ListenConfig

	// Case 1: Port 0 (Coordinated single numeric port allocation across TCP and UDP).
	if portNum == 0 {
		if needTCP && needUDP {
			var lastErr error
			for attempt := 0; attempt < maxRetries; attempt++ {
				tcpLn, err := lc.Listen(ctx, tcpNet, net.JoinHostPort(host, "0"))
				if err != nil {
					return nil, nil, "", 0, &UnifiedError{
						Code:      ErrCodeTCPPortOccupied,
						Transport: tcpNet,
						Addr:      addr,
						Message:   "failed allocating port-zero TCP listener",
						Cause:     err,
					}
				}
				assignedPort := extractPort(tcpLn.Addr())
				targetAddr := net.JoinHostPort(host, strconv.Itoa(assignedPort))

				udpPC, err := s.bindUDPWithConfig(ctx, udpNet, targetAddr)
				if err != nil {
					// Roll back this TCP listener and try another kernel-assigned port.
					_ = tcpLn.Close()
					lastErr = err
					continue
				}
				return tcpLn, udpPC, tcpLn.Addr().String(), assignedPort, nil
			}
			return nil, nil, "", 0, &UnifiedError{
				Code:      ErrCodePortZeroExhausted,
				Transport: "tcp+udp",
				Addr:      addr,
				Message:   fmt.Sprintf("failed to allocate matching TCP+UDP port after %d attempts", maxRetries),
				Cause:     lastErr,
			}
		}
		if needTCP {
			tcpLn, err := lc.Listen(ctx, tcpNet, addr)
			if err != nil {
				return nil, nil, "", 0, &UnifiedError{Code: ErrCodeTCPPortOccupied, Transport: tcpNet, Addr: addr, Message: "failed binding TCP listener", Cause: err}
			}
			return tcpLn, nil, tcpLn.Addr().String(), extractPort(tcpLn.Addr()), nil
		}
		udpPC, err := s.bindUDPWithConfig(ctx, udpNet, addr)
		if err != nil {
			return nil, nil, "", 0, &UnifiedError{Code: ErrCodeUDPPortOccupied, Transport: udpNet, Addr: addr, Message: "failed binding UDP endpoint", Cause: err}
		}
		return nil, udpPC, udpPC.LocalAddr().String(), extractPort(udpPC.LocalAddr()), nil
	}

	// Case 2: Explicit numeric port (> 0). Coordinated bind with atomic rollback on partial failure.
	var (
		tcpLn net.Listener
		udpPC net.PacketConn
	)
	if needTCP {
		tcpLn, err = lc.Listen(ctx, tcpNet, addr)
		if err != nil {
			return nil, nil, "", 0, &UnifiedError{
				Code:      ErrCodeTCPPortOccupied,
				Transport: tcpNet,
				Addr:      addr,
				Message:   "failed to bind TCP listener on configured address and port",
				Cause:     err,
			}
		}
	}
	if needUDP {
		udpPC, err = s.bindUDPWithConfig(ctx, udpNet, addr)
		if err != nil {
			if tcpLn != nil {
				_ = tcpLn.Close()
				s.emitDiagnostic(DiagnosticEvent{
					Type:      EventServerStartupRollback,
					Transport: "udp",
					LocalAddr: addr,
					ErrorCode: ErrCodeUDPPortOccupied,
					Error:     err.Error(),
				})
			}
			return nil, nil, "", 0, &UnifiedError{
				Code:      ErrCodeUDPPortOccupied,
				Transport: udpNet,
				Addr:      addr,
				Message:   "failed to bind UDP socket on configured address and port; TCP listener closed and rolled back",
				Cause:     err,
			}
		}
	}

	resolvedAddr := addr
	resolvedPort := portNum
	if tcpLn != nil {
		resolvedAddr = tcpLn.Addr().String()
		resolvedPort = extractPort(tcpLn.Addr())
	} else if udpPC != nil {
		resolvedAddr = udpPC.LocalAddr().String()
		resolvedPort = extractPort(udpPC.LocalAddr())
	}
	return tcpLn, udpPC, resolvedAddr, resolvedPort, nil
}

func (s *Server) bindUDPWithConfig(ctx context.Context, udpNet, addr string) (net.PacketConn, error) {
	var lc net.ListenConfig
	pc, err := lc.ListenPacket(ctx, udpNet, addr)
	if err != nil {
		return nil, err
	}
	if uc, ok := pc.(*net.UDPConn); ok {
		if s.cfg.UDPConfig.ReadBufferBytes > 0 {
			if err := uc.SetReadBuffer(s.cfg.UDPConfig.ReadBufferBytes); err != nil {
				_ = uc.Close()
				return nil, err
			}
		}
		if s.cfg.UDPConfig.WriteBufferBytes > 0 {
			if err := uc.SetWriteBuffer(s.cfg.UDPConfig.WriteBufferBytes); err != nil {
				_ = uc.Close()
				return nil, err
			}
		}
	}
	return pc, nil
}

func extractPort(addr net.Addr) int {
	if addr == nil {
		return 0
	}
	switch a := addr.(type) {
	case *net.TCPAddr:
		return a.Port
	case *net.UDPAddr:
		return a.Port
	default:
		_, portStr, err := net.SplitHostPort(addr.String())
		if err != nil {
			return 0
		}
		p, _ := strconv.Atoi(portStr)
		return p
	}
}

// =============================================================================
// Server Startup, Readiness, Serving, and Coordinated Shutdown
// =============================================================================

// Start validates configuration, binds the coordinated TCP and UDP endpoints on the same
// IP and numeric port (rolling back if either fails), launches the protocol engines in the
// background, and returns only after all enabled components are ready to serve traffic.
func (s *Server) Start(ctx context.Context) error {
	if s.closed.Load() || s.draining.Load() {
		return ErrServerClosed
	}
	if !s.started.CompareAndSwap(false, true) {
		return ErrAlreadyRunning
	}

	if err := s.prepareRuntimeLocked(); err != nil {
		s.started.Store(false)
		return err
	}

	tcpLn, udpPC, resolvedAddr, resolvedPort, err := s.bindCoordinatedEndpoints(ctx)
	if err != nil {
		s.started.Store(false)
		return err
	}

	return s.startWithEndpoints(ctx, tcpLn, udpPC, true, resolvedAddr, resolvedPort)
}

// ListenAndServe binds the coordinated TCP and UDP endpoints and blocks serving all enabled
// protocols until ctx is cancelled or Shutdown is called.
func (s *Server) ListenAndServe(ctx context.Context) error {
	if err := s.Start(ctx); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		return s.Shutdown(shutCtx)
	case <-s.serveDoneCh:
		return nil
	}
}

// ServeListeners starts the unified Server using caller-supplied TCP and/or UDP listeners.
// When both tcpLn and udpPC are provided, their bound numeric ports must match or ErrPortMismatch
// is returned. When ownSockets is false, Shutdown wakes the read/accept loops without closing
// caller-owned sockets.
func (s *Server) ServeListeners(ctx context.Context, tcpLn net.Listener, udpPC net.PacketConn, ownSockets bool) error {
	if s.closed.Load() || s.draining.Load() {
		if ownSockets {
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			if udpPC != nil {
				_ = udpPC.Close()
			}
		}
		return ErrServerClosed
	}
	if !s.started.CompareAndSwap(false, true) {
		return ErrAlreadyRunning
	}

	s.mu.RLock()
	needTCP := s.needsTCPLocked()
	needUDP := s.needsUDPLocked()
	s.mu.RUnlock()

	if needTCP && tcpLn == nil {
		s.started.Store(false)
		if ownSockets && udpPC != nil {
			_ = udpPC.Close()
		}
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "tcp", Message: "tcpLn is nil while TCP/HTTP/WS protocols are enabled"}
	}
	if needUDP && udpPC == nil {
		s.started.Store(false)
		if ownSockets && tcpLn != nil {
			_ = tcpLn.Close()
		}
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: "udpPC is nil while UDP protocol is enabled"}
	}

	var resolvedAddr string
	var resolvedPort int
	if tcpLn != nil && udpPC != nil {
		tcpPort := extractPort(tcpLn.Addr())
		udpPort := extractPort(udpPC.LocalAddr())
		if tcpPort != udpPort {
			s.started.Store(false)
			if ownSockets {
				_ = tcpLn.Close()
				_ = udpPC.Close()
			}
			return &UnifiedError{
				Code:      ErrCodePortMismatch,
				Transport: "tcp+udp",
				Message:   fmt.Sprintf("TCP listener port (%d) does not match UDP packet port (%d)", tcpPort, udpPort),
			}
		}
		resolvedAddr = tcpLn.Addr().String()
		resolvedPort = tcpPort
	} else if tcpLn != nil {
		resolvedAddr = tcpLn.Addr().String()
		resolvedPort = extractPort(tcpLn.Addr())
	} else if udpPC != nil {
		resolvedAddr = udpPC.LocalAddr().String()
		resolvedPort = extractPort(udpPC.LocalAddr())
	}

	if err := s.prepareRuntimeLocked(); err != nil {
		s.started.Store(false)
		if ownSockets {
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			if udpPC != nil {
				_ = udpPC.Close()
			}
		}
		return err
	}

	if err := s.startWithEndpoints(ctx, tcpLn, udpPC, ownSockets, resolvedAddr, resolvedPort); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		return s.Shutdown(shutCtx)
	case <-s.serveDoneCh:
		return nil
	}
}

func (s *Server) prepareRuntimeLocked() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.rebuildMatcherSnapshotLocked(); err != nil {
		return err
	}
	if s.cfg.EnableHTTP {
		if _, err := s.httpServer.Router().Compile(); err != nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "http", Message: "HTTP router compilation failed", Cause: err}
		}
	}
	if s.cfg.EnableWS {
		s.wsServer.Router().Freeze()
	}
	if s.cfg.EnableTCP {
		s.tcpServer.Router().Freeze()
	}
	for _, reg := range s.tcpServices {
		if reg.server != nil {
			reg.server.Router().Freeze()
		}
	}

	if s.cfg.TLS != nil {
		var extraALPN []string
		for _, name := range s.tcpSvcOrder {
			extraALPN = append(extraALPN, s.tcpServices[name].def.ALPNProtos...)
		}
		stdTLS, err := s.cfg.TLS.BuildStdTLS(
			extraALPN,
			s.cfg.EnableHTTP && s.cfg.HTTPConfig.Protocols.EnableHTTP2,
			s.cfg.EnableHTTP && s.cfg.HTTPConfig.Protocols.EnableHTTP1,
		)
		if err != nil {
			return err
		}
		// Refresh ALPN NextProtos dynamically if new ALPN TCPServices are registered at runtime.
		if len(s.cfg.TLS.NextProtos) == 0 {
			baseTLS := stdTLS
			stdTLS.GetConfigForClient = func(_ *tls.ClientHelloInfo) (*tls.Config, error) {
				snap := s.matcherSnap.Load()
				if snap == nil || len(snap.extraALPN) == 0 {
					return baseTLS, nil
				}
				clone := baseTLS.Clone()
				clone.GetConfigForClient = nil
				seen := make(map[string]struct{}, len(snap.extraALPN)+3)
				var protos []string
				addP := func(p string) {
					p = strings.TrimSpace(p)
					if p == "" {
						return
					}
					if _, ok := seen[p]; !ok {
						seen[p] = struct{}{}
						protos = append(protos, p)
					}
				}
				for _, p := range snap.extraALPN {
					addP(p)
				}
				addP("rawgo-tcp-v1")
				if s.cfg.EnableHTTP && s.cfg.HTTPConfig.Protocols.EnableHTTP2 {
					addP("h2")
				}
				if s.cfg.EnableHTTP && s.cfg.HTTPConfig.Protocols.EnableHTTP1 {
					addP("http/1.1")
				}
				clone.NextProtos = protos
				return clone, nil
			}
		}
		s.stdTLS = stdTLS
	}
	return nil
}

func (s *Server) startWithEndpoints(
	parentCtx context.Context,
	tcpLn net.Listener,
	udpPC net.PacketConn,
	ownSockets bool,
	resolvedAddr string,
	resolvedPort int,
) error {
	serveCtx, serveCancel := context.WithCancel(context.Background())

	s.mu.Lock()
	s.tcpLn = tcpLn
	s.udpPC = udpPC
	s.ownSockets = ownSockets
	s.boundAddr = resolvedAddr
	s.boundPort = resolvedPort
	s.serveCtxCancel = serveCancel
	if tcpLn != nil && s.cfg.EnableHTTP {
		s.httpChanLn = newChanListener(tcpLn.Addr(), s.cfg.MaxTCPConnections)
	}
	s.mu.Unlock()

	s.emitDiagnostic(DiagnosticEvent{
		Type:      EventServerStarting,
		LocalAddr: resolvedAddr,
	})

	// Launch HTTP server on internal channel listener if enabled.
	httpReady := make(chan struct{})
	if tcpLn != nil && s.cfg.EnableHTTP {
		s.wg.Add(1)
		go func(cl *chanListener) {
			defer s.wg.Done()
			defer cl.markDrained()
			close(httpReady)
			_ = s.httpServer.Serve(serveCtx, cl)
		}(s.httpChanLn)
	} else {
		close(httpReady)
	}

	// Launch UDP server on coordinated net.PacketConn if enabled.
	udpReady := make(chan struct{})
	if udpPC != nil {
		s.wg.Add(1)
		go func(pc net.PacketConn, own bool) {
			defer s.wg.Done()
			close(udpReady)
			_ = s.udpServer.ServePacketConn(serveCtx, pc, own)
		}(udpPC, ownSockets)
	} else {
		close(udpReady)
	}

	// Launch TCP accept & classification loop if enabled.
	tcpReady := make(chan struct{})
	if tcpLn != nil {
		s.wg.Add(1)
		go func(ln net.Listener, own bool) {
			defer s.wg.Done()
			defer s.acceptDoneOnce.Do(func() {
				close(s.acceptDoneCh)
			})
			defer func() {
				if !own {
					if dl, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
						_ = dl.SetDeadline(time.Time{})
					}
				}
			}()
			close(tcpReady)
			s.acceptTCPLoop(serveCtx, ln)
		}(tcpLn, ownSockets)
	} else {
		s.acceptDoneOnce.Do(func() {
			close(s.acceptDoneCh)
		})
		close(tcpReady)
	}

	// Watch parentCtx cancellation without holding s.wg during s.Shutdown (prevents self-wait deadlock).
	go func() {
		select {
		case <-parentCtx.Done():
			shutCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
			defer cancel()
			_ = s.Shutdown(shutCtx)
		case <-s.drainCh:
		case <-serveCtx.Done():
		}
	}()

	<-httpReady
	<-udpReady
	<-tcpReady

	s.ready.Store(true)
	s.readyOnce.Do(func() {
		close(s.readyCh)
	})
	s.emitDiagnostic(DiagnosticEvent{
		Type:      EventServerReady,
		LocalAddr: resolvedAddr,
	})
	return nil
}

// Ready reports whether all enabled TCP and UDP components are bound and actively serving.
func (s *Server) Ready() bool {
	return s.ready.Load() && !s.draining.Load() && !s.closed.Load()
}

// IsDraining reports whether Shutdown has been initiated.
func (s *Server) IsDraining() bool {
	return s.draining.Load()
}

// WaitReady blocks until the Server is ready to accept traffic on all enabled protocols
// or ctx expires.
func (s *Server) WaitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		if s.closed.Load() {
			return ErrServerClosed
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Addr returns the resolved local host:port string shared by TCP and UDP once started.
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.boundAddr
}

// Port returns the resolved numeric port shared by TCP and UDP once started.
func (s *Server) Port() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.boundPort
}

// TCPAddr returns the bound net.Addr of the TCP listener (or nil if not listening).
func (s *Server) TCPAddr() net.Addr {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.tcpLn == nil {
		return nil
	}
	return s.tcpLn.Addr()
}

// UDPAddr returns the bound net.Addr of the UDP packet endpoint (or nil if not listening).
func (s *Server) UDPAddr() net.Addr {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.udpPC == nil {
		return nil
	}
	return s.udpPC.LocalAddr()
}

// MetricsSnapshot returns an atomic point-in-time snapshot of unified and per-protocol telemetry.
func (s *Server) MetricsSnapshot() UnifiedMetricsSnapshot {
	cpuSnap := s.cpuBudget.Snapshot()
	return UnifiedMetricsSnapshot{
		BoundAddr:                        s.Addr(),
		BoundPort:                        s.Port(),
		Ready:                            s.Ready(),
		Draining:                         s.IsDraining(),
		AcceptedTCPConns:                 s.metrics.AcceptedTCPConns.Load(),
		ActiveTCPConns:                   s.metrics.ActiveTCPConns.Load(),
		RejectedTCPConnsOverload:         s.metrics.RejectedTCPConnsOverload.Load(),
		RejectedTCPConnsPerIP:            s.metrics.RejectedTCPConnsPerIP.Load(),
		PendingClassifications:           s.metrics.PendingClassifications.Load(),
		TLSHandshakeSuccesses:            s.metrics.TLSHandshakeSuccesses.Load(),
		TLSHandshakeFailures:             s.metrics.TLSHandshakeFailures.Load(),
		ClientIdentityRejections:         s.metrics.ClientIdentityRejections.Load(),
		PlaintextRejections:              s.metrics.PlaintextRejections.Load(),
		UnexpectedTLSRejections:          s.metrics.UnexpectedTLSRejections.Load(),
		ClassifiedHTTP1Conns:             s.metrics.ClassifiedHTTP1Conns.Load(),
		ClassifiedH2Conns:                s.metrics.ClassifiedH2Conns.Load(),
		ClassifiedH2CConns:               s.metrics.ClassifiedH2CConns.Load(),
		ClassifiedTCPEnvelopeConns:       s.metrics.ClassifiedTCPEnvelopeConns.Load(),
		ClassifiedCustomTCPConns:         s.metrics.ClassifiedCustomTCPConns.Load(),
		RejectedCustomTCPServiceOverload: s.metrics.RejectedCustomTCPServiceOverload.Load(),
		CustomTCPIdleTimeouts:            s.metrics.CustomTCPIdleTimeouts.Load(),
		UnknownProtocolRejections:        s.metrics.UnknownProtocolRejections.Load(),
		AmbiguousProtocolRejections:      s.metrics.AmbiguousProtocolRejections.Load(),
		SilentClientRejections:           s.metrics.SilentClientRejections.Load(),
		ClassificationTimeouts:           s.metrics.ClassificationTimeouts.Load(),
		TruncatedHandshakes:              s.metrics.TruncatedHandshakes.Load(),
		ClassificationLatencyP50Micros:   s.metrics.percentileMicros(0.50),
		ClassificationLatencyP95Micros:   s.metrics.percentileMicros(0.95),
		ClassificationLatencyP99Micros:   s.metrics.percentileMicros(0.99),
		CustomUDPPacketsHandled:          s.metrics.CustomUDPPacketsHandled.Load(),
		CustomUDPTruncatedDropped:        s.metrics.CustomUDPTruncatedDropped.Load(),
		CustomUDPOverloadDropped:         s.metrics.CustomUDPOverloadDropped.Load(),
		CustomUDPAmplificationBlocked:    s.metrics.CustomUDPAmplificationBlocked.Load(),
		CustomUDPPanicsRecovered:         s.metrics.CustomUDPPanicsRecovered.Load(),
		DiagnosticsAuthorizedRequests:    s.metrics.DiagnosticsAuthorizedRequests.Load(),
		DiagnosticsRejectedRequests:      s.metrics.DiagnosticsRejectedRequests.Load(),
		ProxyAcceptedConns:               s.metrics.ProxyAcceptedConns.Load(),
		ProxyRejectedConns:               s.metrics.ProxyRejectedConns.Load(),
		QUICPacketsHandled:               s.metrics.QUICPacketsHandled.Load(),
		ActiveCPU:                        cpuSnap.ActiveCPU,
		QueuedCPU:                        cpuSnap.QueuedCPU,
		CompletedCPU:                     cpuSnap.CompletedCPU,
		RejectedCPU:                      cpuSnap.RejectedCPU,
		CancelledCPU:                     cpuSnap.CancelledCPU,
		ShutdownCount:                    s.metrics.ShutdownCount.Load(),
		ShutdownTimeouts:                 s.metrics.ShutdownTimeouts.Load(),
		HTTP:                             s.httpServer.Metrics().Snapshot(),
		WS:                               s.wsServer.Metrics(),
		TCP:                              s.tcpServer.Metrics().Snapshot(),
		UDP:                              s.udpServer.Metrics().Snapshot(),
	}
}

// =============================================================================
// TCP Accept, TLS Inspection, Protocol Classification, and Handoff Loop
// =============================================================================

func (s *Server) acceptTCPLoop(ctx context.Context, ln net.Listener) {
	var tempDelay time.Duration
	for {
		rawConn, err := ln.Accept()
		if err != nil {
			if s.draining.Load() || s.closed.Load() || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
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
			return
		}
		tempDelay = 0

		if s.closed.Load() {
			_ = rawConn.Close()
			return
		}

		remoteAddrStr := ""
		remoteIP := ""
		if rawConn.RemoteAddr() != nil {
			remoteAddrStr = rawConn.RemoteAddr().String()
			remoteIP = extractHostIP(remoteAddrStr)
		}
		deferPerIPLimit := s.cfg.ProxyProtocol.Enabled && s.isTrustedProxyPeer(rawConn.RemoteAddr())

		// Global and per-IP connection admission control.
		s.connMu.Lock()
		if s.cfg.MaxTCPConnections > 0 && len(s.activeConns) >= s.cfg.MaxTCPConnections {
			s.connMu.Unlock()
			s.metrics.RejectedTCPConnsOverload.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventConnRejected,
				Transport:  "tcp",
				RemoteAddr: remoteAddrStr,
				ErrorCode:  ErrCodeOverloaded,
				Error:      ErrOverloaded.Error(),
			})
			_ = rawConn.Close()
			continue
		}
		if !deferPerIPLimit && s.cfg.MaxConnectionsPerIP > 0 && remoteIP != "" && s.connsByIP[remoteIP] >= s.cfg.MaxConnectionsPerIP {
			s.connMu.Unlock()
			s.metrics.RejectedTCPConnsPerIP.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventConnRejected,
				Transport:  "tcp",
				RemoteAddr: remoteAddrStr,
				ErrorCode:  ErrCodeRateLimited,
				Error:      ErrRateLimited.Error(),
			})
			_ = rawConn.Close()
			continue
		}
		tracked := &trackedHTTPConn{
			Conn:    rawConn,
			closeCh: make(chan struct{}),
		}
		connID := s.connSeq.Add(1)
		s.activeConns[connID] = tracked
		s.pendingConns[connID] = tracked
		trackedIP := ""
		if !deferPerIPLimit && remoteIP != "" {
			trackedIP = remoteIP
			s.connsByIP[trackedIP]++
		}
		s.connMu.Unlock()

		s.metrics.AcceptedTCPConns.Add(1)
		s.metrics.ActiveTCPConns.Add(1)
		s.tuneTCPSocket(rawConn)

		s.wg.Add(1)
		s.admitWG.Add(1)
		go func(id uint64, initialIP string, deferPerIP bool, rAddr string, c *trackedHTTPConn) {
			ip := initialIP
			var admitOnce sync.Once
			admitDone := func() {
				admitOnce.Do(s.admitWG.Done)
			}
			defer func() {
				admitDone()
				s.connMu.Lock()
				delete(s.activeConns, id)
				delete(s.pendingConns, id)
				if ip != "" {
					s.connsByIP[ip]--
					if s.connsByIP[ip] <= 0 {
						delete(s.connsByIP, ip)
					}
				}
				s.connMu.Unlock()
				s.metrics.ActiveTCPConns.Add(-1)
				s.wg.Done()
			}()
			s.classifyAndDispatchTCP(ctx, id, &ip, deferPerIP, rAddr, c, c.closeCh, admitDone)
		}(connID, trackedIP, deferPerIPLimit, remoteAddrStr, tracked)

		if s.draining.Load() {
			return
		}
	}
}

func extractHostIP(addrStr string) string {
	if addrStr == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(addrStr); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(addrStr, "[]")
}

func (s *Server) tuneTCPSocket(c net.Conn) {
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return
	}
	_ = tc.SetNoDelay(s.cfg.TCPNoDelay)
	_ = tc.SetKeepAlive(s.cfg.TCPKeepAlive)
	if s.cfg.TCPKeepAlive && s.cfg.TCPKeepAlivePeriod > 0 {
		_ = tc.SetKeepAlivePeriod(s.cfg.TCPKeepAlivePeriod)
	}
}

func (s *Server) classifyAndDispatchTCP(
	ctx context.Context,
	connID uint64,
	trackedIPPtr *string,
	deferPerIPLimit bool,
	remoteAddr string,
	rawConn net.Conn,
	rawCloseCh <-chan struct{},
	admitDone func(),
) {
	markClassified := func() {
		s.connMu.Lock()
		delete(s.pendingConns, connID)
		s.connMu.Unlock()
	}

	// Acquire bounded classification semaphore.
	select {
	case s.classifySem <- struct{}{}:
	default:
		s.metrics.RejectedTCPConnsOverload.Add(1)
		s.emitDiagnostic(DiagnosticEvent{
			Type:       EventConnRejected,
			Transport:  "tcp",
			RemoteAddr: remoteAddr,
			ErrorCode:  ErrCodeOverloaded,
			Error:      "MaxPendingClassifications limit reached",
		})
		_ = rawConn.Close()
		return
	}
	s.metrics.PendingClassifications.Add(1)
	semReleased := false
	releaseSem := func() {
		if !semReleased {
			semReleased = true
			s.metrics.PendingClassifications.Add(-1)
			<-s.classifySem
		}
	}
	defer releaseSem()

	startClassify := time.Now()
	snap := s.matcherSnap.Load()

	var (
		workConn net.Conn = rawConn
		tlsState *tls.ConnectionState
	)

	// Step 0: Optional Trusted PROXY Protocol v1 & v2 Unwrapping (prior to TLS & byte classification)
	if s.cfg.ProxyProtocol.Enabled {
		unwrapped, resolvedRemote, ppErr := s.unwrapProxyProtocol(rawConn, remoteAddr)
		if ppErr != nil {
			_ = rawConn.Close()
			return
		}
		workConn = unwrapped
		if resolvedRemote != "" {
			remoteAddr = resolvedRemote
		}
		if deferPerIPLimit {
			clientIP := extractHostIP(remoteAddr)
			s.connMu.Lock()
			if s.cfg.MaxConnectionsPerIP > 0 && clientIP != "" && s.connsByIP[clientIP] >= s.cfg.MaxConnectionsPerIP {
				s.connMu.Unlock()
				s.metrics.RejectedTCPConnsPerIP.Add(1)
				s.emitDiagnostic(DiagnosticEvent{
					Type:       EventConnRejected,
					Transport:  "tcp",
					RemoteAddr: remoteAddr,
					ErrorCode:  ErrCodeRateLimited,
					Error:      ErrRateLimited.Error(),
				})
				_ = workConn.Close()
				return
			}
			if clientIP != "" {
				s.connsByIP[clientIP]++
				if trackedIPPtr != nil {
					*trackedIPPtr = clientIP
				}
			}
			s.connMu.Unlock()
		}
	}

	// Step 1: TLS Policy & Handshake Inspection
	switch s.cfg.TLSMode {
	case TLSModeRequired:
		peekBuf, isTLS, peekErr := s.peekForTLSRecord(workConn, s.cfg.HandshakeTimeout)
		if peekErr != nil {
			s.recordClassifyFailure(remoteAddr, peekErr)
			_ = workConn.Close()
			return
		}
		if !isTLS {
			s.metrics.PlaintextRejections.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventSecurityRejected,
				Transport:  "tls",
				RemoteAddr: remoteAddr,
				ErrorCode:  ErrCodePlaintextRejectedOnTLSPort,
				Error:      ErrPlaintextRejectedOnTLSPort.Error(),
			})
			_ = workConn.Close()
			return
		}
		preConn := NewPrebufferedConn(workConn, peekBuf, nil, "")
		tlsConn, st, hsErr := s.performTLSHandshake(ctx, preConn, remoteAddr)
		if hsErr != nil {
			_ = workConn.Close()
			return
		}
		workConn = tlsConn
		tlsState = &st

	case TLSModeMixedOptional:
		peekBuf, isTLS, peekErr := s.peekForTLSRecord(workConn, s.cfg.ClassificationTimeout)
		if peekErr != nil {
			s.recordClassifyFailure(remoteAddr, peekErr)
			_ = workConn.Close()
			return
		}
		if isTLS {
			preConn := NewPrebufferedConn(workConn, peekBuf, nil, "")
			tlsConn, st, hsErr := s.performTLSHandshake(ctx, preConn, remoteAddr)
			if hsErr != nil {
				// Never downgrade a failed TLS handshake or rejected peer identity to plaintext.
				_ = workConn.Close()
				return
			}
			workConn = tlsConn
			tlsState = &st
		} else {
			workConn = NewPrebufferedConn(workConn, peekBuf, nil, "")
		}
	}

	// Step 2: Check TLS ALPN fast-path selection before any post-TLS byte peeking.
	if tlsState != nil && tlsState.NegotiatedProtocol != "" {
		alpn := tlsState.NegotiatedProtocol
		switch {
		case alpn == "h2" && s.cfg.EnableHTTP && s.cfg.HTTPConfig.Protocols.EnableHTTP2:
			markClassified()
			s.metrics.ClassifiedH2Conns.Add(1)
			dur := time.Since(startClassify)
			s.metrics.RecordClassificationLatency(dur)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventConnClassified,
				Transport:  "tcp",
				Protocol:   "h2",
				RemoteAddr: remoteAddr,
				Duration:   dur,
			})
			releaseSem()
			// Hand the unwrapped *tls.Conn directly to net/http.Server so TLSNextProto["h2"] executes natively.
			s.handoffToHTTP(workConn, rawCloseCh, admitDone)
			return

		case alpn == "rawgo-tcp-v1" && s.cfg.EnableTCP:
			markClassified()
			s.metrics.ClassifiedTCPEnvelopeConns.Add(1)
			dur := time.Since(startClassify)
			s.metrics.RecordClassificationLatency(dur)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventConnClassified,
				Transport:  "tcp",
				Protocol:   "rawgo-tcp-v1",
				RemoteAddr: remoteAddr,
				Duration:   dur,
			})
			releaseSem()
			_ = s.tcpServer.HandleConnWithAdmit(withServerDrainChan(ctx, s.drainCh), NewPrebufferedConn(workConn, nil, tlsState, "rawgo-tcp-v1"), admitDone)
			return

		default:
			var reg *registeredTCPService
			if snap != nil {
				reg = snap.alpnMap[alpn]
			}
			if reg != nil {
				markClassified()
				s.metrics.ClassifiedCustomTCPConns.Add(1)
				dur := time.Since(startClassify)
				s.metrics.RecordClassificationLatency(dur)
				s.emitDiagnostic(DiagnosticEvent{
					Type:       EventConnClassified,
					Transport:  "tcp",
					Protocol:   reg.def.Name,
					RemoteAddr: remoteAddr,
					Duration:   dur,
				})
				releaseSem()
				s.dispatchCustomTCPService(ctx, connID, remoteAddr, reg, NewPrebufferedConn(workConn, nil, tlsState, reg.def.Name), admitDone)
				return
			}
		}
	}

	if tlsState != nil && s.cfg.TLS != nil && s.cfg.TLS.RequireALPNForCustomTCP && tlsState.NegotiatedProtocol == "" {
		// If RequireALPNForCustomTCP is set and no ALPN was negotiated, only allow HTTP if enabled.
		if !s.cfg.EnableHTTP {
			s.metrics.UnknownProtocolRejections.Add(1)
			_ = workConn.Close()
			return
		}
	}

	// Step 3: Deterministic Lock-Free Byte-Prefix Classification
	var (
		matchers        []ProtocolMatcher
		serverFirstName string
		serverFirstWait time.Duration
	)
	if snap != nil {
		matchers = snap.matchers
		serverFirstName = snap.serverFirstName
		serverFirstWait = snap.serverFirstWait
	}

	selectedProto, preConn, classifyErr := classifyTCPStream(
		workConn,
		matchers,
		s.cfg.ClassificationTimeout,
		s.cfg.MaxClassificationBytes,
		s.cfg.TLSMode == TLSModeDisabled,
		serverFirstName,
		serverFirstWait,
		tlsState,
	)
	dur := time.Since(startClassify)
	s.metrics.RecordClassificationLatency(dur)

	if classifyErr != nil {
		s.recordClassifyFailure(remoteAddr, classifyErr)
		_ = workConn.Close()
		return
	}

	markClassified()
	s.emitDiagnostic(DiagnosticEvent{
		Type:       EventConnClassified,
		Transport:  "tcp",
		Protocol:   selectedProto,
		RemoteAddr: remoteAddr,
		Duration:   dur,
	})
	releaseSem()

	// Step 4: Protocol Handoff
	switch selectedProto {
	case "http/1.1":
		s.metrics.ClassifiedHTTP1Conns.Add(1)
		s.handoffToHTTP(preConn, rawCloseCh, admitDone)
	case "h2c":
		s.metrics.ClassifiedH2CConns.Add(1)
		s.handoffToHTTP(preConn, rawCloseCh, admitDone)
	case "rawgo-tcp-v1":
		s.metrics.ClassifiedTCPEnvelopeConns.Add(1)
		_ = s.tcpServer.HandleConnWithAdmit(withServerDrainChan(ctx, s.drainCh), preConn, admitDone)
	default:
		var reg *registeredTCPService
		if snap != nil {
			reg = snap.tcpByName[selectedProto]
		}
		if reg == nil {
			s.mu.RLock()
			reg = s.tcpServices[selectedProto]
			s.mu.RUnlock()
		}
		if reg == nil {
			s.metrics.UnknownProtocolRejections.Add(1)
			_ = preConn.Close()
			return
		}
		if reg.def.RequireTLS && tlsState == nil {
			s.metrics.PlaintextRejections.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventSecurityRejected,
				Transport:  "tcp",
				Protocol:   selectedProto,
				RemoteAddr: remoteAddr,
				ErrorCode:  ErrCodePlaintextRejectedOnTLSPort,
				Error:      "TCPService requires TLS",
			})
			_ = preConn.Close()
			return
		}
		s.metrics.ClassifiedCustomTCPConns.Add(1)
		s.dispatchCustomTCPService(ctx, connID, remoteAddr, reg, preConn, admitDone)
	}
}

func (s *Server) peekForTLSRecord(conn net.Conn, timeout time.Duration) ([]byte, bool, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	defer func() {
		_ = conn.SetReadDeadline(time.Time{})
	}()

	buf := make([]byte, 0, 5)
	tmp := make([]byte, 5)
	for len(buf) < 5 {
		n, err := conn.Read(tmp[:5-len(buf)])
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			res := inspectTLSClientHello(buf)
			if res == MatchImpossible {
				return buf, false, nil
			}
			if res == MatchDefinite {
				return buf, true, nil
			}
		}
		if err != nil {
			if len(buf) == 0 {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					return nil, false, ErrSilentClient
				}
				return nil, false, ErrTruncatedHandshake
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return buf, false, ErrClassificationTimeout
			}
			return buf, false, ErrTruncatedHandshake
		}
	}
	return buf, inspectTLSClientHello(buf) == MatchDefinite, nil
}

func (s *Server) performTLSHandshake(ctx context.Context, conn net.Conn, remoteAddr string) (*tls.Conn, tls.ConnectionState, error) {
	tlsConn := tls.Server(conn, s.stdTLS)
	hsTimeout := s.cfg.HandshakeTimeout
	if hsTimeout <= 0 {
		hsTimeout = 5 * time.Second
	}
	hsCtx, cancel := context.WithTimeout(ctx, hsTimeout)
	_ = tlsConn.SetDeadline(time.Now().Add(hsTimeout))
	err := tlsConn.HandshakeContext(hsCtx)
	cancel()
	_ = tlsConn.SetDeadline(time.Time{})
	if err != nil {
		s.metrics.TLSHandshakeFailures.Add(1)
		s.emitDiagnostic(DiagnosticEvent{
			Type:       EventTLSHandshakeFailed,
			Transport:  "tls",
			RemoteAddr: remoteAddr,
			ErrorCode:  ErrCodeTLSHandshakeFailed,
			Error:      err.Error(),
		})
		return nil, tls.ConnectionState{}, err
	}
	st := tlsConn.ConnectionState()
	if s.cfg.TLS != nil {
		if idErr := s.cfg.TLS.VerifyConnectionIdentity(st); idErr != nil {
			s.metrics.ClientIdentityRejections.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventSecurityRejected,
				Transport:  "tls",
				RemoteAddr: remoteAddr,
				ErrorCode:  ErrCodeClientIdentityRejected,
				Error:      idErr.Error(),
			})
			_ = tlsConn.Close()
			return nil, tls.ConnectionState{}, idErr
		}
	}
	s.metrics.TLSHandshakeSuccesses.Add(1)
	return tlsConn, st, nil
}

func (s *Server) recordClassifyFailure(remoteAddr string, err error) {
	var code ErrorCode
	switch {
	case errors.Is(err, ErrUnexpectedTLSOnPlaintextPort):
		s.metrics.UnexpectedTLSRejections.Add(1)
		code = ErrCodeUnexpectedTLSOnPlaintextPort
	case errors.Is(err, ErrUnknownProtocol):
		s.metrics.UnknownProtocolRejections.Add(1)
		code = ErrCodeUnknownProtocol
	case errors.Is(err, ErrAmbiguousProtocol):
		s.metrics.AmbiguousProtocolRejections.Add(1)
		code = ErrCodeAmbiguousProtocol
	case errors.Is(err, ErrSilentClient):
		s.metrics.SilentClientRejections.Add(1)
		code = ErrCodeSilentClient
	case errors.Is(err, ErrClassificationTimeout):
		s.metrics.ClassificationTimeouts.Add(1)
		code = ErrCodeClassificationTimeout
	default:
		s.metrics.TruncatedHandshakes.Add(1)
		code = ErrCodeTruncatedHandshake
	}
	s.emitDiagnostic(DiagnosticEvent{
		Type:       EventClassifyFailed,
		Transport:  "tcp",
		RemoteAddr: remoteAddr,
		ErrorCode:  code,
		Error:      err.Error(),
	})
}

type trackedHTTPConn struct {
	net.Conn
	closeCh   chan struct{}
	closeOnce sync.Once
}

func (c *trackedHTTPConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(func() {
		close(c.closeCh)
	})
	return err
}

func (c *trackedHTTPConn) Unwrap() net.Conn {
	return c.Conn
}

func (c *trackedHTTPConn) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(c.Conn, r)
}

func (c *trackedHTTPConn) WriteTo(w io.Writer) (int64, error) {
	return io.Copy(w, c.Conn)
}

func (c *trackedHTTPConn) CloseWrite() error {
	for cur := c.Conn; cur != nil; {
		if cw, ok := cur.(interface{ CloseWrite() error }); ok {
			return cw.CloseWrite()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return errors.New("unified: underlying connection does not support CloseWrite")
}

func (c *trackedHTTPConn) CloseRead() error {
	for cur := c.Conn; cur != nil; {
		if cr, ok := cur.(interface{ CloseRead() error }); ok {
			return cr.CloseRead()
		}
		if uw, ok := cur.(interface{ Unwrap() net.Conn }); ok {
			cur = uw.Unwrap()
			continue
		}
		break
	}
	return errors.New("unified: underlying connection does not support CloseRead")
}

func (c *trackedHTTPConn) TLSConnectionState() (tls.ConnectionState, bool) {
	if tp, ok := c.Conn.(interface{ TLSConnectionState() (tls.ConnectionState, bool) }); ok {
		return tp.TLSConnectionState()
	}
	if tc, ok := c.Conn.(*tls.Conn); ok {
		return tc.ConnectionState(), true
	}
	return tls.ConnectionState{}, false
}

func (s *Server) handoffToHTTP(conn net.Conn, rawCloseCh <-chan struct{}, admitDone func()) {
	if s.httpChanLn == nil {
		if admitDone != nil {
			admitDone()
		}
		_ = conn.Close()
		return
	}
	// If conn is a direct *tls.Conn (for example, ALPN "h2"), pass it directly to httpChanLn
	// so net/http.Server's c.rwc.(*tls.Conn) check succeeds for HTTP/2 dispatch, while blocking
	// on rawCloseCh so ActiveTCPConns, MaxTCPConnections, and per-IP connection counters remain
	// accurate for the entire HTTP/2 connection lifetime.
	if _, isDirectTLS := conn.(*tls.Conn); isDirectTLS {
		ok := s.httpChanLn.Enqueue(conn)
		if admitDone != nil {
			admitDone()
		}
		if !ok {
			return
		}
		if rawCloseCh != nil {
			<-rawCloseCh
		}
		return
	}

	tc := &trackedHTTPConn{
		Conn:    conn,
		closeCh: make(chan struct{}),
	}
	ok := s.httpChanLn.Enqueue(tc)
	if admitDone != nil {
		admitDone()
	}
	if !ok {
		return
	}
	// Wait until net/http or the hijacked WebSocket session closes the connection so
	// ActiveTCPConns and per-IP connection counters remain accurate across the connection's lifetime.
	<-tc.closeCh
}

func (s *Server) dispatchCustomTCPService(ctx context.Context, connID uint64, remoteAddr string, reg *registeredTCPService, conn *PrebufferedConn, admitDone func()) {
	defer func() {
		if admitDone != nil {
			admitDone()
		}
		_ = conn.Close()
	}()
	if s.closed.Load() {
		return
	}
	if reg.sem != nil {
		select {
		case reg.sem <- struct{}{}:
			defer func() { <-reg.sem }()
		default:
			s.metrics.RejectedCustomTCPServiceOverload.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventConnRejected,
				Transport:  "tcp",
				Protocol:   reg.def.Name,
				RemoteAddr: remoteAddr,
				ErrorCode:  ErrCodeOverloaded,
				Error:      "TCPService MaxConcurrentConns limit reached",
			})
			return
		}
	}

	if reg.def.ConnHandler != nil {
		var handlerConn net.Conn = conn
		if reg.def.IdleTimeout > 0 {
			var timeoutCounted atomic.Bool
			handlerConn = &idleDeadlineConn{
				PrebufferedConn: conn,
				idleTimeout:     reg.def.IdleTimeout,
				onTimeout: func() {
					if timeoutCounted.CompareAndSwap(false, true) {
						s.metrics.CustomTCPIdleTimeouts.Add(1)
					}
				},
			}
		}
		reg.mu.Lock()
		select {
		case <-reg.drainCh:
			reg.mu.Unlock()
			return
		default:
		}
		reg.activeConns[connID] = handlerConn
		reg.connWG.Add(1)
		reg.mu.Unlock()
		if admitDone != nil {
			admitDone()
		}

		defer func() {
			reg.mu.Lock()
			delete(reg.activeConns, connID)
			reg.mu.Unlock()
			reg.connWG.Done()
		}()

		// Create a per-connection drain notice channel closing when either the service or server drains.
		svcDrainCh := s.drainCh
		if reg.drainCh != nil {
			combined := make(chan struct{})
			doneWatch := make(chan struct{})
			defer close(doneWatch)
			go func() {
				select {
				case <-s.drainCh:
					close(combined)
				case <-reg.drainCh:
					close(combined)
				case <-doneWatch:
				}
			}()
			svcDrainCh = combined
		}

		_ = reg.def.ConnHandler(withServerDrainChan(ctx, svcDrainCh), handlerConn)
		return
	}
	if reg.server != nil {
		_ = reg.server.HandleConnWithAdmit(withServerDrainChan(ctx, s.drainCh), conn, admitDone)
	}
}

// =============================================================================
// Coordinated Deadline-Bounded Graceful Shutdown
// =============================================================================

// Shutdown gracefully stops accepting new connections and datagrams, closes or wakes the
// shared TCP and UDP endpoints, and concurrently drains in-flight HTTP requests, SSE streams,
// upgraded WebSocket sessions (sending CloseGoingAway 1001), RawGo TCP Envelope connections
// (sending MsgGoAway), custom TCP services, and UDP datagram workers within ctx's deadline.
// Calling Shutdown multiple times is safe and idempotent.
func (s *Server) Shutdown(ctx context.Context) error {
	dc := s.drainCtrl.Load()
	if !s.started.Load() {
		s.closed.Store(true)
		if dc != nil {
			dc.MarkClosed()
		}
		s.drainOnce.Do(func() {
			close(s.drainCh)
		})
		return nil
	}
	if dc != nil {
		dc.BeginDrain()
	}
	if !s.draining.CompareAndSwap(false, true) {
		// Already shutting down or stopped; wait for completion or ctx expiry.
		if ctx == nil {
			ctx = context.Background()
		}
		select {
		case <-s.serveDoneCh:
			return nil
		case <-ctx.Done():
			return &UnifiedError{Code: ErrCodeShutdownTimeout, Message: "shutdown deadline exceeded", Cause: ctx.Err(), Timeout: true}
		}
	}

	s.metrics.ShutdownCount.Add(1)
	s.ready.Store(false)
	s.drainOnce.Do(func() {
		close(s.drainCh)
	})
	if s.cfg.EnableHTTP && s.httpServer != nil {
		s.httpServer.BeginDrain()
	}

	defaultTimeout := s.cfg.ShutdownTimeout
	if dc != nil && dc.Policy().GracePeriod > 0 {
		defaultTimeout = dc.Policy().GracePeriod
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), defaultTimeout)
		defer cancel()
	} else if _, hasDeadline := ctx.Deadline(); !hasDeadline && defaultTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}

	s.emitDiagnostic(DiagnosticEvent{
		Type:      EventServerDraining,
		LocalAddr: s.Addr(),
	})

	// 1. Stop accepting new TCP connections from the kernel first.
	s.mu.RLock()
	tcpLn := s.tcpLn
	udpPC := s.udpPC
	ownSockets := s.ownSockets
	httpChanLn := s.httpChanLn
	serveCancel := s.serveCtxCancel
	customServices := make([]*registeredTCPService, 0, len(s.tcpServices))
	for _, reg := range s.tcpServices {
		customServices = append(customServices, reg)
	}
	s.mu.RUnlock()

	if tcpLn != nil {
		if ownSockets {
			_ = tcpLn.Close()
		} else if dl, ok := tcpLn.(interface{ SetDeadline(time.Time) error }); ok {
			// Wake acceptTCPLoop without closing caller-owned listener.
			_ = dl.SetDeadline(time.Now())
		}
	}

	// Wait for acceptTCPLoop to exit so zero new TCP sockets enter classification.
	select {
	case <-s.acceptDoneCh:
	case <-ctx.Done():
	}

	// 2. Give already-accepted pending connections a brief window to finish byte classification
	// (while cutting off silent unclassified sockets) before draining protocol engines.
	pendingGrace := 75 * time.Millisecond
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < pendingGrace {
			pendingGrace = rem
		}
	}
	s.connMu.Lock()
	for _, c := range s.pendingConns {
		_ = c.SetDeadline(time.Now().Add(pendingGrace))
	}
	s.connMu.Unlock()

	admittedDone := make(chan struct{})
	go func() {
		s.admitWG.Wait()
		close(admittedDone)
	}()
	select {
	case <-admittedDone:
	case <-ctx.Done():
	}

	// Drain any HTTP connections already queued in httpChanLn into net/http before closing sub-servers.
	if httpChanLn != nil {
		httpChanLn.DrainClose()
		select {
		case <-httpChanLn.drainedCh:
		case <-ctx.Done():
			httpChanLn.ForceClose()
		}
	}

	for _, reg := range customServices {
		reg.signalDrain()
	}

	// 3. Concurrently drain all four protocol engines (HTTP, hijacked WS, TCP + custom TCP, and UDP).
	var drainWG sync.WaitGroup
	errCh := make(chan error, 4+2*len(customServices))

	if s.cfg.EnableWS {
		drainWG.Add(1)
		go func() {
			defer drainWG.Done()
			if err := s.wsServer.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	if s.cfg.EnableHTTP {
		drainWG.Add(1)
		go func() {
			defer drainWG.Done()
			if dc != nil {
				_ = dc.WaitZeroInFlight(ctx)
			}
			if err := s.httpServer.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	if s.cfg.EnableTCP {
		drainWG.Add(1)
		go func() {
			defer drainWG.Done()
			if err := s.tcpServer.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	for _, reg := range customServices {
		if reg.server != nil {
			drainWG.Add(1)
			go func(sub *utcp.Server) {
				defer drainWG.Done()
				if err := sub.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
					errCh <- err
				}
			}(reg.server)
		} else {
			drainWG.Add(1)
			go func(r *registeredTCPService) {
				defer drainWG.Done()
				svcCtx := ctx
				var svcCancel context.CancelFunc
				if r.def.DrainTimeout > 0 {
					if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > r.def.DrainTimeout {
						svcCtx, svcCancel = context.WithTimeout(ctx, r.def.DrainTimeout)
						defer svcCancel()
					}
				}
				done := make(chan struct{})
				go func() {
					r.connWG.Wait()
					close(done)
				}()
				select {
				case <-done:
				case <-svcCtx.Done():
					r.mu.Lock()
					for _, c := range r.activeConns {
						_ = c.Close()
					}
					r.mu.Unlock()
					errCh <- svcCtx.Err()
				}
			}(reg)
		}
	}

	if udpPC != nil {
		drainWG.Add(1)
		go func() {
			defer drainWG.Done()
			if err := s.udpServer.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}()
	}

	drainDone := make(chan struct{})
	go func() {
		drainWG.Wait()
		close(errCh)
		if serveCancel != nil {
			serveCancel()
		}
		// Force-close any remaining straggler TCP connections after engine drain completes.
		s.connMu.Lock()
		for _, c := range s.activeConns {
			_ = c.Close()
		}
		s.connMu.Unlock()
		s.wg.Wait()
		close(drainDone)
	}()

	var finalErr error
	select {
	case <-drainDone:
		for e := range errCh {
			if e != nil {
				finalErr = &UnifiedError{
					Code:    ErrCodeShutdownTimeout,
					Message: "sub-protocol shutdown timed out",
					Cause:   e,
					Timeout: true,
				}
				break
			}
		}
	case <-ctx.Done():
		s.metrics.ShutdownTimeouts.Add(1)
		if serveCancel != nil {
			serveCancel()
		}
		s.connMu.Lock()
		for _, c := range s.activeConns {
			_ = c.Close()
		}
		s.connMu.Unlock()
		if udpPC != nil && ownSockets {
			_ = udpPC.Close()
		}
		finalErr = &UnifiedError{
			Code:    ErrCodeShutdownTimeout,
			Message: "graceful shutdown deadline exceeded before all connections/handlers drained",
			Cause:   ctx.Err(),
			Timeout: true,
		}
	}

	s.closed.Store(true)
	if dc != nil {
		dc.MarkClosed()
	}
	s.serveDoneOnce.Do(func() {
		close(s.serveDoneCh)
	})
	s.emitDiagnostic(DiagnosticEvent{
		Type:      EventServerStopped,
		LocalAddr: s.Addr(),
	})
	return finalErr
}

// ReadLineHelper reads a newline-delimited string from a net.Conn (useful for custom ConnHandler services).
func ReadLineHelper(r io.Reader, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 4096
	}
	var buf []byte
	var one [1]byte
	for len(buf) < maxBytes {
		n, err := r.Read(one[:])
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSuffix(string(buf), "\r"), nil
			}
			buf = append(buf, one[0])
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return strings.TrimSuffix(string(buf), "\r"), nil
			}
			return "", err
		}
	}
	return "", &UnifiedError{
		Code:      ErrCodeInvalidConfig,
		Transport: "tcp",
		Message:   fmt.Sprintf("line exceeded maxBytes (%d)", maxBytes),
	}
}
