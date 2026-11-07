package utcp

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// =============================================================================
// TLS / mTLS Configuration and Zero-Downtime Certificate Rotation
// =============================================================================

// DynamicCertReloader holds an atomically swappable TLS certificate for zero-downtime
// server and client certificate rotation.
type DynamicCertReloader struct {
	certPtr atomic.Pointer[tls.Certificate]
}

// NewDynamicCertReloaderFromPEM initializes a reloader from in-memory PEM blocks.
func NewDynamicCertReloaderFromPEM(certPEM, keyPEM []byte) (*DynamicCertReloader, error) {
	r := &DynamicCertReloader{}
	if err := r.ReloadFromPEM(certPEM, keyPEM); err != nil {
		return nil, err
	}
	return r, nil
}

// NewDynamicCertReloaderFromFiles initializes a reloader from certificate and key file paths.
func NewDynamicCertReloaderFromFiles(certFile, keyFile string) (*DynamicCertReloader, error) {
	r := &DynamicCertReloader{}
	if err := r.ReloadFromFiles(certFile, keyFile); err != nil {
		return nil, err
	}
	return r, nil
}

// ReloadFromPEM parses and atomically activates a new X.509 keypair.
func (r *DynamicCertReloader) ReloadFromPEM(certPEM, keyPEM []byte) error {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: invalid TLS X509 keypair", err)
	}
	if len(pair.Certificate) > 0 && pair.Leaf == nil {
		if leaf, parseErr := x509.ParseCertificate(pair.Certificate[0]); parseErr == nil {
			pair.Leaf = leaf
		}
	}
	r.certPtr.Store(&pair)
	return nil
}

// ReloadFromFiles reads certFile and keyFile from disk and atomically activates the new keypair.
func (r *DynamicCertReloader) ReloadFromFiles(certFile, keyFile string) error {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: failed reading TLS cert file", err)
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: failed reading TLS key file", err)
	}
	return r.ReloadFromPEM(certPEM, keyPEM)
}

// GetCertificate satisfies tls.Config.GetCertificate for server TLS handshakes.
func (r *DynamicCertReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c := r.certPtr.Load()
	if c == nil {
		return nil, errors.New("rawtcp: no TLS certificate loaded")
	}
	return c, nil
}

// GetClientCertificate satisfies tls.Config.GetClientCertificate for client mTLS handshakes.
func (r *DynamicCertReloader) GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	c := r.certPtr.Load()
	if c == nil {
		return &tls.Certificate{}, nil
	}
	return c, nil
}

// TLSConfig defines transport security settings for Server and Client.
type TLSConfig struct {
	CertFile         string
	KeyFile          string
	CertPEM          []byte
	KeyPEM           []byte
	CAFile           string
	CAPEM            []byte
	ServerName       string
	ClientAuth       tls.ClientAuthType
	MinVersion       uint16
	MaxVersion       uint16
	NextProtos       []string
	Reloader         *DynamicCertReloader
	CustomVerifyPeer func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error
}

// BuildServerTLS constructs a hardened *tls.Config for a TCP Server.
func (cfg *TLSConfig) BuildServerTLS() (*tls.Config, error) {
	if cfg == nil {
		return nil, nil
	}
	minVer := cfg.MinVersion
	if minVer == 0 {
		minVer = tls.VersionTLS12
	}
	if minVer < tls.VersionTLS12 {
		return nil, NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: TLS MinVersion below TLS 1.2 is not permitted", nil)
	}

	out := &tls.Config{
		MinVersion:            minVer,
		MaxVersion:            cfg.MaxVersion,
		ClientAuth:            cfg.ClientAuth,
		NextProtos:            append([]string(nil), cfg.NextProtos...),
		VerifyPeerCertificate: cfg.CustomVerifyPeer,
	}

	if cfg.Reloader != nil {
		out.GetCertificate = cfg.Reloader.GetCertificate
	} else if len(cfg.CertPEM) > 0 || len(cfg.KeyPEM) > 0 {
		reloader, err := NewDynamicCertReloaderFromPEM(cfg.CertPEM, cfg.KeyPEM)
		if err != nil {
			return nil, err
		}
		out.GetCertificate = reloader.GetCertificate
	} else if cfg.CertFile != "" || cfg.KeyFile != "" {
		reloader, err := NewDynamicCertReloaderFromFiles(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, err
		}
		out.GetCertificate = reloader.GetCertificate
	} else {
		return nil, NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: server TLSConfig requires Reloader, CertPEM/KeyPEM, or CertFile/KeyFile", nil)
	}

	if len(cfg.CAPEM) > 0 || cfg.CAFile != "" {
		pool, err := loadCAPool(cfg.CAFile, cfg.CAPEM)
		if err != nil {
			return nil, err
		}
		out.ClientCAs = pool
	}
	return out, nil
}

// BuildClientTLS constructs a hardened *tls.Config for a TCP Client.
func (cfg *TLSConfig) BuildClientTLS(defaultServerName string) (*tls.Config, error) {
	if cfg == nil {
		return nil, nil
	}
	minVer := cfg.MinVersion
	if minVer == 0 {
		minVer = tls.VersionTLS12
	}
	if minVer < tls.VersionTLS12 {
		return nil, NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: client TLS MinVersion below TLS 1.2 is not permitted", nil)
	}
	serverName := cfg.ServerName
	if serverName == "" {
		serverName = defaultServerName
	}

	out := &tls.Config{
		MinVersion:            minVer,
		MaxVersion:            cfg.MaxVersion,
		ServerName:            serverName,
		NextProtos:            append([]string(nil), cfg.NextProtos...),
		VerifyPeerCertificate: cfg.CustomVerifyPeer,
	}

	if len(cfg.CAPEM) > 0 || cfg.CAFile != "" {
		pool, err := loadCAPool(cfg.CAFile, cfg.CAPEM)
		if err != nil {
			return nil, err
		}
		out.RootCAs = pool
	}

	if cfg.Reloader != nil {
		out.GetClientCertificate = cfg.Reloader.GetClientCertificate
	} else if len(cfg.CertPEM) > 0 || len(cfg.KeyPEM) > 0 {
		reloader, err := NewDynamicCertReloaderFromPEM(cfg.CertPEM, cfg.KeyPEM)
		if err != nil {
			return nil, err
		}
		out.GetClientCertificate = reloader.GetClientCertificate
	} else if cfg.CertFile != "" || cfg.KeyFile != "" {
		reloader, err := NewDynamicCertReloaderFromFiles(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, err
		}
		out.GetClientCertificate = reloader.GetClientCertificate
	}

	return out, nil
}

func loadCAPool(caFile string, caPEM []byte) (*x509.CertPool, error) {
	data := caPEM
	if len(data) == 0 && caFile != "" {
		var err error
		data, err = os.ReadFile(caFile)
		if err != nil {
			return nil, NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: failed reading CA file", err)
		}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, NewTCPError(ErrCodeHandshakeFailed, StageNotSent, "rawtcp: no valid certificates found in CA PEM", nil)
	}
	return pool, nil
}

// =============================================================================
// Verified Peer Identity, Authentication, and Authorization
// =============================================================================

// PeerIdentity represents the verified cryptographic and/or application-level identity
// of a connected peer.
type PeerIdentity struct {
	Principal             string
	CommonName            string
	Subject               string
	DNSNames              []string
	URIs                  []string
	CertFingerprintSHA256 string
	Roles                 []string
	Scopes                []string
	Authenticated         bool
	AuthMethod            string
	Attributes            map[string]string
}

// HasRole reports whether the PeerIdentity possesses role.
func (id *PeerIdentity) HasRole(role string) bool {
	if id == nil || !id.Authenticated {
		return false
	}
	for _, r := range id.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// HasScope reports whether the PeerIdentity possesses scope.
func (id *PeerIdentity) HasScope(scope string) bool {
	if id == nil || !id.Authenticated {
		return false
	}
	for _, s := range id.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// ExtractTLSIdentity extracts a verified *PeerIdentity from a completed TLS connection state
// when mutual TLS client certificates have been verified.
func ExtractTLSIdentity(state tls.ConnectionState) *PeerIdentity {
	if !state.HandshakeComplete || len(state.PeerCertificates) == 0 || len(state.VerifiedChains) == 0 {
		return nil
	}
	leaf := state.PeerCertificates[0]
	sum := sha256.Sum256(leaf.Raw)
	fp := hex.EncodeToString(sum[:])

	uris := make([]string, 0, len(leaf.URIs))
	for _, u := range leaf.URIs {
		if u != nil {
			uris = append(uris, u.String())
		}
	}
	principal := leaf.Subject.CommonName
	if principal == "" && len(uris) > 0 {
		principal = uris[0]
	}
	if principal == "" && len(leaf.DNSNames) > 0 {
		principal = leaf.DNSNames[0]
	}

	roles := make([]string, 0, len(leaf.Subject.OrganizationalUnit))
	roles = append(roles, leaf.Subject.OrganizationalUnit...)

	return &PeerIdentity{
		Principal:             principal,
		CommonName:            leaf.Subject.CommonName,
		Subject:               leaf.Subject.String(),
		DNSNames:              append([]string(nil), leaf.DNSNames...),
		URIs:                  uris,
		CertFingerprintSHA256: fp,
		Roles:                 roles,
		Authenticated:         true,
		AuthMethod:            "mtls",
	}
}

// Authenticator verifies an incoming request context and returns a verified *PeerIdentity.
type Authenticator interface {
	Authenticate(ctx *Context) (*PeerIdentity, error)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(ctx *Context) (*PeerIdentity, error)

func (fn AuthenticatorFunc) Authenticate(ctx *Context) (*PeerIdentity, error) {
	return fn(ctx)
}

// AuthMiddleware enforces authentication before route handlers execute.
// Routes listed in publicRoutes (or matching the MatchedPattern) bypass authentication.
// Once authenticated on a stateful connection, the identity is attached to ctx.Conn.
func AuthMiddleware(auth Authenticator, metrics *MetricsCollector, publicRoutes ...string) Middleware {
	pub := make(map[string]struct{}, len(publicRoutes))
	for _, r := range publicRoutes {
		pub[strings.TrimSpace(r)] = struct{}{}
	}
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			if ctx.Envelope != nil {
				if _, ok := pub[ctx.Envelope.Route]; ok {
					return next(ctx)
				}
			}
			if _, ok := pub[ctx.MatchedPattern]; ok {
				return next(ctx)
			}
			if ctx.Conn != nil {
				if id := ctx.Conn.Identity(); id != nil && id.Authenticated {
					return next(ctx)
				}
			}
			if auth == nil {
				if metrics != nil {
					metrics.AuthFailures.Add(1)
				}
				_ = ctx.ReplyError(ErrCodeUnauthorized, "authentication required")
				return ErrUnauthorized
			}
			id, err := auth.Authenticate(ctx)
			if err != nil || id == nil || !id.Authenticated {
				if metrics != nil {
					metrics.AuthFailures.Add(1)
				}
				_ = ctx.ReplyError(ErrCodeUnauthorized, "invalid credentials")
				if err != nil {
					return NewTCPError(ErrCodeUnauthorized, StageNotSent, "rawtcp: authentication failed", err)
				}
				return ErrUnauthorized
			}
			if ctx.Conn != nil {
				ctx.Conn.SetIdentity(id)
			}
			return next(ctx)
		}
	}
}

// AuthorizeMiddleware enforces that the authenticated PeerIdentity satisfies checkFn
// (and any "required_role" route metadata) before executing the handler.
func AuthorizeMiddleware(checkFn func(ctx *Context, id *PeerIdentity) bool, metrics *MetricsCollector) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			var id *PeerIdentity
			if ctx.Conn != nil {
				id = ctx.Conn.Identity()
			}
			if id == nil || !id.Authenticated {
				if metrics != nil {
					metrics.AuthFailures.Add(1)
				}
				_ = ctx.ReplyError(ErrCodeUnauthorized, "authentication required")
				return ErrUnauthorized
			}
			if reqRole, ok := ctx.RouteMeta["required_role"].(string); ok && reqRole != "" {
				if !id.HasRole(reqRole) {
					if metrics != nil {
						metrics.AuthzFailures.Add(1)
					}
					_ = ctx.ReplyError(ErrCodeForbidden, fmt.Sprintf("missing required role %q", reqRole))
					return ErrForbidden
				}
			}
			if checkFn != nil && !checkFn(ctx, id) {
				if metrics != nil {
					metrics.AuthzFailures.Add(1)
				}
				_ = ctx.ReplyError(ErrCodeForbidden, "access denied by policy")
				return ErrForbidden
			}
			return next(ctx)
		}
	}
}

// =============================================================================
// Bounded-Key Token-Bucket Rate Limiter
// =============================================================================

type bucketState struct {
	tokens   float64
	lastTick time.Time
}

// RateLimiter implements a thread-safe, bounded-key token-bucket rate limiter
// suitable for per-IP or per-principal message admission control.
type RateLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	maxKeys int
	buckets map[string]*bucketState
	order   []string
}

// NewRateLimiter constructs a token-bucket RateLimiter with bounded key retention.
func NewRateLimiter(ratePerSec float64, burst int, maxKeys int) *RateLimiter {
	if ratePerSec <= 0 {
		ratePerSec = 100
	}
	if burst <= 0 {
		burst = 50
	}
	if maxKeys <= 0 {
		maxKeys = 10000
	}
	return &RateLimiter{
		rate:    ratePerSec,
		burst:   float64(burst),
		maxKeys: maxKeys,
		buckets: make(map[string]*bucketState),
	}
}

// Allow reports whether 1 token is available for key at now.
func (rl *RateLimiter) Allow(key string) bool {
	if key == "" {
		key = "default"
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, exists := rl.buckets[key]
	if !exists {
		if len(rl.buckets) >= rl.maxKeys && len(rl.order) > 0 {
			oldest := rl.order[0]
			rl.order = rl.order[1:]
			delete(rl.buckets, oldest)
		}
		rl.buckets[key] = &bucketState{
			tokens:   rl.burst - 1,
			lastTick: now,
		}
		rl.order = append(rl.order, key)
		return true
	}

	elapsed := now.Sub(b.lastTick).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rl.rate
		if b.tokens > rl.burst {
			b.tokens = rl.burst
		}
		b.lastTick = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

// RateLimitMiddleware enforces rl on incoming messages, keying by authenticated principal
// or remote IP address when keyFn is nil.
func RateLimitMiddleware(rl *RateLimiter, keyFn func(*Context) string, metrics *MetricsCollector) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			if rl == nil {
				return next(ctx)
			}
			var key string
			if keyFn != nil {
				key = keyFn(ctx)
			} else if ctx.Conn != nil {
				if id := ctx.Conn.Identity(); id != nil && id.Principal != "" {
					key = "p:" + id.Principal
				} else {
					key = "ip:" + ctx.Conn.RemoteIP()
				}
			}
			if !rl.Allow(key) {
				if metrics != nil {
					metrics.RateLimitedCount.Add(1)
				}
				_ = ctx.ReplyError(ErrCodeRateLimited, "rate limit exceeded")
				return ErrRateLimited
			}
			return next(ctx)
		}
	}
}

// =============================================================================
// Idempotency Deduplication Store & Middleware
// =============================================================================

type idempRecord struct {
	status    uint16
	payload   []byte
	expiresAt time.Time
}

// IdempotencyStore caches responses for idempotent operations (identified by FlagIdempotent
// and/or Meta["idempotency_key"]) so safe client retries do not re-execute side effects.
type IdempotencyStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	entries    map[string]idempRecord
	order      []string
}

// NewIdempotencyStore constructs a bounded, TTL-backed idempotency response store.
func NewIdempotencyStore(ttl time.Duration, maxEntries int) *IdempotencyStore {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if maxEntries <= 0 {
		maxEntries = 10000
	}
	return &IdempotencyStore{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]idempRecord),
	}
}

// Lookup returns a cached response if key exists and has not expired.
func (s *IdempotencyStore) Lookup(key string) (uint16, []byte, bool) {
	if key == "" {
		return 0, nil, false
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.entries[key]
	if !ok {
		return 0, nil, false
	}
	if now.After(rec.expiresAt) {
		delete(s.entries, key)
		return 0, nil, false
	}
	cp := make([]byte, len(rec.payload))
	copy(cp, rec.payload)
	return rec.status, cp, true
}

// Store records a completed idempotent response.
func (s *IdempotencyStore) Store(key string, status uint16, payload []byte) {
	if key == "" {
		return
	}
	now := time.Now()
	cp := make([]byte, len(payload))
	copy(cp, payload)

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.entries[key]; !exists {
		if len(s.entries) >= s.maxEntries && len(s.order) > 0 {
			oldest := s.order[0]
			s.order = s.order[1:]
			delete(s.entries, oldest)
		}
		s.order = append(s.order, key)
	}
	s.entries[key] = idempRecord{
		status:    status,
		payload:   cp,
		expiresAt: now.Add(s.ttl),
	}
}

// IdempotencyMiddleware intercepts requests carrying Meta["idempotency_key"], returning
// the cached response if already processed and caching successful responses on first execution.
func IdempotencyMiddleware(store *IdempotencyStore, metrics *MetricsCollector) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx *Context) error {
			if store == nil || ctx.Envelope == nil {
				return next(ctx)
			}
			idemKey := ctx.Meta("idempotency_key")
			if idemKey == "" {
				return next(ctx)
			}
			scope := ctx.Envelope.Route + "|" + idemKey
			if ctx.Conn != nil && ctx.Conn.Identity() != nil {
				scope = ctx.Conn.Identity().Principal + "|" + scope
			}
			if status, cachedPayload, ok := store.Lookup(scope); ok {
				if metrics != nil {
					metrics.IdempotentReplays.Add(1)
				}
				return ctx.Reply(status, cachedPayload)
			}
			if ctx.Conn != nil {
				ctx.Conn.enableResponseCapture()
			}
			err := next(ctx)
			if ctx.Conn != nil {
				if captured, status, ok := ctx.Conn.takeCapturedResponse(); ok && status < 500 && (err == nil || errors.Is(err, ErrClosed) || errors.Is(err, ErrShortWrite)) {
					store.Store(scope, status, captured)
				}
			}
			return err
		}
	}
}

// =============================================================================
// Operational Observability, Secret Redaction, and Bounded Telemetry
// =============================================================================

// SensitiveMetadataKeys lists metadata keys that are automatically redacted in logs and events.
var SensitiveMetadataKeys = map[string]struct{}{
	"authorization": {},
	"token":         {},
	"access_token":  {},
	"refresh_token": {},
	"password":      {},
	"secret":        {},
	"api_key":       {},
	"apikey":        {},
	"credential":    {},
	"cookie":        {},
}

// RedactSensitiveMeta returns a copy of meta with sensitive values replaced by "[REDACTED]".
func RedactSensitiveMeta(meta map[string]string) map[string]string {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]string, len(meta))
	for k, v := range meta {
		lower := strings.ToLower(strings.TrimSpace(k))
		if _, sensitive := SensitiveMetadataKeys[lower]; sensitive || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "password") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

// EventType identifies a structured lifecycle or operational event.
type EventType string

const (
	EventServerStarted    EventType = "SERVER_STARTED"
	EventServerStopping   EventType = "SERVER_STOPPING"
	EventServerStopped    EventType = "SERVER_STOPPED"
	EventConnAccepted     EventType = "CONN_ACCEPTED"
	EventConnRejected     EventType = "CONN_REJECTED"
	EventConnClosed       EventType = "CONN_CLOSED"
	EventTLSHandshakeFail EventType = "TLS_HANDSHAKE_FAILED"
	EventSlowPeerAborted  EventType = "SLOW_PEER_ABORTED"
	EventProtocolError    EventType = "PROTOCOL_ERROR"
	EventClientConnected  EventType = "CLIENT_CONNECTED"
	EventClientReconnect  EventType = "CLIENT_RECONNECT"
	EventClientUncertain  EventType = "CLIENT_UNCERTAIN_OUTCOME"
	EventRequestCancelled EventType = "REQUEST_CANCELLED"
)

// Event represents a structured diagnostic event emitted to an application-supplied EventHook.
type Event struct {
	Type       EventType
	Timestamp  time.Time
	ConnID     uint64
	RemoteAddr string
	Route      string
	Duration   time.Duration
	Error      error
	Meta       map[string]string
}

// EventHook receives structured lifecycle and error events without unbounded logging overhead.
type EventHook func(ev Event)

// Latency bucket upper bounds in microseconds:
// [0]: <=100us, [1]: <=500us, [2]: <=1ms, [3]: <=5ms, [4]: <=25ms, [5]: <=100ms, [6]: <=500ms, [7]: <=1s, [8]: >1s
var latencyBucketBoundsMicros = [8]int64{100, 500, 1000, 5000, 25000, 100000, 500000, 1000000}

// MetricsCollector aggregates lock-free atomic counters and bounded latency histograms.
type MetricsCollector struct {
	ActiveConns            atomic.Int64
	TotalConns             atomic.Uint64
	RejectedConns          atomic.Uint64
	PendingHandshakes      atomic.Int64
	TLSHandshakeFailures   atomic.Uint64
	AuthFailures           atomic.Uint64
	AuthzFailures          atomic.Uint64
	FramesRead             atomic.Uint64
	FramesWritten          atomic.Uint64
	BytesRead              atomic.Uint64
	BytesWritten           atomic.Uint64
	FramingErrors          atomic.Uint64
	ProtocolErrors         atomic.Uint64
	RouteNotFoundCount     atomic.Uint64
	RateLimitedCount       atomic.Uint64
	QueueFullRejections    atomic.Uint64
	InFlightRequests       atomic.Int64
	PanicsRecovered        atomic.Uint64
	SlowPeerDisconnects    atomic.Uint64
	ClientReconnects       atomic.Uint64
	LateResponsesDiscarded atomic.Uint64
	UncertainOutcomes      atomic.Uint64
	CorruptedConnsEvicted  atomic.Uint64
	IdempotentReplays      atomic.Uint64
	RemoteCancelsSent      atomic.Uint64
	RemoteCancelsReceived  atomic.Uint64
	AcksSent               atomic.Uint64
	AcksReceived           atomic.Uint64

	latencyBuckets [9]atomic.Uint64
	latencyCount   atomic.Uint64
	latencySumUs   atomic.Uint64
}

// NewMetricsCollector constructs an initialized *MetricsCollector.
func NewMetricsCollector() *MetricsCollector {
	return &MetricsCollector{}
}

// ObserveLatency records a handler or RPC request latency in the lock-free histogram.
func (m *MetricsCollector) ObserveLatency(d time.Duration) {
	if m == nil {
		return
	}
	us := d.Microseconds()
	if us < 0 {
		us = 0
	}
	m.latencyCount.Add(1)
	m.latencySumUs.Add(uint64(us))
	for i, bound := range latencyBucketBoundsMicros {
		if us <= bound {
			m.latencyBuckets[i].Add(1)
			return
		}
	}
	m.latencyBuckets[8].Add(1)
}

// MetricsSnapshot is a point-in-time read-only view of MetricsCollector.
type MetricsSnapshot struct {
	ActiveConns            int64
	TotalConns             uint64
	RejectedConns          uint64
	PendingHandshakes      int64
	TLSHandshakeFailures   uint64
	AuthFailures           uint64
	AuthzFailures          uint64
	FramesRead             uint64
	FramesWritten          uint64
	BytesRead              uint64
	BytesWritten           uint64
	FramingErrors          uint64
	ProtocolErrors         uint64
	RouteNotFoundCount     uint64
	RateLimitedCount       uint64
	QueueFullRejections    uint64
	InFlightRequests       int64
	PanicsRecovered        uint64
	SlowPeerDisconnects    uint64
	ClientReconnects       uint64
	LateResponsesDiscarded uint64
	UncertainOutcomes      uint64
	CorruptedConnsEvicted  uint64
	IdempotentReplays      uint64
	RemoteCancelsSent      uint64
	RemoteCancelsReceived  uint64
	AcksSent               uint64
	AcksReceived           uint64
	LatencyCount           uint64
	LatencyAvgMicros       uint64
	LatencyP50Micros       int64
	LatencyP95Micros       int64
	LatencyP99Micros       int64
}

// Snapshot returns a consistent point-in-time MetricsSnapshot.
func (m *MetricsCollector) Snapshot() MetricsSnapshot {
	if m == nil {
		return MetricsSnapshot{}
	}
	var buckets [9]uint64
	for i := 0; i < 9; i++ {
		buckets[i] = m.latencyBuckets[i].Load()
	}
	cnt := m.latencyCount.Load()
	sum := m.latencySumUs.Load()
	var avg uint64
	if cnt > 0 {
		avg = sum / cnt
	}
	return MetricsSnapshot{
		ActiveConns:            m.ActiveConns.Load(),
		TotalConns:             m.TotalConns.Load(),
		RejectedConns:          m.RejectedConns.Load(),
		PendingHandshakes:      m.PendingHandshakes.Load(),
		TLSHandshakeFailures:   m.TLSHandshakeFailures.Load(),
		AuthFailures:           m.AuthFailures.Load(),
		AuthzFailures:          m.AuthzFailures.Load(),
		FramesRead:             m.FramesRead.Load(),
		FramesWritten:          m.FramesWritten.Load(),
		BytesRead:              m.BytesRead.Load(),
		BytesWritten:           m.BytesWritten.Load(),
		FramingErrors:          m.FramingErrors.Load(),
		ProtocolErrors:         m.ProtocolErrors.Load(),
		RouteNotFoundCount:     m.RouteNotFoundCount.Load(),
		RateLimitedCount:       m.RateLimitedCount.Load(),
		QueueFullRejections:    m.QueueFullRejections.Load(),
		InFlightRequests:       m.InFlightRequests.Load(),
		PanicsRecovered:        m.PanicsRecovered.Load(),
		SlowPeerDisconnects:    m.SlowPeerDisconnects.Load(),
		ClientReconnects:       m.ClientReconnects.Load(),
		LateResponsesDiscarded: m.LateResponsesDiscarded.Load(),
		UncertainOutcomes:      m.UncertainOutcomes.Load(),
		CorruptedConnsEvicted:  m.CorruptedConnsEvicted.Load(),
		IdempotentReplays:      m.IdempotentReplays.Load(),
		RemoteCancelsSent:      m.RemoteCancelsSent.Load(),
		RemoteCancelsReceived:  m.RemoteCancelsReceived.Load(),
		AcksSent:               m.AcksSent.Load(),
		AcksReceived:           m.AcksReceived.Load(),
		LatencyCount:           cnt,
		LatencyAvgMicros:       avg,
		LatencyP50Micros:       percentileMicros(buckets, cnt, 0.50),
		LatencyP95Micros:       percentileMicros(buckets, cnt, 0.95),
		LatencyP99Micros:       percentileMicros(buckets, cnt, 0.99),
	}
}

func percentileMicros(buckets [9]uint64, total uint64, q float64) int64 {
	if total == 0 {
		return 0
	}
	target := uint64(float64(total) * q)
	if target == 0 {
		target = 1
	}
	var cum uint64
	for i := 0; i < 8; i++ {
		cum += buckets[i]
		if cum >= target {
			return latencyBucketBoundsMicros[i]
		}
	}
	return 2000000
}
