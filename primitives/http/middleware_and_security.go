package rawhttp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

type securityCtxKey int

const (
	requestIDCtxKey      securityCtxKey = 1
	correlationIDCtxKey  securityCtxKey = 2
	clientIdentityCtxKey securityCtxKey = 3
	csrfTokenCtxKey      securityCtxKey = 4
	principalCtxKey      securityCtxKey = 5
)

// Chain composes middlewares around h in deterministic outer-to-inner order:
// Chain(h, m1, m2, m3) executes m1 -> m2 -> m3 -> h.
func Chain(h http.Handler, mw ...Middleware) http.Handler {
	if h == nil {
		h = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	for i := len(mw) - 1; i >= 0; i-- {
		if mw[i] != nil {
			h = mw[i](h)
		}
	}
	return h
}

// RecoveryConfig configures panic recovery behavior.
type RecoveryConfig struct {
	// OnPanic is invoked with the request, recovered value, stack trace, and whether
	// the response was already committed when the panic occurred.
	OnPanic func(r *http.Request, recovered any, stack []byte, committed bool)
	// RePanicErrAbortHandler preserves net/http's special handling of http.ErrAbortHandler when true.
	RePanicErrAbortHandler bool
}

// RecoveryMiddleware catches handler panics, invokes internal diagnostics without leaking
// stack traces or secrets to the client, and writes a safe 500 error response ONLY if
// the response has not yet been committed.
func RecoveryMiddleware(cfg ...RecoveryConfig) Middleware {
	var c RecoveryConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec, ownedRec := acquireResponseRecorder(w)
			defer func() {
				if v := recover(); v != nil {
					if c.RePanicErrAbortHandler {
						if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
							releaseResponseRecorder(rec, ownedRec)
							panic(v)
						}
					}
					if srv, ok := ServerFromContext(r.Context()); ok {
						srv.metrics.totalPanics.Add(1)
					}
					committed := rec.Committed()
					stack := debug.Stack()
					if c.OnPanic != nil {
						c.OnPanic(r, v, stack, committed)
					}
					if !committed {
						_ = WriteProblem(rec, r, ProblemDetails{
							Status: http.StatusInternalServerError,
							Title:  "Internal Server Error",
							Code:   "internal_panic_recovered",
							Detail: "An unexpected internal server error occurred.",
						})
					}
				}
				releaseResponseRecorder(rec, ownedRec)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// RequestIDConfig configures request ID and correlation ID propagation.
type RequestIDConfig struct {
	HeaderName        string
	CorrelationHeader string
	TrustIncoming     bool
	Generator         func() string
}

// RequestIDFromContext returns the active request ID from ctx, or "".
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(requestIDCtxKey).(string); ok {
		return id
	}
	return ""
}

// CorrelationIDFromContext returns the correlation or trace ID from ctx, or "".
func CorrelationIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(correlationIDCtxKey).(string); ok {
		return id
	}
	return ""
}

// RequestIDMiddleware attaches a validated or newly generated Request-ID (and optional
// Correlation-ID / W3C traceparent) to the request context and response headers.
func RequestIDMiddleware(cfg ...RequestIDConfig) Middleware {
	c := RequestIDConfig{
		HeaderName:        "X-Request-ID",
		CorrelationHeader: "X-Correlation-ID",
		TrustIncoming:     true,
		Generator:         generateRandomID,
	}
	if len(cfg) > 0 {
		if cfg[0].HeaderName != "" {
			c.HeaderName = cfg[0].HeaderName
		}
		if cfg[0].CorrelationHeader != "" {
			c.CorrelationHeader = cfg[0].CorrelationHeader
		}
		c.TrustIncoming = cfg[0].TrustIncoming
		if cfg[0].Generator != nil {
			c.Generator = cfg[0].Generator
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var reqID string
			if c.TrustIncoming {
				candidate := strings.TrimSpace(r.Header.Get(c.HeaderName))
				if isValidRequestID(candidate) {
					reqID = candidate
				}
			}
			if reqID == "" {
				reqID = c.Generator()
			}

			corrID := strings.TrimSpace(r.Header.Get(c.CorrelationHeader))
			if !isValidRequestID(corrID) {
				// Fall back to W3C traceparent trace-id if present and valid.
				if tp := strings.TrimSpace(r.Header.Get("Traceparent")); tp != "" {
					parts := strings.Split(tp, "-")
					if len(parts) == 4 && len(parts[1]) == 32 && isValidRequestID(parts[1]) {
						corrID = parts[1]
					}
				}
			}
			if corrID == "" {
				corrID = reqID
			}

			w.Header().Set(c.HeaderName, reqID)
			ctx := context.WithValue(r.Context(), requestIDCtxKey, reqID)
			ctx = context.WithValue(ctx, correlationIDCtxKey, corrID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isValidRequestID(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 0x21 || ch > 0x7E {
			return false
		}
	}
	return true
}

func generateRandomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// ClientIdentity holds the resolved client IP, scheme, and host after applying TrustedProxyConfig.
type ClientIdentity struct {
	ClientIP     string `json:"client_ip"`
	PeerIP       string `json:"peer_ip"`
	Scheme       string `json:"scheme"`
	Host         string `json:"host"`
	ProxyTrusted bool   `json:"proxy_trusted"`
}

// WithClientIdentity stores a resolved ClientIdentity in ctx.
func WithClientIdentity(ctx context.Context, id ClientIdentity) context.Context {
	return context.WithValue(ctx, clientIdentityCtxKey, id)
}

// ClientIdentityFromContext retrieves the resolved ClientIdentity from ctx.
func ClientIdentityFromContext(ctx context.Context) (ClientIdentity, bool) {
	if ctx == nil {
		return ClientIdentity{}, false
	}
	id, ok := ctx.Value(clientIdentityCtxKey).(ClientIdentity)
	return id, ok
}

// TrustedProxyConfig controls when and how X-Forwarded-For, X-Forwarded-Proto,
// X-Forwarded-Host, and RFC 7239 Forwarded headers are trusted.
// By default (zero value), NO proxy headers are trusted.
type TrustedProxyConfig struct {
	TrustedCIDRs  []netip.Prefix
	TrustLoopback bool
	AllowedHosts  []string
}

// ParseTrustedCIDRs parses CIDR or single-IP strings into a TrustedProxyConfig.
func ParseTrustedCIDRs(cidrs ...string) (TrustedProxyConfig, error) {
	var prefixes []netip.Prefix
	for _, raw := range cidrs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return TrustedProxyConfig{}, fmt.Errorf("%w: invalid trusted CIDR %q: %v", ErrInvalidConfig, s, err)
			}
			prefixes = append(prefixes, p)
		} else {
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return TrustedProxyConfig{}, fmt.Errorf("%w: invalid trusted IP %q: %v", ErrInvalidConfig, s, err)
			}
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return TrustedProxyConfig{TrustedCIDRs: prefixes}, nil
}

// IsTrustedPeer reports whether ipStr belongs to the configured trusted proxy CIDRs.
func (tp TrustedProxyConfig) IsTrustedPeer(ipStr string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if tp.TrustLoopback && addr.IsLoopback() {
		return true
	}
	for _, p := range tp.TrustedCIDRs {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ResolveClientIdentity resolves the client IP, scheme ("http" or "https"), and host
// for r. Forwarded headers are ignored unless the immediate socket peer (r.RemoteAddr)
// is explicitly trusted by tp.
func ResolveClientIdentity(r *http.Request, tp TrustedProxyConfig) ClientIdentity {
	if r == nil {
		return ClientIdentity{Scheme: "http"}
	}
	peerIP := extractHostIP(r.RemoteAddr)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := sanitizeHostHeader(r.Host)

	id := ClientIdentity{
		ClientIP:     peerIP,
		PeerIP:       peerIP,
		Scheme:       scheme,
		Host:         host,
		ProxyTrusted: false,
	}

	if !tp.IsTrustedPeer(peerIP) {
		return id
	}
	id.ProxyTrusted = true

	// Walk X-Forwarded-For right-to-left, stopping at the first non-trusted valid IP.
	if xff := strings.Join(r.Header.Values("X-Forwarded-For"), ","); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			cand := strings.TrimSpace(parts[i])
			if addr, err := netip.ParseAddr(cand); err == nil {
				id.ClientIP = addr.Unmap().String()
				if !tp.IsTrustedPeer(id.ClientIP) {
					break
				}
			}
		}
	}

	if xfp := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); xfp == "https" || xfp == "http" {
		id.Scheme = xfp
	}

	if xfh := sanitizeHostHeader(r.Header.Get("X-Forwarded-Host")); xfh != "" {
		if len(tp.AllowedHosts) == 0 || isHostAllowed(xfh, tp.AllowedHosts) {
			id.Host = xfh
		}
	}

	return id
}

// TrustedProxyMiddleware resolves ClientIdentity using tp and attaches it to r.Context().
func TrustedProxyMiddleware(tp TrustedProxyConfig) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := ResolveClientIdentity(r, tp)
			next.ServeHTTP(w, r.WithContext(WithClientIdentity(r.Context(), id)))
		})
	}
}

func extractHostIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return h
	}
	return remoteAddr
}

func sanitizeHostHeader(h string) string {
	h = strings.TrimSpace(h)
	if idx := strings.IndexByte(h, ','); idx >= 0 {
		h = strings.TrimSpace(h[:idx])
	}
	if h == "" || strings.ContainsAny(h, "/\\\r\n\x00 @") {
		return ""
	}
	return strings.ToLower(h)
}

func isHostAllowed(host string, allowed []string) bool {
	bare := stripHostPort(host)
	for _, a := range allowed {
		if strings.EqualFold(stripHostPort(strings.TrimSpace(a)), bare) {
			return true
		}
	}
	return false
}

// BodyLimitMiddleware wraps r.Body with http.MaxBytesReader to enforce maxBytes before reading.
func BodyLimitMiddleware(maxBytes int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if maxBytes > 0 && r.Body != nil && r.Body != http.NoBody {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// TimeoutMiddleware attaches a cooperative context deadline d to incoming requests.
func TimeoutMiddleware(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if d <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ConcurrencyLimitMiddleware enforces a bounded number of concurrent in-flight requests
// and an optional bounded waiting queue, returning 503 Service Unavailable on overload.
func ConcurrencyLimitMiddleware(maxInFlight, maxQueue int, queueTimeout time.Duration) Middleware {
	if maxInFlight <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	active := make(chan struct{}, maxInFlight)
	var queue chan struct{}
	if maxQueue > 0 {
		queue = make(chan struct{}, maxQueue)
	}
	if queueTimeout <= 0 {
		queueTimeout = 2 * time.Second
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case active <- struct{}{}:
				defer func() { <-active }()
				next.ServeHTTP(w, r)
				return
			default:
			}

			if queue == nil {
				w.Header().Set("Retry-After", "1")
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusServiceUnavailable,
					Title:  "Service Unavailable",
					Code:   "server_overloaded",
					Detail: "Concurrency limit reached; please retry shortly.",
				})
				return
			}

			select {
			case queue <- struct{}{}:
				defer func() { <-queue }()
			default:
				w.Header().Set("Retry-After", "1")
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusServiceUnavailable,
					Title:  "Service Unavailable",
					Code:   "queue_full",
					Detail: "Request queue is full; please retry shortly.",
				})
				return
			}

			timer := time.NewTimer(queueTimeout)
			defer timer.Stop()
			select {
			case active <- struct{}{}:
				defer func() { <-active }()
				next.ServeHTTP(w, r)
			case <-r.Context().Done():
				return
			case <-timer.C:
				w.Header().Set("Retry-After", "1")
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusServiceUnavailable,
					Title:  "Service Unavailable",
					Code:   "queue_timeout",
					Detail: "Timed out waiting for an available worker slot.",
				})
			}
		})
	}
}

// RateLimitConfig configures a bounded-memory per-key rate limiter.
type RateLimitConfig struct {
	RequestsPerWindow int
	Window            time.Duration
	MaxTrackedKeys    int
	TrustedProxies    TrustedProxyConfig
	KeyFunc           func(r *http.Request) string
}

type rateBucket struct {
	count    int
	resetAt  time.Time
	lastSeen time.Time
}

// RateLimiter enforces per-key rate limits with a strict upper bound on tracked keys.
type RateLimiter struct {
	mu      sync.Mutex
	cfg     RateLimitConfig
	buckets map[string]*rateBucket
}

// NewRateLimiter constructs a bounded-memory RateLimiter.
func NewRateLimiter(cfg RateLimitConfig) *RateLimiter {
	if cfg.RequestsPerWindow <= 0 {
		cfg.RequestsPerWindow = 60
	}
	if cfg.Window <= 0 {
		cfg.Window = time.Minute
	}
	if cfg.MaxTrackedKeys <= 0 {
		cfg.MaxTrackedKeys = 10000
	}
	if cfg.KeyFunc == nil {
		tp := cfg.TrustedProxies
		cfg.KeyFunc = func(r *http.Request) string {
			if id, ok := ClientIdentityFromContext(r.Context()); ok && id.ClientIP != "" {
				return id.ClientIP
			}
			return ResolveClientIdentity(r, tp).ClientIP
		}
	}
	return &RateLimiter{
		cfg:     cfg,
		buckets: make(map[string]*rateBucket),
	}
}

// Allow checks whether key is within its rate limit and returns (allowed, remaining, resetAfter).
func (rl *RateLimiter) Allow(key string) (bool, int, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	b, ok := rl.buckets[key]
	if !ok || !now.Before(b.resetAt) {
		if !ok && len(rl.buckets) >= rl.cfg.MaxTrackedKeys {
			rl.evictLocked(now)
		}
		b = &rateBucket{
			count:    1,
			resetAt:  now.Add(rl.cfg.Window),
			lastSeen: now,
		}
		rl.buckets[key] = b
		return true, rl.cfg.RequestsPerWindow - 1, rl.cfg.Window
	}
	b.lastSeen = now
	if b.count >= rl.cfg.RequestsPerWindow {
		return false, 0, b.resetAt.Sub(now)
	}
	b.count++
	return true, rl.cfg.RequestsPerWindow - b.count, b.resetAt.Sub(now)
}

// TrackedKeys returns the current number of keys stored in the rate limiter table.
func (rl *RateLimiter) TrackedKeys() int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return len(rl.buckets)
}

func (rl *RateLimiter) evictLocked(now time.Time) {
	var oldestKey string
	var oldestSeen time.Time
	for k, b := range rl.buckets {
		if !now.Before(b.resetAt) {
			delete(rl.buckets, k)
			return
		}
		if oldestKey == "" || b.lastSeen.Before(oldestSeen) {
			oldestKey = k
			oldestSeen = b.lastSeen
		}
	}
	if oldestKey != "" {
		delete(rl.buckets, oldestKey)
	}
}

// Middleware returns an http.Handler middleware that enforces the RateLimiter.
func (rl *RateLimiter) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := rl.cfg.KeyFunc(r)
			allowed, remaining, resetAfter := rl.Allow(key)
			resetSecs := int(resetAfter.Seconds())
			if resetSecs < 1 {
				resetSecs = 1
			}
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(rl.cfg.RequestsPerWindow))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			w.Header().Set("X-RateLimit-Reset", strconv.Itoa(resetSecs))

			if !allowed {
				if srv, ok := ServerFromContext(r.Context()); ok {
					srv.metrics.rateLimitRejections.Add(1)
				}
				w.Header().Set("Retry-After", strconv.Itoa(resetSecs))
				_ = WriteProblem(w, r, ProblemDetails{
					Status: http.StatusTooManyRequests,
					Title:  "Too Many Requests",
					Code:   "rate_limit_exceeded",
					Detail: "Rate limit exceeded; please retry after the indicated interval.",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SecurityHeadersConfig configures defensive HTTP response headers.
type SecurityHeadersConfig struct {
	ContentSecurityPolicy   string
	FrameOptions            string
	ReferrerPolicy          string
	PermissionsPolicy       string
	CrossOriginOpenerPolicy string
	HSTSMaxAge              time.Duration
	HSTSIncludeSubDomains   bool
}

// SecurityHeadersMiddleware sets defensive security headers on responses.
func SecurityHeadersMiddleware(cfg ...SecurityHeadersConfig) Middleware {
	var c SecurityHeadersConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.ContentSecurityPolicy == "" {
		c.ContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	}
	if c.FrameOptions == "" {
		c.FrameOptions = "DENY"
	}
	if c.ReferrerPolicy == "" {
		c.ReferrerPolicy = "strict-origin-when-cross-origin"
	}
	if c.PermissionsPolicy == "" {
		c.PermissionsPolicy = "camera=(), microphone=(), geolocation=()"
	}
	if c.CrossOriginOpenerPolicy == "" {
		c.CrossOriginOpenerPolicy = "same-origin"
	}
	if c.HSTSMaxAge == 0 {
		c.HSTSMaxAge = 365 * 24 * time.Hour
	}

	hstsVal := fmt.Sprintf("max-age=%d", int(c.HSTSMaxAge.Seconds()))
	if c.HSTSIncludeSubDomains {
		hstsVal += "; includeSubDomains"
	}

	cspVal := SanitizeHeaderValue(c.ContentSecurityPolicy)
	frameVal := SanitizeHeaderValue(c.FrameOptions)
	refVal := SanitizeHeaderValue(c.ReferrerPolicy)
	permVal := SanitizeHeaderValue(c.PermissionsPolicy)
	coopVal := SanitizeHeaderValue(c.CrossOriginOpenerPolicy)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var slots [7]string
			slots[0] = cspVal
			slots[1] = "nosniff"
			slots[2] = frameVal
			slots[3] = refVal
			slots[4] = permVal
			slots[5] = coopVal

			h := w.Header()
			h["Content-Security-Policy"] = slots[0:1:1]
			h["X-Content-Type-Options"] = slots[1:2:2]
			h["X-Frame-Options"] = slots[2:3:3]
			h["Referrer-Policy"] = slots[3:4:4]
			h["Permissions-Policy"] = slots[4:5:5]
			h["Cross-Origin-Opener-Policy"] = slots[5:6:6]
			if c.HSTSMaxAge > 0 && isRequestSecure(r) {
				slots[6] = hstsVal
				h["Strict-Transport-Security"] = slots[6:7:7]
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CSRFConfig configures HMAC-signed double-submit cookie and Fetch-Metadata CSRF protection.
type CSRFConfig struct {
	Secret         []byte
	CookieName     string
	HeaderName     string
	FormField      string
	SecureCookie   bool
	TrustedOrigins []string
	ExemptFunc     func(r *http.Request) bool
	ErrorHandler   func(w http.ResponseWriter, r *http.Request, err error)
}

// CSRFProtector generates and verifies HMAC-SHA256 signed CSRF tokens and enforces
// Sec-Fetch-Site and Origin verification on state-changing HTTP methods.
type CSRFProtector struct {
	key            []byte
	cookieName     string
	headerName     string
	formField      string
	secureCookie   bool
	trustedOrigins map[string]bool
	exemptFunc     func(r *http.Request) bool
	errorHandler   func(w http.ResponseWriter, r *http.Request, err error)
}

// NewCSRFProtector validates CSRFConfig and creates a CSRFProtector.
func NewCSRFProtector(cfg CSRFConfig) (*CSRFProtector, error) {
	if len(cfg.Secret) < 16 {
		return nil, fmt.Errorf("%w: CSRF secret must be at least 16 bytes", ErrInvalidConfig)
	}
	mac := hmac.New(sha256.New, cfg.Secret)
	mac.Write([]byte("rawhttp-csrf-key-v1"))
	derivedKey := mac.Sum(nil)

	cookieName := strings.TrimSpace(cfg.CookieName)
	if cookieName == "" {
		cookieName = "rawgo_csrf"
	}
	headerName := strings.TrimSpace(cfg.HeaderName)
	if headerName == "" {
		headerName = "X-CSRF-Token"
	}
	formField := strings.TrimSpace(cfg.FormField)
	if formField == "" {
		formField = "_csrf"
	}
	trusted := make(map[string]bool, len(cfg.TrustedOrigins))
	for _, o := range cfg.TrustedOrigins {
		if norm := strings.ToLower(strings.TrimSpace(o)); norm != "" {
			trusted[norm] = true
		}
	}
	errH := cfg.ErrorHandler
	if errH == nil {
		errH = func(w http.ResponseWriter, r *http.Request, err error) {
			_ = WriteError(w, r, err)
		}
	}
	return &CSRFProtector{
		key:            derivedKey,
		cookieName:     cookieName,
		headerName:     headerName,
		formField:      formField,
		secureCookie:   cfg.SecureCookie,
		trustedOrigins: trusted,
		exemptFunc:     cfg.ExemptFunc,
		errorHandler:   errH,
	}, nil
}

// CSRFToken retrieves the active CSRF token from r.Context(), or "".
func CSRFToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	if tok, ok := r.Context().Value(csrfTokenCtxKey).(string); ok {
		return tok
	}
	return ""
}

func (c *CSRFProtector) issueToken() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	nonceB64 := base64.RawURLEncoding.EncodeToString(nonce[:])
	sig := c.signNonce(nonceB64)
	return nonceB64 + "." + sig, nil
}

func (c *CSRFProtector) signNonce(nonceB64 string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(nonceB64))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (c *CSRFProtector) validSignedToken(token string) bool {
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 {
		return false
	}
	nonceB64 := token[:dot]
	sigB64 := token[dot+1:]
	expected := c.signNonce(nonceB64)
	return subtle.ConstantTimeCompare([]byte(sigB64), []byte(expected)) == 1
}

// Middleware returns an http.Handler middleware enforcing CSRF protection on unsafe methods.
func (c *CSRFProtector) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var cookieToken string
			if ck, err := r.Cookie(c.cookieName); err == nil && c.validSignedToken(ck.Value) {
				cookieToken = ck.Value
			}
			if cookieToken == "" {
				var err error
				cookieToken, err = c.issueToken()
				if err != nil {
					_ = WriteError(w, r, err)
					return
				}
				_ = SetCookieSafe(w, r, &http.Cookie{
					Name:     c.cookieName,
					Value:    cookieToken,
					Path:     "/",
					HttpOnly: true,
					Secure:   c.secureCookie || isRequestSecure(r),
					SameSite: http.SameSiteLaxMode,
				})
			}

			r = r.WithContext(context.WithValue(r.Context(), csrfTokenCtxKey, cookieToken))

			if isSafeHTTPMethod(r.Method) || (c.exemptFunc != nil && c.exemptFunc(r)) {
				next.ServeHTTP(w, r)
				return
			}

			if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
				if sfs != "same-origin" && sfs != "none" {
					c.errorHandler(w, r, ErrCSRFInvalid)
					return
				}
			}

			if origin := strings.ToLower(strings.TrimSpace(r.Header.Get("Origin"))); origin != "" && len(c.trustedOrigins) > 0 {
				if !c.trustedOrigins[origin] {
					c.errorHandler(w, r, ErrCSRFInvalid)
					return
				}
			}

			submitted := strings.TrimSpace(r.Header.Get(c.headerName))
			if submitted == "" {
				ct := strings.ToLower(r.Header.Get("Content-Type"))
				if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
					_ = r.ParseForm()
					submitted = strings.TrimSpace(r.FormValue(c.formField))
				} else if strings.HasPrefix(ct, "multipart/form-data") && r.MultipartForm != nil {
					if vals := r.MultipartForm.Value[c.formField]; len(vals) > 0 {
						submitted = strings.TrimSpace(vals[0])
					}
				}
			}

			if submitted == "" || !c.validSignedToken(submitted) || subtle.ConstantTimeCompare([]byte(submitted), []byte(cookieToken)) != 1 {
				c.errorHandler(w, r, ErrCSRFInvalid)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func isSafeHTTPMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	default:
		return false
	}
}

// Principal represents an authenticated identity attached to an HTTP request context.
type Principal struct {
	ID         string            `json:"id"`
	Roles      []string          `json:"roles,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// HasRole reports whether Principal has the given role.
func (p Principal) HasRole(role string) bool {
	for _, r := range p.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// WithPrincipal attaches Principal p to ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalCtxKey, p)
}

// PrincipalFromContext retrieves the authenticated Principal from ctx, if present.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalCtxKey).(Principal)
	return p, ok && p.ID != ""
}

// AuthenticatorFunc extracts and verifies a Principal from an HTTP request.
type AuthenticatorFunc func(r *http.Request) (Principal, error)

// AuthorizerFunc checks whether Principal p is permitted to access r.
type AuthorizerFunc func(r *http.Request, p Principal) error

// AuthMiddleware authenticates incoming requests using authFn and attaches the Principal to r.Context().
// Browser preflight OPTIONS requests pass through without requiring authentication credentials.
func AuthMiddleware(authFn AuthenticatorFunc) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isCORSPreflight(r) {
				next.ServeHTTP(w, r)
				return
			}
			p, err := authFn(r)
			if err != nil || p.ID == "" {
				_ = WriteError(w, r, ErrUnauthenticated)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// AuthorizeMiddleware verifies that the authenticated Principal in r.Context() satisfies authzFn.
func AuthorizeMiddleware(authzFn AuthorizerFunc) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isCORSPreflight(r) {
				next.ServeHTTP(w, r)
				return
			}
			p, ok := PrincipalFromContext(r.Context())
			if !ok {
				_ = WriteError(w, r, ErrUnauthenticated)
				return
			}
			if err := authzFn(r, p); err != nil {
				_ = WriteError(w, r, ErrForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
