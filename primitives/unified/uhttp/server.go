package uhttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Standard net/http contract aliases for ergonomic interoperability.
type (
	Handler        = http.Handler
	HandlerFunc    = http.HandlerFunc
	Request        = http.Request
	ResponseWriter = http.ResponseWriter
	Middleware     = func(http.Handler) http.Handler
)

// Sentinel errors for server configuration, lifecycle, and admission control.
var (
	ErrInvalidConfig      = errors.New("rawhttp: invalid server configuration")
	ErrServerClosed       = errors.New("rawhttp: server closed")
	ErrShutdownTimeout    = errors.New("rawhttp: graceful shutdown timed out before active requests drained")
	ErrServerOverloaded   = errors.New("rawhttp: server concurrency or queue limit exceeded")
	ErrResponseCommitted  = errors.New("rawhttp: response headers or body bytes already committed")
	ErrBodyTooLarge       = errors.New("rawhttp: request body exceeds configured size limit")
	ErrEmptyBody          = errors.New("rawhttp: request body is empty")
	ErrTrailingJSON       = errors.New("rawhttp: request body contains trailing data after root JSON value")
	ErrUnsupportedMedia   = errors.New("rawhttp: unsupported Content-Type media type")
	ErrUnsafeRedirect     = errors.New("rawhttp: unsafe or untrusted redirect destination")
	ErrInvalidOrigin      = errors.New("rawhttp: invalid or disallowed CORS origin")
	ErrCSRFInvalid        = errors.New("rawhttp: invalid or missing CSRF token")
	ErrUnauthenticated    = errors.New("rawhttp: authentication required")
	ErrForbidden          = errors.New("rawhttp: access forbidden")
	ErrPathTraversal      = errors.New("rawhttp: path traversal or disallowed file access")
	ErrUploadLimitReached = errors.New("rawhttp: multipart upload limit exceeded")
)

// ProtocolSupport describes the support status of a network/HTTP protocol in rawgo-http.
type ProtocolSupport struct {
	Protocol  string `json:"protocol"`
	Supported bool   `json:"supported"`
	Mechanism string `json:"mechanism"`
	Notes     string `json:"notes"`
}

// ProtocolSupportMatrix returns the explicit, verified protocol capability matrix
// for rawgo-http under Go 1.24+ / Go 1.27 standard library facilities.
func ProtocolSupportMatrix() []ProtocolSupport {
	return []ProtocolSupport{
		{
			Protocol:  "HTTP/1.1",
			Supported: true,
			Mechanism: "net/http native server + http.Protocols.SetHTTP1(true)",
			Notes:     "Full keep-alive, chunked transfer encoding, pipelining protections, and 101 Switching Protocols upgrades.",
		},
		{
			Protocol:  "HTTP/2 over TLS (h2)",
			Supported: true,
			Mechanism: "net/http native HTTP/2 + ALPN (h2) + http.Protocols.SetHTTP2(true)",
			Notes:     "Enabled by default for TLS listeners; supports multiplexing, flow control, and trailers.",
		},
		{
			Protocol:  "HTTP/2 Cleartext (h2c)",
			Supported: true,
			Mechanism: "net/http native http.Protocols.SetUnencryptedHTTP2(true)",
			Notes:     "Opt-in via ProtocolConfig.EnableUnencryptedHTTP2 for trusted internal networks and service meshes.",
		},
		{
			Protocol:  "Server-Sent Events (SSE)",
			Supported: true,
			Mechanism: "rawhttp.SSEStream + http.ResponseController.Flush/SetWriteDeadline",
			Notes:     "Works over both HTTP/1.1 and HTTP/2 with cooperative server shutdown and per-write deadlines.",
		},
		{
			Protocol:  "Connection Upgrades (WebSocket / Custom)",
			Supported: true,
			Mechanism: "http.ResponseController.Hijack + rawhttp.UpgradeConnection",
			Notes:     "Supported on HTTP/1.1 connections; tracked for active upgraded connection metrics.",
		},
		{
			Protocol:  "HTTP/3 (QUIC)",
			Supported: false,
			Mechanism: "Not present in Go 1.27 standard library",
			Notes:     "Intentionally omitted to preserve RawGo's strict zero-third-party-dependency guarantee.",
		},
	}
}

// ProtocolConfig controls which HTTP protocol versions the Server enables.
type ProtocolConfig struct {
	EnableHTTP1            bool
	EnableHTTP2            bool
	EnableUnencryptedHTTP2 bool
}

// TLSConfig configures HTTPS, dynamic certificate reload hooks, and optional client-certificate (mTLS) verification.
type TLSConfig struct {
	CertFile     string
	KeyFile      string
	CertPEM      []byte
	KeyPEM       []byte
	MinVersion   uint16
	MaxVersion   uint16
	CipherSuites []uint16
	ClientAuth   tls.ClientAuthType
	ClientCAPEM  []byte
	ClientCAs    *x509.CertPool
	// GetCertificate allows dynamic per-SNI or hot-reloaded certificate provisioning.
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)
}

// DynamicCertReloader loads and hot-reloads a TLS certificate/key pair from disk
// whenever the underlying file modification timestamps change, falling back to the
// last valid certificate if a reload encounters a transient partial write.
type DynamicCertReloader struct {
	certFile string
	keyFile  string
	mu       sync.RWMutex
	cert     *tls.Certificate
	certMod  time.Time
	keyMod   time.Time
	reloads  atomic.Uint64
}

// NewDynamicCertReloader creates a DynamicCertReloader and performs an initial certificate load.
func NewDynamicCertReloader(certFile, keyFile string) (*DynamicCertReloader, error) {
	if strings.TrimSpace(certFile) == "" || strings.TrimSpace(keyFile) == "" {
		return nil, fmt.Errorf("%w: both certFile and keyFile are required", ErrInvalidConfig)
	}
	r := &DynamicCertReloader{
		certFile: certFile,
		keyFile:  keyFile,
	}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// Reload checks file modification times and reloads the keypair if modified or not yet loaded.
func (r *DynamicCertReloader) Reload() error {
	cStat, err := os.Stat(r.certFile)
	if err != nil {
		return fmt.Errorf("rawhttp: stat cert %q: %w", r.certFile, err)
	}
	kStat, err := os.Stat(r.keyFile)
	if err != nil {
		return fmt.Errorf("rawhttp: stat key %q: %w", r.keyFile, err)
	}

	r.mu.RLock()
	unchanged := r.cert != nil && cStat.ModTime().Equal(r.certMod) && kStat.ModTime().Equal(r.keyMod)
	r.mu.RUnlock()
	if unchanged {
		return nil
	}

	pair, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("rawhttp: load x509 keypair: %w", err)
	}

	r.mu.Lock()
	r.cert = &pair
	r.certMod = cStat.ModTime()
	r.keyMod = kStat.ModTime()
	r.mu.Unlock()
	r.reloads.Add(1)
	return nil
}

// GetCertificate implements the tls.Config.GetCertificate callback, checking for updated
// certificate files on disk and returning the latest valid certificate.
func (r *DynamicCertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	_ = r.Reload()
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.cert == nil {
		return nil, errors.New("rawhttp: no certificate loaded")
	}
	return r.cert, nil
}

// ReloadCount returns the number of successful certificate loads/reloads performed.
func (r *DynamicCertReloader) ReloadCount() uint64 {
	return r.reloads.Load()
}

// BuildTLSConfig validates and constructs a hardened *tls.Config from TLSConfig.
func (tc TLSConfig) BuildTLSConfig() (*tls.Config, error) {
	minVer := tc.MinVersion
	if minVer == 0 {
		minVer = tls.VersionTLS12
	}
	if minVer < tls.VersionTLS12 {
		return nil, fmt.Errorf("%w: TLS MinVersion below TLS 1.2 is not permitted", ErrInvalidConfig)
	}
	if tc.MaxVersion != 0 && tc.MaxVersion < minVer {
		return nil, fmt.Errorf("%w: TLS MaxVersion cannot be less than MinVersion", ErrInvalidConfig)
	}

	out := &tls.Config{
		MinVersion:   minVer,
		MaxVersion:   tc.MaxVersion,
		CipherSuites: tc.CipherSuites,
		ClientAuth:   tc.ClientAuth,
		NextProtos:   []string{"h2", "http/1.1"},
	}

	if len(out.CipherSuites) == 0 {
		out.CipherSuites = []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
			tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		}
	}

	if tc.ClientCAs != nil {
		out.ClientCAs = tc.ClientCAs
	} else if len(tc.ClientCAPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(tc.ClientCAPEM) {
			return nil, fmt.Errorf("%w: failed to parse ClientCAPEM certificates", ErrInvalidConfig)
		}
		out.ClientCAs = pool
	}
	if tc.ClientAuth >= tls.VerifyClientCertIfGiven && out.ClientCAs == nil {
		return nil, fmt.Errorf("%w: ClientCAs or ClientCAPEM required when verifying client certificates", ErrInvalidConfig)
	}

	if tc.GetCertificate != nil {
		out.GetCertificate = tc.GetCertificate
	} else if len(tc.CertPEM) > 0 || len(tc.KeyPEM) > 0 {
		cert, err := tls.X509KeyPair(tc.CertPEM, tc.KeyPEM)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid CertPEM/KeyPEM: %v", ErrInvalidConfig, err)
		}
		out.Certificates = []tls.Certificate{cert}
	} else if tc.CertFile != "" || tc.KeyFile != "" {
		reloader, err := NewDynamicCertReloader(tc.CertFile, tc.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		out.GetCertificate = reloader.GetCertificate
	}

	return out, nil
}

// ServerConfig defines timeouts, limits, protocols, and lifecycle settings for a Server.
type ServerConfig struct {
	Addr                    string
	ReadHeaderTimeout       time.Duration
	ReadTimeout             time.Duration
	WriteTimeout            time.Duration
	StreamChunkWriteTimeout time.Duration
	IdleTimeout             time.Duration
	ShutdownTimeout         time.Duration
	MaxHeaderBytes          int
	MaxBodyBytes            int64
	MaxConnections          int
	MaxConcurrentRequests   int
	MaxQueuedRequests       int
	QueueTimeout            time.Duration
	ReleaseSlotOnStream     bool
	Protocols               ProtocolConfig
	TLS                     *TLSConfig
	TrustedProxies          TrustedProxyConfig
	ErrorHandler            func(w http.ResponseWriter, r *http.Request, err error)
}

// DefaultServerConfig returns production-hardened default settings for a Server.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Addr:              "127.0.0.1:8080",
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ShutdownTimeout:   10 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MiB
		MaxBodyBytes:      4 << 20, // 4 MiB default body ceiling unless overridden per route
		Protocols: ProtocolConfig{
			EnableHTTP1:            true,
			EnableHTTP2:            true,
			EnableUnencryptedHTTP2: false,
		},
	}
}

// Validate checks ServerConfig for invalid or contradictory values and returns actionable errors.
func (c *ServerConfig) Validate() error {
	if c.ReadHeaderTimeout < 0 {
		return fmt.Errorf("%w: ReadHeaderTimeout (%v) cannot be negative", ErrInvalidConfig, c.ReadHeaderTimeout)
	}
	if c.ReadTimeout < 0 {
		return fmt.Errorf("%w: ReadTimeout (%v) cannot be negative", ErrInvalidConfig, c.ReadTimeout)
	}
	if c.WriteTimeout < 0 {
		return fmt.Errorf("%w: WriteTimeout (%v) cannot be negative", ErrInvalidConfig, c.WriteTimeout)
	}
	if c.StreamChunkWriteTimeout < 0 {
		return fmt.Errorf("%w: StreamChunkWriteTimeout (%v) cannot be negative", ErrInvalidConfig, c.StreamChunkWriteTimeout)
	}
	if c.IdleTimeout < 0 {
		return fmt.Errorf("%w: IdleTimeout (%v) cannot be negative", ErrInvalidConfig, c.IdleTimeout)
	}
	if c.ShutdownTimeout < 0 {
		return fmt.Errorf("%w: ShutdownTimeout (%v) cannot be negative", ErrInvalidConfig, c.ShutdownTimeout)
	}
	if c.MaxHeaderBytes < 0 {
		return fmt.Errorf("%w: MaxHeaderBytes (%d) cannot be negative", ErrInvalidConfig, c.MaxHeaderBytes)
	}
	if c.MaxBodyBytes < 0 {
		return fmt.Errorf("%w: MaxBodyBytes (%d) cannot be negative", ErrInvalidConfig, c.MaxBodyBytes)
	}
	if c.MaxConnections < 0 {
		return fmt.Errorf("%w: MaxConnections (%d) cannot be negative", ErrInvalidConfig, c.MaxConnections)
	}
	if c.MaxConcurrentRequests < 0 {
		return fmt.Errorf("%w: MaxConcurrentRequests (%d) cannot be negative", ErrInvalidConfig, c.MaxConcurrentRequests)
	}
	if c.MaxQueuedRequests < 0 {
		return fmt.Errorf("%w: MaxQueuedRequests (%d) cannot be negative", ErrInvalidConfig, c.MaxQueuedRequests)
	}
	if c.MaxQueuedRequests > 0 && c.MaxConcurrentRequests == 0 {
		return fmt.Errorf("%w: MaxQueuedRequests (%d) requires MaxConcurrentRequests > 0", ErrInvalidConfig, c.MaxQueuedRequests)
	}
	if c.QueueTimeout < 0 {
		return fmt.Errorf("%w: QueueTimeout (%v) cannot be negative", ErrInvalidConfig, c.QueueTimeout)
	}
	if !c.Protocols.EnableHTTP1 && !c.Protocols.EnableHTTP2 && !c.Protocols.EnableUnencryptedHTTP2 {
		return fmt.Errorf("%w: at least one HTTP protocol (HTTP/1.1, HTTP/2, or h2c) must be enabled", ErrInvalidConfig)
	}
	if c.TLS != nil {
		if _, err := c.TLS.BuildTLSConfig(); err != nil {
			return err
		}
	}
	return nil
}

// ServerOption mutates a ServerConfig before constructing a Server.
type ServerOption func(*ServerConfig)

// WithAddr sets the listen address for the server.
func WithAddr(addr string) ServerOption {
	return func(c *ServerConfig) { c.Addr = addr }
}

// WithTimeouts configures read-header, read, write, idle, and shutdown timeouts.
func WithTimeouts(readHeader, read, write, idle, shutdown time.Duration) ServerOption {
	return func(c *ServerConfig) {
		c.ReadHeaderTimeout = readHeader
		c.ReadTimeout = read
		c.WriteTimeout = write
		c.IdleTimeout = idle
		c.ShutdownTimeout = shutdown
	}
}

// WithConcurrencyLimits sets admission control limits for concurrent and queued requests.
func WithConcurrencyLimits(maxConcurrent, maxQueued int, queueTimeout time.Duration) ServerOption {
	return func(c *ServerConfig) {
		c.MaxConcurrentRequests = maxConcurrent
		c.MaxQueuedRequests = maxQueued
		c.QueueTimeout = queueTimeout
	}
}

// WithMaxConnections sets the maximum number of simultaneous TCP connections.
func WithMaxConnections(maxConns int) ServerOption {
	return func(c *ServerConfig) { c.MaxConnections = maxConns }
}

// WithMaxBodyBytes sets the default maximum request body size in bytes.
func WithMaxBodyBytes(maxBytes int64) ServerOption {
	return func(c *ServerConfig) { c.MaxBodyBytes = maxBytes }
}

// WithTLS configures HTTPS / mTLS settings for the server.
func WithTLS(tlsCfg TLSConfig) ServerOption {
	return func(c *ServerConfig) { c.TLS = &tlsCfg }
}

// WithProtocols configures HTTP/1.1, HTTP/2, and h2c protocol support.
func WithProtocols(p ProtocolConfig) ServerOption {
	return func(c *ServerConfig) { c.Protocols = p }
}

// WithTrustedProxies configures trusted proxy CIDRs and forwarded header policies.
func WithTrustedProxies(tp TrustedProxyConfig) ServerOption {
	return func(c *ServerConfig) { c.TrustedProxies = tp }
}

// WithStreamOptions configures per-chunk write deadlines and optional unary admission slot
// release for long-lived HTTP streaming responses and SSE streams.
func WithStreamOptions(chunkWriteTimeout time.Duration, releaseSlotOnStream bool) ServerOption {
	return func(c *ServerConfig) {
		c.StreamChunkWriteTimeout = chunkWriteTimeout
		c.ReleaseSlotOnStream = releaseSlotOnStream
	}
}

type cleanupCtxKey struct{}
type serverCtxKey struct{}
type tlsStateCtxKey struct{}

func extractConnTLSState(c net.Conn) (tls.ConnectionState, bool) {
	for c != nil {
		if tc, ok := c.(*tls.Conn); ok {
			return tc.ConnectionState(), true
		}
		if tp, ok := c.(interface{ TLSConnectionState() (tls.ConnectionState, bool) }); ok {
			return tp.TLSConnectionState()
		}
		if uw, ok := c.(interface{ Unwrap() net.Conn }); ok {
			c = uw.Unwrap()
			continue
		}
		break
	}
	return tls.ConnectionState{}, false
}

type requestCleanupRegistry struct {
	mu  sync.Mutex
	fns []func() error
}

func (rc *requestCleanupRegistry) add(fn func() error) {
	if fn == nil {
		return
	}
	rc.mu.Lock()
	rc.fns = append(rc.fns, fn)
	rc.mu.Unlock()
}

func (rc *requestCleanupRegistry) runAll() {
	rc.mu.Lock()
	fns := rc.fns
	rc.fns = nil
	rc.mu.Unlock()
	for i := len(fns) - 1; i >= 0; i-- {
		_ = fns[i]()
	}
}

// RegisterRequestCleanup registers a cleanup callback (such as temporary upload file removal)
// to be executed automatically when the current HTTP request finishes.
func RegisterRequestCleanup(r *http.Request, fn func() error) bool {
	if r == nil || fn == nil {
		return false
	}
	if reg, ok := r.Context().Value(cleanupCtxKey{}).(*requestCleanupRegistry); ok && reg != nil {
		reg.add(fn)
		return true
	}
	return false
}

// ServerFromContext retrieves the owning *Server from a request context, if served by one.
func ServerFromContext(ctx context.Context) (*Server, bool) {
	if ctx == nil {
		return nil, false
	}
	s, ok := ctx.Value(serverCtxKey{}).(*Server)
	return s, ok && s != nil
}

// Server is RawGo's production-grade HTTP server wrapping net/http.Server with
// integrated routing, admission control, connection limits, stream draining,
// request cleanup, and bounded-cardinality metrics.
type Server struct {
	cfg          ServerConfig
	router       *Router
	handler      http.Handler
	coreHandler  http.Handler
	outerHandler atomic.Pointer[http.Handler]
	httpServer   *http.Server
	metrics      *MetricsCollector

	activeSlots chan struct{}
	queueSlots  chan struct{}

	mu           sync.Mutex
	draining     atomic.Bool
	closed       atomic.Bool
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
	inFlightWG   sync.WaitGroup
}

// New creates a new Server with its own integrated Router and default production configuration
// modified by opts. No network listeners or goroutines are started until Serve/ListenAndServe.
func New(opts ...ServerOption) (*Server, error) {
	cfg := DefaultServerConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	rt := NewRouter()
	return NewServer(cfg, rt)
}

// NewServer creates a Server with explicit ServerConfig and an http.Handler
// (which may be a *rawhttp.Router, standard *http.ServeMux, or any custom http.Handler).
func NewServer(cfg ServerConfig, handler http.Handler) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	var rt *Router
	if r, ok := handler.(*Router); ok && r != nil {
		rt = r
	} else {
		rt = NewRouter()
		if handler == nil {
			handler = rt
		}
	}

	s := &Server{
		cfg:        cfg,
		router:     rt,
		handler:    handler,
		metrics:    NewMetricsCollector(1024),
		shutdownCh: make(chan struct{}),
	}
	s.coreHandler = http.HandlerFunc(s.serveHTTPInner)

	if cfg.MaxConcurrentRequests > 0 {
		s.activeSlots = make(chan struct{}, cfg.MaxConcurrentRequests)
		if cfg.MaxQueuedRequests > 0 {
			s.queueSlots = make(chan struct{}, cfg.MaxQueuedRequests)
		}
	}

	var tlsCfg *tls.Config
	if cfg.TLS != nil {
		var err error
		tlsCfg, err = cfg.TLS.BuildTLSConfig()
		if err != nil {
			return nil, err
		}
	}

	protos := new(http.Protocols)
	protos.SetHTTP1(cfg.Protocols.EnableHTTP1)
	protos.SetHTTP2(cfg.Protocols.EnableHTTP2)
	protos.SetUnencryptedHTTP2(cfg.Protocols.EnableUnencryptedHTTP2)

	s.httpServer = &http.Server{
		Addr:              cfg.Addr,
		Handler:           s,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
		Protocols:         protos,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if ts, ok := extractConnTLSState(c); ok {
				return context.WithValue(ctx, tlsStateCtxKey{}, &ts)
			}
			return ctx
		},
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				s.metrics.activeConns.Add(1)
				s.metrics.totalConns.Add(1)
			case http.StateClosed, http.StateHijacked:
				s.metrics.activeConns.Add(-1)
				if state == http.StateHijacked {
					s.metrics.upgradedConns.Add(1)
				}
			}
		},
	}

	return s, nil
}

// Config returns a copy of the Server's configuration.
func (s *Server) Config() ServerConfig {
	return s.cfg
}

// Router returns the Server's integrated *Router.
func (s *Server) Router() *Router {
	return s.router
}

// Metrics returns the Server's bounded-cardinality *MetricsCollector.
func (s *Server) Metrics() *MetricsCollector {
	return s.metrics
}

// IsDraining reports whether the Server has begun graceful shutdown and is draining requests.
func (s *Server) IsDraining() bool {
	return s.draining.Load()
}

// ShutdownChan returns a read-only channel that is closed as soon as Shutdown begins,
// allowing long-lived SSE or streaming handlers to terminate cooperatively.
func (s *Server) ShutdownChan() <-chan struct{} {
	return s.shutdownCh
}

// SetOuterMiddleware installs (or clears when mw == nil) a lock-free outer HTTP middleware
// executed ahead of Server admission and routing on every ServeHTTP call.
func (s *Server) SetOuterMiddleware(mw Middleware) {
	if s == nil {
		return
	}
	if mw == nil {
		s.outerHandler.Store(nil)
		return
	}
	wrapped := mw(s.coreHandler)
	s.outerHandler.Store(&wrapped)
}

// ServeHTTP implements http.Handler, making Server directly usable as a handler component
// inside existing Go applications or test harnesses as well as a standalone network server.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := s.outerHandler.Load(); h != nil {
		(*h).ServeHTTP(w, r)
		return
	}
	s.serveHTTPInner(w, r)
}

func (s *Server) serveHTTPInner(w http.ResponseWriter, r *http.Request) {
	if s.closed.Load() {
		w.Header().Set("Connection", "close")
		w.Header().Set("Retry-After", "5")
		s.writeError(w, r, http.StatusServiceUnavailable, "Server is shutting down")
		return
	}
	if s.draining.Load() {
		w.Header().Set("Connection", "close")
	}

	s.inFlightWG.Add(1)
	defer s.inFlightWG.Done()

	if !s.acquireSlot(r.Context()) {
		s.metrics.overloadRejections.Add(1)
		w.Header().Set("Retry-After", "1")
		s.writeError(w, r, http.StatusServiceUnavailable, "Server overloaded: concurrency limit exceeded")
		return
	}

	start := time.Now()
	s.metrics.activeRequests.Add(1)
	s.metrics.totalRequests.Add(1)

	var unaryReleased atomic.Bool
	releaseUnary := func() bool {
		if unaryReleased.CompareAndSwap(false, true) {
			s.releaseSlot()
			s.metrics.activeRequests.Add(-1)
			return true
		}
		return false
	}
	defer releaseUnary()

	cleanupReg := &requestCleanupRegistry{}
	defer cleanupReg.runAll()

	ctx := context.WithValue(r.Context(), cleanupCtxKey{}, cleanupReg)
	ctx = context.WithValue(ctx, serverCtxKey{}, s)
	if r.TLS == nil {
		if ts, ok := r.Context().Value(tlsStateCtxKey{}).(*tls.ConnectionState); ok && ts != nil {
			r.TLS = ts
		}
	}
	if len(s.cfg.TrustedProxies.TrustedCIDRs) > 0 || s.cfg.TrustedProxies.TrustLoopback {
		id := ResolveClientIdentity(r, s.cfg.TrustedProxies)
		ctx = WithClientIdentity(ctx, id)
	}
	r = r.WithContext(ctx)

	rec := WrapResponseWriter(w)
	rec.setSlotReleaser(releaseUnary)
	if s.cfg.MaxBodyBytes > 0 && r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(rec, r.Body, s.cfg.MaxBodyBytes)
	}

	s.handler.ServeHTTP(rec, r)

	dur := time.Since(start)
	status := rec.Status()
	bytesOut := rec.BytesWritten()
	var bytesIn int64
	if r.ContentLength > 0 {
		bytesIn = r.ContentLength
	}

	routePattern := "UNMATCHED"
	if info, ok := MatchedRouteFromContext(r.Context()); ok && info.Pattern != "" {
		routePattern = info.Method + " " + info.Pattern
	} else if status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		routePattern = r.Method + " " + r.URL.Path
	}

	s.metrics.RecordRequest(routePattern, status, dur, bytesIn, bytesOut)
}

func (s *Server) acquireSlot(ctx context.Context) bool {
	if s.activeSlots == nil {
		return true
	}
	// Fast path: non-blocking check for an immediate active slot.
	select {
	case s.activeSlots <- struct{}{}:
		return true
	default:
	}

	// If no queue is configured, reject immediately.
	if s.queueSlots == nil {
		return false
	}

	// Try to enter the bounded waiting queue.
	select {
	case s.queueSlots <- struct{}{}:
		defer func() { <-s.queueSlots }()
	default:
		return false
	}

	qTimeout := s.cfg.QueueTimeout
	if qTimeout <= 0 {
		qTimeout = 2 * time.Second
	}
	timer := time.NewTimer(qTimeout)
	defer timer.Stop()

	select {
	case s.activeSlots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-s.shutdownCh:
		return false
	case <-timer.C:
		return false
	}
}

func (s *Server) releaseSlot() {
	if s.activeSlots != nil {
		<-s.activeSlots
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, status int, detail string) {
	if s.cfg.ErrorHandler != nil {
		s.cfg.ErrorHandler(w, r, ProblemDetails{
			Status: status,
			Title:  http.StatusText(status),
			Detail: detail,
		})
		return
	}
	_ = WriteProblem(w, r, ProblemDetails{
		Status: status,
		Title:  http.StatusText(status),
		Detail: detail,
	})
}

// Serve accepts incoming HTTP connections on ln until ctx is cancelled or Shutdown is called.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return fmt.Errorf("%w: listener cannot be nil", ErrInvalidConfig)
	}
	wrappedLn := s.wrapListener(ln)
	s.httpServer.BaseContext = func(_ net.Listener) context.Context {
		return ctx
	}

	stopWatcher := make(chan struct{})
	defer close(stopWatcher)
	go func() {
		select {
		case <-ctx.Done():
			shutTimeout := s.cfg.ShutdownTimeout
			if shutTimeout <= 0 {
				shutTimeout = 10 * time.Second
			}
			shutCtx, cancel := context.WithTimeout(context.Background(), shutTimeout)
			defer cancel()
			_ = s.Shutdown(shutCtx)
		case <-stopWatcher:
		}
	}()

	err := s.httpServer.Serve(wrappedLn)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ServeTLS accepts incoming HTTPS connections on ln using the provided certificate/key files
// (or the Server's configured TLSConfig if certFile and keyFile are empty).
func (s *Server) ServeTLS(ctx context.Context, ln net.Listener, certFile, keyFile string) error {
	if ln == nil {
		return fmt.Errorf("%w: listener cannot be nil", ErrInvalidConfig)
	}
	if certFile != "" || keyFile != "" {
		reloader, err := NewDynamicCertReloader(certFile, keyFile)
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.httpServer.TLSConfig == nil {
			s.httpServer.TLSConfig = &tls.Config{
				MinVersion: tls.VersionTLS12,
				NextProtos: []string{"h2", "http/1.1"},
			}
		} else {
			s.httpServer.TLSConfig = s.httpServer.TLSConfig.Clone()
		}
		s.httpServer.TLSConfig.GetCertificate = reloader.GetCertificate
		s.mu.Unlock()
	} else if s.httpServer.TLSConfig == nil || (len(s.httpServer.TLSConfig.Certificates) == 0 && s.httpServer.TLSConfig.GetCertificate == nil) {
		return fmt.Errorf("%w: ServeTLS requires certFile/keyFile or configured ServerConfig.TLS", ErrInvalidConfig)
	}

	tlsLn := tls.NewListener(s.wrapListener(ln), s.httpServer.TLSConfig)
	return s.Serve(ctx, tlsLn)
}

// ListenAndServe binds a TCP listener on Config().Addr and serves HTTP requests until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	addr := strings.TrimSpace(s.cfg.Addr)
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}

// ListenAndServeTLS binds a TCP listener on Config().Addr and serves HTTPS requests until ctx is cancelled.
func (s *Server) ListenAndServeTLS(ctx context.Context, certFile, keyFile string) error {
	addr := strings.TrimSpace(s.cfg.Addr)
	if addr == "" {
		addr = "127.0.0.1:8443"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.ServeTLS(ctx, ln, certFile, keyFile)
}

// BeginDrain marks the Server as draining and disables HTTP keep-alives immediately so
// subsequent responses carry "Connection: close" prior to closing idle sockets in Shutdown.
func (s *Server) BeginDrain() {
	s.draining.Store(true)
	s.httpServer.SetKeepAlivesEnabled(false)
	s.shutdownOnce.Do(func() {
		close(s.shutdownCh)
	})
}

// Shutdown initiates cooperative graceful shutdown, notifying streaming handlers via ShutdownChan(),
// stopping new listener accepts, and waiting up to ctx's deadline for in-flight requests to drain.
// If the deadline expires before active requests complete, Shutdown forcefully closes remaining
// connections and returns ErrShutdownTimeout.
func (s *Server) Shutdown(ctx context.Context) error {
	s.BeginDrain()
	defer s.closed.Store(true)

	if ctx == nil {
		var cancel context.CancelFunc
		timeout := s.cfg.ShutdownTimeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		ctx, cancel = context.WithTimeout(context.Background(), timeout)
		defer cancel()
	}

	if s.metrics.activeConns.Load() > 0 {
		grace := 15 * time.Millisecond
		if dl, ok := ctx.Deadline(); ok {
			if rem := time.Until(dl) / 4; rem < grace {
				grace = rem
			}
		}
		if grace > 0 {
			timer := time.NewTimer(grace)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
		}
	}

	srvErr := s.httpServer.Shutdown(ctx)

	// Also wait for any direct ServeHTTP in-flight requests to drain within ctx.
	doneCh := make(chan struct{})
	go func() {
		s.inFlightWG.Wait()
		close(doneCh)
	}()

	select {
	case <-doneCh:
	case <-ctx.Done():
		_ = s.httpServer.Close()
		return fmt.Errorf("%w: %v", ErrShutdownTimeout, ctx.Err())
	}

	if srvErr != nil {
		_ = s.httpServer.Close()
		if errors.Is(srvErr, context.DeadlineExceeded) || errors.Is(srvErr, context.Canceled) {
			return fmt.Errorf("%w: %v", ErrShutdownTimeout, srvErr)
		}
		return srvErr
	}
	return nil
}

func (s *Server) wrapListener(ln net.Listener) net.Listener {
	if s.cfg.MaxConnections <= 0 {
		return ln
	}
	return &limitListener{
		Listener: ln,
		sem:      make(chan struct{}, s.cfg.MaxConnections),
		metrics:  s.metrics,
	}
}

type limitListener struct {
	net.Listener
	sem     chan struct{}
	metrics *MetricsCollector
}

func (l *limitListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	select {
	case l.sem <- struct{}{}:
		return &limitListenerConn{Conn: conn, release: func() { <-l.sem }}, nil
	default:
		if l.metrics != nil {
			l.metrics.rejectedConns.Add(1)
		}
		_ = conn.Close()
		// Return a temporary-style retry by looping to the next Accept.
		return l.Accept()
	}
}

type limitListenerConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitListenerConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

func (c *limitListenerConn) Unwrap() net.Conn {
	return c.Conn
}

func (c *limitListenerConn) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(c.Conn, r)
}

func (c *limitListenerConn) WriteTo(w io.Writer) (int64, error) {
	return io.Copy(w, c.Conn)
}
