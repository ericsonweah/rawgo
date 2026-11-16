package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// BalancerKind specifies the backend selection algorithm for a Pool.
type BalancerKind string

const (
	// BalancerRoundRobin distributes requests evenly across eligible backends in deterministic order.
	BalancerRoundRobin BalancerKind = "round_robin"
	// BalancerWeighted distributes requests across eligible backends using Nginx-style
	// Smooth Weighted Round-Robin (SWRR) proportional to BackendConfig.Weight.
	BalancerWeighted BalancerKind = "weighted"
	// BalancerLeastInFlight selects the eligible backend with the fewest active in-flight
	// operations (ordinary requests + active streams + upgraded connections), breaking
	// ties by higher weight and then deterministic round-robin offset.
	BalancerLeastInFlight BalancerKind = "least_in_flight"
	// BalancerConsistentHash routes requests with the same affinity key (header, cookie,
	// query parameter, or client IP) to a deterministic eligible backend using FNV-1a
	// ring hashing, falling back to the next eligible ring neighbor on unavailability.
	BalancerConsistentHash BalancerKind = "consistent_hash"
	// BalanceMaglev routes requests with the same affinity key (HashKeyHeader, HashKeyCookie,
	// or client IP fallback) using Google's Eisenbud et al. (NSDI 2016) Maglev O(1) lookup table.
	BalanceMaglev BalancerKind = "maglev"
	// BalancerMaglev is a naming alias for BalanceMaglev.
	BalancerMaglev BalancerKind = BalanceMaglev
	// BalancerCustom delegates candidate selection to PoolConfig.Selector while still
	// enforcing atomic eligibility and admission bounds on the chosen backend.
	BalancerCustom BalancerKind = "custom"
)

// BackendState represents the operational health and lifecycle status of a backend.
type BackendState string

const (
	BackendHealthy   BackendState = "healthy"
	BackendUnhealthy BackendState = "unhealthy"
	BackendDraining  BackendState = "draining"
	BackendRemoved   BackendState = "removed"
)

// ProxyState represents the lifecycle state of a Proxy instance.
type ProxyState string

const (
	StateConstructed ProxyState = "constructed"
	StateRunning     ProxyState = "running"
	StateDraining    ProxyState = "draining"
	StateStopped     ProxyState = "stopped"
)

// BackendCandidate is an immutable view of an eligible backend passed to a custom Selector.
type BackendCandidate struct {
	ID          string            `json:"id"`
	Target      string            `json:"target"`
	Weight      int               `json:"weight"`
	InFlight    int64             `json:"in_flight"`
	MaxInFlight int               `json:"max_in_flight"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// SelectionRequest provides request metadata to a custom Selector callback.
// Selector implementations must not mutate the underlying HTTP request or block indefinitely.
type SelectionRequest struct {
	RouteID  string
	PoolName string
	Method   string
	Host     string
	Path     string
	Query    string
	Header   http.Header
	ClientIP string
}

// Selector is a focused extension interface for custom backend selection policies.
// Implementations must be safe for concurrent invocation by multiple goroutines,
// should not block on network I/O, and must return the ID of one of the provided
// candidates or a non-nil error (classified as OutcomePolicyRejected).
type Selector interface {
	Select(ctx context.Context, req *SelectionRequest, candidates []BackendCandidate) (backendID string, err error)
}

// SelectorFunc adapts a function to the Selector interface.
type SelectorFunc func(ctx context.Context, req *SelectionRequest, candidates []BackendCandidate) (string, error)

// Select calls f(ctx, req, candidates).
func (f SelectorFunc) Select(ctx context.Context, req *SelectionRequest, candidates []BackendCandidate) (string, error) {
	return f(ctx, req, candidates)
}

// RequestPolicyFunc is an optional pre-forwarding policy hook. If it returns an error,
// the request is rejected before backend admission with OutcomePolicyRejected (default 403 Forbidden).
// Implementations must be safe for concurrent use.
type RequestPolicyFunc func(ctx context.Context, r *http.Request, routeID, poolName string) error

// ErrorResponderFunc customizes the HTTP response written to the downstream client when
// routing, admission, policy, or upstream forwarding fails prior to response commitment.
type ErrorResponderFunc func(w http.ResponseWriter, r *http.Request, status int, outcome Outcome, err error)

// Config defines the complete configuration of a Proxy instance.
type Config struct {
	// Pools defines the named backend pools available to routes.
	Pools []PoolConfig `json:"pools"`
	// Routes defines the routing rules matching incoming requests to pools.
	Routes []RouteConfig `json:"routes"`
	// DefaultPool is an optional fallback pool name used when no RouteConfig matches.
	// If empty and no route matches, the proxy returns 404 Not Found (OutcomeRouteNotFound).
	DefaultPool string `json:"default_pool,omitempty"`
	// Admission configures global concurrency and queue bounds across the proxy.
	Admission AdmissionConfig `json:"admission"`
	// Timeouts configures default timeout policies inherited by pools/routes that do not override them.
	Timeouts TimeoutPolicy `json:"timeouts"`
	// DestinationPolicy enforces SSRF, DNS-rebinding, host, CIDR, and port restrictions on all outbound dials and probes.
	DestinationPolicy DestinationPolicy `json:"destination_policy"`
	// TrustedProxies configures which downstream peer IPs are trusted to supply X-Forwarded-* and Forwarded headers.
	TrustedProxies TrustedProxyPolicy `json:"trusted_proxies"`
	// MaxRequestHeaderValueBytes bounds individual rewritten header values (default 8192).
	MaxRequestHeaderValueBytes int `json:"max_request_header_value_bytes,omitempty"`
	// RequestPolicy is an optional hook evaluated after route matching and before backend selection.
	RequestPolicy RequestPolicyFunc `json:"-"`
	// ErrorResponder customizes client-facing error responses when set.
	ErrorResponder ErrorResponderFunc `json:"-"`
	// Hooks registers structured operational visibility callbacks.
	Hooks Hooks `json:"-"`
	// ShadowMirror optionally mirrors a sampled fraction of matched proxy traffic asynchronously.
	ShadowMirror *ShadowMirror `json:"-"`
}

// AdmissionConfig bounds global active work and queued admissions on the Proxy.
type AdmissionConfig struct {
	// MaxActiveRequests bounds total concurrent requests/streams/upgrades across the proxy (0 = default 4096, <0 = unlimited).
	MaxActiveRequests int `json:"max_active_requests"`
	// MaxQueuedRequests bounds requests waiting for an active slot when MaxActiveRequests is full (0 = fail immediately without queuing).
	MaxQueuedRequests int `json:"max_queued_requests"`
	// QueueTimeout is the maximum time a request may wait in the admission queue (default 1s when MaxQueuedRequests > 0).
	QueueTimeout time.Duration `json:"queue_timeout"`
	// MaxRequestBodyBytes limits downstream request body size via http.MaxBytesReader (0 = unlimited streaming, >0 enforces cap).
	MaxRequestBodyBytes int64 `json:"max_request_body_bytes"`
}

// TimeoutPolicy defines granular connection, header, total request, and streaming deadlines.
type TimeoutPolicy struct {
	// DialTimeout bounds TCP connection establishment (default 3s).
	DialTimeout time.Duration `json:"dial_timeout"`
	// KeepAlive configures the TCP keep-alive probe period (default 30s).
	KeepAlive time.Duration `json:"keep_alive"`
	// TLSHandshakeTimeout bounds upstream TLS negotiation (default 5s).
	TLSHandshakeTimeout time.Duration `json:"tls_handshake_timeout"`
	// ResponseHeaderTimeout bounds waiting for upstream response headers after the request is written (default 15s).
	ResponseHeaderTimeout time.Duration `json:"response_header_timeout"`
	// ExpectContinueTimeout bounds waiting for a 100-Continue response when Expect: 100-continue is sent (default 1s).
	ExpectContinueTimeout time.Duration `json:"expect_continue_timeout"`
	// IdleConnTimeout bounds how long an idle keep-alive connection remains in the pool (default 60s).
	IdleConnTimeout time.Duration `json:"idle_conn_timeout"`
	// RequestTimeout bounds total end-to-end duration for ordinary non-streaming HTTP requests (default 30s; <0 disables).
	// When an upstream responds with 101 Switching Protocols or Content-Type: text/event-stream, RequestTimeout
	// is automatically disarmed in favor of StreamTimeout and StreamIdleTimeout.
	RequestTimeout time.Duration `json:"request_timeout"`
	// StreamTimeout is an optional maximum total lifetime for SSE streams and upgraded WebSocket connections (0 = no absolute cap).
	StreamTimeout time.Duration `json:"stream_timeout"`
	// StreamIdleTimeout bounds maximum read/write inactivity on SSE streams and upgraded WebSocket connections (default 60s; <0 disables).
	StreamIdleTimeout time.Duration `json:"stream_idle_timeout"`
	// DrainTimeout bounds how long retiring backends or Proxy.Shutdown wait for in-flight requests and upgraded streams to complete (default 10s).
	DrainTimeout time.Duration `json:"drain_timeout"`
}

// DefaultTimeoutPolicy returns production-safe timeout defaults.
func DefaultTimeoutPolicy() TimeoutPolicy {
	return TimeoutPolicy{
		DialTimeout:           3 * time.Second,
		KeepAlive:             30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		RequestTimeout:        30 * time.Second,
		StreamTimeout:         0,
		StreamIdleTimeout:     60 * time.Second,
		DrainTimeout:          10 * time.Second,
	}
}

// DefaultConfig returns a baseline Config with safe timeouts, destination protections, and admission bounds.
func DefaultConfig() Config {
	return Config{
		Admission: AdmissionConfig{
			MaxActiveRequests: 4096,
			MaxQueuedRequests: 0,
			QueueTimeout:      time.Second,
		},
		Timeouts:          DefaultTimeoutPolicy(),
		DestinationPolicy: DefaultDestinationPolicy(),
	}
}

// SingleTargetConfig constructs a minimal valid Config forwarding all traffic ("/") to targetURL.
// By default it permits loopback and private network targets if targetURL points to a loopback or private IP,
// making standalone development and testing immediate while retaining all header, framing, and TLS protections.
func SingleTargetConfig(targetURL string) (Config, error) {
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Config{}, newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid target URL %q", targetURL))
	}
	cfg := DefaultConfig()
	cfg.DestinationPolicy.AllowLoopback = true
	cfg.DestinationPolicy.AllowPrivateNetworks = true
	cfg.DestinationPolicy.AllowAnyPort = true
	cfg.Pools = []PoolConfig{
		{
			Name:     "default",
			Balancer: BalancerRoundRobin,
			Backends: []BackendConfig{
				{ID: "backend-1", URL: targetURL, Weight: 1},
			},
		},
	}
	cfg.Routes = []RouteConfig{
		{
			ID:         "default",
			PathPrefix: "/",
			Pool:       "default",
		},
	}
	return cfg, nil
}

// PoolConfig defines a named backend pool and its load-balancing, health, transport, and retry policies.
type PoolConfig struct {
	// Name is the unique identifier of the pool.
	Name string `json:"name"`
	// Balancer selects the load-balancing algorithm (default BalancerRoundRobin).
	Balancer BalancerKind `json:"balancer"`
	// Selector is required when Balancer == BalancerCustom.
	Selector Selector `json:"-"`
	// AffinityCookie is the cookie name used for BalancerConsistentHash when present.
	AffinityCookie string `json:"affinity_cookie,omitempty"`
	// AffinityHeader is the request header name used for BalancerConsistentHash when AffinityCookie is empty or absent.
	AffinityHeader string `json:"affinity_header,omitempty"`
	// AffinityQueryParam is the query parameter name used for BalancerConsistentHash when cookie/header are absent.
	AffinityQueryParam string `json:"affinity_query_param,omitempty"`
	// MaglevTableSize sets the prime lookup table size M for BalanceMaglev (default 65537).
	MaglevTableSize int `json:"maglev_table_size,omitempty"`
	// HashKeyHeader sets the request header inspected first for BalanceMaglev hash-key extraction.
	HashKeyHeader string `json:"hash_key_header,omitempty"`
	// HashKeyCookie sets the cookie name inspected for BalanceMaglev hash-key extraction when HashKeyHeader is absent.
	HashKeyCookie string `json:"hash_key_cookie,omitempty"`
	// OutlierDetection configures Envoy-style passive consecutive-5xx and statistical success-rate outlier ejection.
	OutlierDetection *OutlierDetectionConfig `json:"outlier_detection,omitempty"`
	// Backends is the list of backend servers in this pool.
	Backends []BackendConfig `json:"backends"`
	// FailOpen, when true, permits selecting an unhealthy (but non-draining, non-removed, under-limit)
	// backend ONLY when all backends in the pool are currently marked unhealthy. Default is false (fail closed with 503).
	FailOpen bool `json:"fail_open,omitempty"`
	// AllowWebSocketUpgrade permits HTTP/1.1 GET requests with "Upgrade: websocket" to switch protocols.
	AllowWebSocketUpgrade bool `json:"allow_websocket_upgrade,omitempty"`
	// FlushInterval controls periodic response body flushing (0 = default, <0 = flush immediately on every write).
	// SSE responses ("text/event-stream") and chunked responses with unknown length always flush immediately.
	FlushInterval time.Duration `json:"flush_interval,omitempty"`
	// HealthCheck configures active periodic probing for backends in this pool.
	HealthCheck *HealthCheckConfig `json:"health_check,omitempty"`
	// PassiveHealth configures passive transport failure observation for backends in this pool.
	PassiveHealth *PassiveHealthConfig `json:"passive_health,omitempty"`
	// Timeouts overrides proxy-level TimeoutPolicy fields when non-zero.
	Timeouts *TimeoutPolicy `json:"timeouts,omitempty"`
	// Retry configures proxy-level retry behavior (disabled by default: MaxAttempts <= 1).
	Retry RetryPolicy `json:"retry"`
	// TLS configures upstream TLS verification and client certificates for https:// backends in this pool.
	TLS TLSConfig `json:"tls"`
	// MaxIdleConns bounds total idle keep-alive sockets per backend transport (default 128).
	MaxIdleConns int `json:"max_idle_conns,omitempty"`
	// MaxIdleConnsPerHost bounds idle keep-alive sockets per host (default 64).
	MaxIdleConnsPerHost int `json:"max_idle_conns_per_host,omitempty"`
	// MaxConnsPerHost bounds total active+idle connections per backend host in http.Transport (0 = bounded by BackendConfig.MaxInFlight).
	MaxConnsPerHost int `json:"max_conns_per_host,omitempty"`
	// EnableHTTP2 enables outbound HTTP/2 over TLS when talking to https:// backends (default true; set DisableHTTP2 to force HTTP/1.1).
	DisableHTTP2 bool `json:"disable_http2,omitempty"`
	// HonorEnvProxy, when true, uses http.ProxyFromEnvironment on owned transports. Default is false (ignores HTTP_PROXY/HTTPS_PROXY).
	HonorEnvProxy bool `json:"honor_env_proxy,omitempty"`
}

// BackendConfig defines an individual upstream server in a PoolConfig.
type BackendConfig struct {
	// ID is the stable unique identifier for this backend within its pool.
	ID string `json:"id"`
	// URL is the upstream base URL (e.g. "http://10.0.0.12:8080" or "https://upstream.internal:8443").
	URL string `json:"url"`
	// Weight is the relative traffic weight for BalancerWeighted and tie-breaking (default 1).
	Weight int `json:"weight"`
	// MaxInFlight bounds concurrent requests, streams, and upgraded connections admitted to this backend (0 = unlimited).
	MaxInFlight int `json:"max_in_flight,omitempty"`
	// InitiallyDraining starts or transitions this backend into BackendDraining state so it receives no new traffic.
	Draining bool `json:"draining,omitempty"`
	// InitiallyUnhealthy starts this backend in BackendUnhealthy state until active health checks succeed.
	InitiallyUnhealthy bool `json:"initially_unhealthy,omitempty"`
	// HealthCheckPath overrides HealthCheckConfig.Path for this specific backend when non-empty.
	HealthCheckPath string `json:"health_check_path,omitempty"`
	// ServerName overrides TLSConfig.ServerName for this specific backend when non-empty.
	ServerName string `json:"server_name,omitempty"`
	// Metadata holds arbitrary non-sensitive key/value labels exposed in snapshots and selector candidates.
	Metadata map[string]string `json:"metadata,omitempty"`
	// Transport allows supplying a caller-owned http.RoundTripper (e.g. for custom testing or instrumentation).
	// Caller-owned transports are never closed by the proxy during backend retirement or proxy shutdown.
	Transport http.RoundTripper `json:"-"`
}

// HealthCheckConfig configures active background HTTP/HTTPS health probing for a pool.
type HealthCheckConfig struct {
	// Enabled activates background probing when Proxy.Start(ctx) is called.
	Enabled bool `json:"enabled"`
	// Interval between probe cycles (default 5s).
	Interval time.Duration `json:"interval"`
	// InitialJitter adds bounded deterministic stagger per backend so probes do not fire in lockstep.
	InitialJitter time.Duration `json:"initial_jitter,omitempty"`
	// Timeout per individual probe HTTP request (default 2s).
	Timeout time.Duration `json:"timeout"`
	// MaxConcurrency bounds concurrent in-flight probes across the pool (default 16).
	MaxConcurrency int `json:"max_concurrency"`
	// Method is the HTTP method used for probes ("GET" or "HEAD", default "GET").
	Method string `json:"method"`
	// Path is the default request path probed on each backend (default "/healthz").
	Path string `json:"path"`
	// Headers are optional static HTTP headers sent with each health probe.
	Headers map[string]string `json:"headers,omitempty"`
	// ExpectedStatuses lists accepted HTTP status codes (default 200..299 when empty).
	ExpectedStatuses []int `json:"expected_statuses,omitempty"`
	// ExpectedBodySubstring, if non-empty, requires the bounded probe response body to contain this substring.
	ExpectedBodySubstring string `json:"expected_body_substring,omitempty"`
	// MaxBodyBytes bounds how many bytes of the probe response body are read (default 4096, max 1 MiB).
	MaxBodyBytes int64 `json:"max_body_bytes,omitempty"`
	// FollowRedirects controls whether 3xx redirects are followed during probing (default false).
	FollowRedirects bool `json:"follow_redirects,omitempty"`
	// FailureThreshold is the number of consecutive failed probes before a Healthy backend becomes Unhealthy (default 3).
	FailureThreshold int `json:"failure_threshold"`
	// SuccessThreshold is the number of consecutive successful probes before an Unhealthy backend becomes Healthy (default 2).
	SuccessThreshold int `json:"success_threshold"`
}

// PassiveHealthConfig configures passive transport failure observation on live proxied requests.
type PassiveHealthConfig struct {
	// Enabled activates passive failure tracking (default true unless explicitly disabled via DisablePassiveHealth).
	DisablePassiveHealth bool `json:"disable_passive_health,omitempty"`
	// FailureThreshold is the number of consecutive transport/gateway failures required to mark a backend Unhealthy (default 5).
	FailureThreshold int `json:"failure_threshold"`
	// Cooldown is the duration an unhealthy backend waits before allowing a half-open recovery attempt when active probing is disabled (default 10s).
	Cooldown time.Duration `json:"cooldown"`
	// TripStatusCodes lists optional upstream HTTP status codes (such as 502, 503, 504) that count as passive failures.
	// By default (empty), only transport/dial/TLS/header-timeout failures count, so ordinary application 4xx/500 responses never eject a backend.
	TripStatusCodes []int `json:"trip_status_codes,omitempty"`
}

// RetryPolicy configures bounded, opt-in proxy-level retries.
type RetryPolicy struct {
	// MaxAttempts is the maximum number of proxy attempts per request (default 1 = retries disabled).
	MaxAttempts int `json:"max_attempts"`
	// Backoff is the base delay before retrying (default 25ms).
	Backoff time.Duration `json:"backoff"`
	// MaxBackoff caps exponential retry delay (default 250ms).
	MaxBackoff time.Duration `json:"max_backoff"`
	// RetryableMethods lists HTTP methods eligible for retry (default: GET, HEAD, OPTIONS, TRACE).
	RetryableMethods []string `json:"retryable_methods,omitempty"`
	// AllowIdempotencyKeyRetries, when true, allows retrying a method in RetryableMethods (e.g. POST)
	// ONLY if the incoming request carries a non-empty Idempotency-Key or X-Idempotency-Key header.
	// Note: This does not guarantee upstream deduplication; uncertain wire outcomes are still flagged.
	AllowIdempotencyKeyRetries bool `json:"allow_idempotency_key_retries,omitempty"`
	// RetryOnStatusCodes lists upstream HTTP status codes eligible for retry before downstream commitment (e.g. 502, 503, 504).
	// Transport errors prior to writing request body bytes are always eligible when retries are enabled.
	RetryOnStatusCodes []int `json:"retry_on_status_codes,omitempty"`
	// MaxReplayBodyBytes bounds the maximum request body size that the proxy will buffer to make a streaming
	// request body replayable across retries (0 = only nil/NoBody or requests with GetBody are retried).
	MaxReplayBodyBytes int64 `json:"max_replay_body_bytes,omitempty"`
	// BudgetMaxRetriesPerSec limits the rate of retries across the pool (default 50 retries/sec when MaxAttempts > 1).
	BudgetMaxRetriesPerSec int `json:"budget_max_retries_per_sec,omitempty"`
	// BudgetBurst is the token-bucket burst capacity for retries (default 25).
	BudgetBurst int `json:"budget_burst,omitempty"`
}

// TLSConfig configures upstream TLS certificate verification, server name, and client certificates.
type TLSConfig struct {
	// ServerName overrides the TLS SNI / certificate verification hostname (defaults to backend URL hostname).
	ServerName string `json:"server_name,omitempty"`
	// RootCAs provides custom trusted root certificates. If nil and RootCAPEM is empty, the host system root store is used.
	RootCAs *x509.CertPool `json:"-"`
	// RootCAPEM is an optional PEM-encoded CA bundle appended to a new x509.CertPool.
	RootCAPEM []byte `json:"root_ca_pem,omitempty"`
	// ClientCertificates provides mTLS client certificates directly.
	ClientCertificates []tls.Certificate `json:"-"`
	// ClientCertPEM and ClientKeyPEM provide a PEM-encoded mTLS client certificate and private key.
	ClientCertPEM []byte `json:"client_cert_pem,omitempty"`
	ClientKeyPEM  []byte `json:"client_key_pem,omitempty"`
	// MinVersion sets the minimum TLS version (default tls.VersionTLS12).
	MinVersion uint16 `json:"min_version,omitempty"`
	// InsecureSkipVerify disables upstream certificate verification ONLY when explicitly set to true.
	// Doing so records a visible warning in proxy snapshots.
	InsecureSkipVerify bool `json:"insecure_skip_verify,omitempty"`
}

// RouteConfig defines a deterministic request matching and rewriting rule that forwards to a Pool.
type RouteConfig struct {
	// ID is the unique identifier for this route.
	ID string `json:"id"`
	// Priority is an optional explicit precedence override (higher integer wins).
	Priority int `json:"priority,omitempty"`
	// Hosts matches the incoming Host header (case-insensitive, port-independent unless port is specified).
	// Supports exact host ("api.example.com"), wildcard subdomain ("*.example.com"), or empty/"*" for any host.
	Hosts []string `json:"hosts,omitempty"`
	// PathExact matches the request URL path exactly (e.g. "/health" matches only "/health").
	// Mutually exclusive with PathPrefix.
	PathExact string `json:"path_exact,omitempty"`
	// PathPrefix matches the request URL path on a segment boundary (e.g. "/api" matches "/api", "/api/",
	// and "/api/v1/users", but NEVER "/apikeys"). "/" matches any path.
	PathPrefix string `json:"path_prefix,omitempty"`
	// Methods restricts matching to the specified HTTP methods (e.g. ["GET", "POST"]). Empty matches all valid methods.
	Methods []string `json:"methods,omitempty"`
	// Headers requires all specified HeaderMatch rules to match on the incoming request.
	Headers []HeaderMatch `json:"headers,omitempty"`
	// Predicate is an optional custom matching function. It must be fast, thread-safe, and non-blocking.
	Predicate func(r *http.Request) bool `json:"-"`
	// Pool is the name of the target PoolConfig.
	Pool string `json:"pool"`
	// Rewrite specifies explicit path, query, host, and header transformations applied before forwarding.
	Rewrite RewriteConfig `json:"rewrite"`
	// AllowWebSocketUpgrade overrides PoolConfig.AllowWebSocketUpgrade for this route when non-nil.
	AllowWebSocketUpgrade *bool `json:"allow_websocket_upgrade,omitempty"`
	// FlushInterval overrides PoolConfig.FlushInterval when non-zero.
	FlushInterval time.Duration `json:"flush_interval,omitempty"`
	// RequestTimeout overrides Pool/Proxy RequestTimeout for this route when non-zero (<0 disables).
	RequestTimeout time.Duration `json:"request_timeout,omitempty"`
	// MaxRequestBodyBytes overrides Proxy AdmissionConfig.MaxRequestBodyBytes for this route when non-zero.
	MaxRequestBodyBytes int64 `json:"max_request_body_bytes,omitempty"`
	// ShadowMirror attaches an optional non-blocking shadow traffic mirror specific to this route.
	ShadowMirror *ShadowMirror `json:"-"`
}

// HeaderMatch defines a header matching criterion for a RouteConfig.
type HeaderMatch struct {
	// Name is the HTTP header field name (canonicalized via http.CanonicalHeaderKey).
	Name string `json:"name"`
	// Exact requires the header value to equal Exact.
	Exact string `json:"exact,omitempty"`
	// Prefix requires the header value to start with Prefix.
	Prefix string `json:"prefix,omitempty"`
	// Present requires the header key to exist with a non-empty value when Exact and Prefix are empty.
	Present bool `json:"present,omitempty"`
}

// RewriteConfig defines explicit URL path, query, Host header, and HTTP header rewrites.
type RewriteConfig struct {
	// StripPrefix removes the specified segment prefix from the incoming path (e.g. "/api/v1" -> "/users" or "/").
	StripPrefix string `json:"strip_prefix,omitempty"`
	// AddPathPrefix prepends a path prefix after any StripPrefix operation (e.g. "/internal").
	AddPathPrefix string `json:"add_path_prefix,omitempty"`
	// ReplacePath replaces the entire request path with a fixed path (e.g. "/v2/endpoint").
	ReplacePath string `json:"replace_path,omitempty"`
	// PreserveHost keeps the validated inbound Host header as the outbound Host header instead of rewriting to the backend's host.
	PreserveHost bool `json:"preserve_host,omitempty"`
	// HostOverride sets an explicit outbound Host header value (takes precedence over PreserveHost).
	HostOverride string `json:"host_override,omitempty"`
	// SetQueryParams overwrites or sets specific query parameters while preserving other existing parameters and duplicate values.
	SetQueryParams map[string]string `json:"set_query_params,omitempty"`
	// AddQueryParams appends values to the specified query parameter keys.
	AddQueryParams map[string][]string `json:"add_query_params,omitempty"`
	// DropQueryKeys removes the specified query parameter keys from the outbound request.
	DropQueryKeys []string `json:"drop_query_keys,omitempty"`
	// StripAllQuery removes the entire query string when true.
	StripAllQuery bool `json:"strip_all_query,omitempty"`
	// SetRequestHeaders sets (overwrites) headers on the outbound request.
	SetRequestHeaders map[string]string `json:"set_request_headers,omitempty"`
	// AddRequestHeaders appends header values on the outbound request.
	AddRequestHeaders map[string][]string `json:"add_request_headers,omitempty"`
	// RemoveRequestHeaders deletes headers from the outbound request.
	RemoveRequestHeaders []string `json:"remove_request_headers,omitempty"`
	// SetResponseHeaders sets (overwrites) headers on the downstream response before writing headers.
	SetResponseHeaders map[string]string `json:"set_response_headers,omitempty"`
	// AddResponseHeaders appends header values on the downstream response.
	AddResponseHeaders map[string][]string `json:"add_response_headers,omitempty"`
	// RemoveResponseHeaders deletes headers from the downstream response.
	RemoveResponseHeaders []string `json:"remove_response_headers,omitempty"`
}

// Validate checks the entire Config for structural, routing, security, and TLS validity before activation.
func (c Config) Validate() error {
	return ValidateConfig(c)
}

// ValidateConfig validates cfg before activation or atomic hot-reload.
func ValidateConfig(cfg Config) error {
	if len(cfg.Pools) == 0 {
		return newError(CodeInvalidConfig, ErrInvalidConfig, "at least one backend pool is required")
	}

	destChecker, err := compileDestinationPolicy(cfg.DestinationPolicy)
	if err != nil {
		return err
	}
	if _, err := compileTrustedProxyPolicy(cfg.TrustedProxies); err != nil {
		return err
	}

	poolSet := make(map[string]struct{}, len(cfg.Pools))
	for i, pool := range cfg.Pools {
		pName := strings.TrimSpace(pool.Name)
		if pName == "" {
			return newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("pools[%d]: pool name must not be empty", i))
		}
		if _, exists := poolSet[pName]; exists {
			return newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("duplicate pool name %q", pName))
		}
		poolSet[pName] = struct{}{}

		if err := validatePoolConfig(pool, destChecker); err != nil {
			return err
		}
	}

	if cfg.DefaultPool != "" {
		if _, ok := poolSet[strings.TrimSpace(cfg.DefaultPool)]; !ok {
			return newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("default_pool %q does not exist in pools", cfg.DefaultPool))
		}
	}

	if len(cfg.Routes) == 0 && strings.TrimSpace(cfg.DefaultPool) == "" {
		return newError(CodeInvalidConfig, ErrInvalidConfig, "at least one route or default_pool is required")
	}

	routeIDs := make(map[string]struct{}, len(cfg.Routes))
	signatures := make(map[string]string, len(cfg.Routes))

	for i, rt := range cfg.Routes {
		rID := strings.TrimSpace(rt.ID)
		if rID == "" {
			return newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("routes[%d]: route ID must not be empty", i))
		}
		if _, exists := routeIDs[rID]; exists {
			return newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("duplicate route ID %q", rID))
		}
		routeIDs[rID] = struct{}{}

		if _, ok := poolSet[strings.TrimSpace(rt.Pool)]; !ok {
			return &Error{
				Code:    CodePoolNotFound,
				RouteID: rID,
				Pool:    rt.Pool,
				Message: fmt.Sprintf("route %q references unknown pool %q", rID, rt.Pool),
				Cause:   ErrPoolNotFound,
			}
		}

		sigs, err := validateRouteConfig(rt)
		if err != nil {
			return err
		}
		if rt.Predicate == nil {
			for _, sig := range sigs {
				if prevID, conflict := signatures[sig]; conflict {
					return &Error{
						Code:    CodeRouteConflict,
						RouteID: rID,
						Message: fmt.Sprintf("route %q conflicts with route %q on match signature %s", rID, prevID, sig),
						Cause:   ErrRouteConflict,
					}
				}
				signatures[sig] = rID
			}
		}
	}

	return nil
}

func validatePoolConfig(pool PoolConfig, dest *compiledDestinationPolicy) error {
	pName := strings.TrimSpace(pool.Name)
	switch pool.Balancer {
	case "", BalancerRoundRobin, BalancerWeighted, BalancerLeastInFlight, BalancerConsistentHash, BalanceMaglev:
	case BalancerCustom:
		if pool.Selector == nil {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Message: "balancer 'custom' requires a non-nil Selector",
				Cause:   ErrInvalidConfig,
			}
		}
	default:
		return &Error{
			Code:    CodeInvalidConfig,
			Pool:    pName,
			Message: fmt.Sprintf("unsupported balancer kind %q", pool.Balancer),
			Cause:   ErrInvalidConfig,
		}
	}

	if len(pool.Backends) == 0 {
		return &Error{
			Code:    CodeInvalidConfig,
			Pool:    pName,
			Message: "pool must contain at least one backend",
			Cause:   ErrInvalidConfig,
		}
	}

	if pool.Balancer == BalanceMaglev || pool.MaglevTableSize != 0 {
		mSize := pool.MaglevTableSize
		if mSize == 0 {
			mSize = DefaultMaglevTableSize
		}
		if mSize < 3 || !isMaglevPrime(mSize) {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Message: fmt.Sprintf("maglev_table_size %d must be a prime integer >= 3", pool.MaglevTableSize),
				Cause:   ErrInvalidConfig,
			}
		}
		if len(pool.Backends) > mSize || len(pool.Backends) > 65535 {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Message: fmt.Sprintf("pool backend count %d exceeds maglev table bounds (%d)", len(pool.Backends), mSize),
				Cause:   ErrInvalidConfig,
			}
		}
	}

	if pool.OutlierDetection != nil {
		if pool.OutlierDetection.MaxEjectionPercent < 0 || pool.OutlierDetection.MaxEjectionPercent > 100 {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Message: fmt.Sprintf("outlier_detection.max_ejection_percent %d must be in 0..100", pool.OutlierDetection.MaxEjectionPercent),
				Cause:   ErrInvalidConfig,
			}
		}
	}

	if _, err := buildTLSConfig(pool.TLS, ""); err != nil {
		return &Error{
			Code:    CodeInvalidConfig,
			Pool:    pName,
			Message: fmt.Sprintf("invalid TLS configuration: %v", err),
			Cause:   ErrInvalidConfig,
		}
	}

	if pool.HealthCheck != nil {
		hc := pool.HealthCheck
		if hc.Method != "" {
			m := strings.ToUpper(strings.TrimSpace(hc.Method))
			if m != http.MethodGet && m != http.MethodHead {
				return &Error{
					Code:    CodeInvalidConfig,
					Pool:    pName,
					Message: fmt.Sprintf("unsupported health check method %q (must be GET or HEAD)", hc.Method),
					Cause:   ErrInvalidConfig,
				}
			}
		}
		if hc.Path != "" && (!strings.HasPrefix(hc.Path, "/") || containsControlOrNull(hc.Path)) {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Message: fmt.Sprintf("invalid health check path %q", hc.Path),
				Cause:   ErrInvalidConfig,
			}
		}
		for k, v := range hc.Headers {
			if !isValidHeaderName(k) || !isValidHeaderValue(v) {
				return &Error{
					Code:    CodeInvalidConfig,
					Pool:    pName,
					Message: fmt.Sprintf("invalid health check header %q", k),
					Cause:   ErrInvalidConfig,
				}
			}
		}
	}

	if pool.Retry.MaxAttempts > 1 {
		for _, m := range pool.Retry.RetryableMethods {
			if !isValidHTTPMethod(strings.ToUpper(strings.TrimSpace(m))) {
				return &Error{
					Code:    CodeInvalidConfig,
					Pool:    pName,
					Message: fmt.Sprintf("invalid retryable HTTP method %q", m),
					Cause:   ErrInvalidConfig,
				}
			}
		}
	}

	backendIDs := make(map[string]struct{}, len(pool.Backends))
	for j, b := range pool.Backends {
		bID := strings.TrimSpace(b.ID)
		if bID == "" {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Message: fmt.Sprintf("backends[%d]: backend ID must not be empty", j),
				Cause:   ErrInvalidConfig,
			}
		}
		if _, exists := backendIDs[bID]; exists {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Backend: bID,
				Message: fmt.Sprintf("duplicate backend ID %q in pool %q", bID, pName),
				Cause:   ErrInvalidConfig,
			}
		}
		backendIDs[bID] = struct{}{}

		if b.Weight < 0 {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Backend: bID,
				Message: "backend weight must not be negative",
				Cause:   ErrInvalidConfig,
			}
		}
		if b.MaxInFlight < 0 {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Backend: bID,
				Message: "backend max_in_flight must not be negative",
				Cause:   ErrInvalidConfig,
			}
		}

		parsedURL, err := parseAndValidateBackendURL(b.URL, dest)
		if err != nil {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Backend: bID,
				Message: err.Error(),
				Cause:   err,
			}
		}
		_ = parsedURL

		if b.HealthCheckPath != "" && (!strings.HasPrefix(b.HealthCheckPath, "/") || containsControlOrNull(b.HealthCheckPath)) {
			return &Error{
				Code:    CodeInvalidConfig,
				Pool:    pName,
				Backend: bID,
				Message: fmt.Sprintf("invalid backend health_check_path %q", b.HealthCheckPath),
				Cause:   ErrInvalidConfig,
			}
		}
	}

	return nil
}

func parseAndValidateBackendURL(raw string, dest *compiledDestinationPolicy) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || containsControlOrNull(trimmed) {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, "backend URL must not be empty or contain control characters", nil)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("malformed backend URL %q", raw), err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("backend URL %q must use http or https scheme", raw), nil)
	}
	if u.User != nil {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, "backend URL must not embed userinfo credentials", nil)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, "backend URL must not contain query parameters or fragments", nil)
	}
	if u.Host == "" {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("backend URL %q must specify a host", raw), nil)
	}

	host, portStr, splitErr := net.SplitHostPort(u.Host)
	var port int
	if splitErr != nil {
		host = u.Hostname()
		if u.Port() != "" {
			return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid host:port in backend URL %q", raw), splitErr)
		}
		if scheme == "https" {
			port = 443
		} else {
			port = 80
		}
	} else {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 || p > 65535 {
			return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid port %q in backend URL %q", portStr, raw), nil)
		}
		port = p
	}
	if host == "" || strings.ContainsAny(host, " \t/\\@") {
		return nil, wrapError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("invalid host %q in backend URL %q", host, raw), nil)
	}

	if dest != nil {
		if err := dest.validateConfiguredTarget(scheme, host, port); err != nil {
			return nil, err
		}
	}

	// Normalize scheme and clean trailing slash on root path
	u.Scheme = scheme
	if u.Path == "/" {
		u.Path = ""
		u.RawPath = ""
	}
	return u, nil
}

func validateRouteConfig(rt RouteConfig) ([]string, error) {
	rID := strings.TrimSpace(rt.ID)
	if rt.PathExact != "" && rt.PathPrefix != "" {
		return nil, &Error{
			Code:    CodeInvalidConfig,
			RouteID: rID,
			Message: "route cannot set both path_exact and path_prefix",
			Cause:   ErrInvalidConfig,
		}
	}
	if rt.PathExact == "" && rt.PathPrefix == "" {
		return nil, &Error{
			Code:    CodeInvalidConfig,
			RouteID: rID,
			Message: "route must specify either path_exact or path_prefix",
			Cause:   ErrInvalidConfig,
		}
	}

	var matchKind, matchPath string
	if rt.PathExact != "" {
		if !strings.HasPrefix(rt.PathExact, "/") || containsControlOrNull(rt.PathExact) || hasDotSegments(rt.PathExact) {
			return nil, &Error{
				Code:    CodeInvalidConfig,
				RouteID: rID,
				Message: fmt.Sprintf("invalid path_exact %q", rt.PathExact),
				Cause:   ErrInvalidConfig,
			}
		}
		matchKind = "exact"
		matchPath = rt.PathExact
	} else {
		if !strings.HasPrefix(rt.PathPrefix, "/") || containsControlOrNull(rt.PathPrefix) || hasDotSegments(rt.PathPrefix) {
			return nil, &Error{
				Code:    CodeInvalidConfig,
				RouteID: rID,
				Message: fmt.Sprintf("invalid path_prefix %q", rt.PathPrefix),
				Cause:   ErrInvalidConfig,
			}
		}
		matchKind = "prefix"
		matchPath = normalizeRoutePrefix(rt.PathPrefix)
	}

	hosts := rt.Hosts
	if len(hosts) == 0 {
		hosts = []string{"*"}
	}
	normHosts := make([]string, 0, len(hosts))
	for _, h := range hosts {
		nh, err := normalizeHostPattern(h)
		if err != nil {
			return nil, &Error{
				Code:    CodeInvalidConfig,
				RouteID: rID,
				Message: err.Error(),
				Cause:   ErrInvalidConfig,
			}
		}
		normHosts = append(normHosts, nh)
	}
	slices.Sort(normHosts)

	methods := rt.Methods
	normMethods := make([]string, 0, max(1, len(methods)))
	if len(methods) == 0 {
		normMethods = append(normMethods, "*")
	} else {
		for _, m := range methods {
			um := strings.ToUpper(strings.TrimSpace(m))
			if !isValidHTTPMethod(um) || um == http.MethodConnect {
				return nil, &Error{
					Code:    CodeInvalidConfig,
					RouteID: rID,
					Message: fmt.Sprintf("invalid or unsupported HTTP method %q in route", m),
					Cause:   ErrInvalidConfig,
				}
			}
			normMethods = append(normMethods, um)
		}
		slices.Sort(normMethods)
	}

	hdrSigs := make([]string, 0, len(rt.Headers))
	for _, hm := range rt.Headers {
		name := http.CanonicalHeaderKey(strings.TrimSpace(hm.Name))
		if !isValidHeaderName(name) || !isValidHeaderValue(hm.Exact) || !isValidHeaderValue(hm.Prefix) {
			return nil, &Error{
				Code:    CodeInvalidConfig,
				RouteID: rID,
				Message: fmt.Sprintf("invalid header match rule for %q", hm.Name),
				Cause:   ErrInvalidConfig,
			}
		}
		hdrSigs = append(hdrSigs, fmt.Sprintf("%s=%s/%s/%t", name, hm.Exact, hm.Prefix, hm.Present))
	}
	slices.Sort(hdrSigs)
	hdrPart := strings.Join(hdrSigs, "&")

	if err := validateRewriteConfig(rID, rt.Rewrite); err != nil {
		return nil, err
	}

	var sigs []string
	for _, h := range normHosts {
		for _, m := range normMethods {
			sigs = append(sigs, fmt.Sprintf("prio=%d|host=%s|kind=%s|path=%s|method=%s|hdrs=%s",
				rt.Priority, h, matchKind, matchPath, m, hdrPart))
		}
	}
	return sigs, nil
}

func validateRewriteConfig(routeID string, rw RewriteConfig) error {
	if rw.ReplacePath != "" && (rw.StripPrefix != "" || rw.AddPathPrefix != "") {
		return &Error{
			Code:    CodeInvalidConfig,
			RouteID: routeID,
			Message: "rewrite cannot combine replace_path with strip_prefix or add_path_prefix",
			Cause:   ErrInvalidConfig,
		}
	}
	for _, p := range []string{rw.StripPrefix, rw.AddPathPrefix, rw.ReplacePath} {
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "/") || containsControlOrNull(p) || hasDotSegments(p) || strings.HasPrefix(p, "//") {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid rewrite path %q (must start with single '/', contain no '..' segments or control chars)", p),
				Cause:   ErrInvalidConfig,
			}
		}
	}
	if rw.HostOverride != "" {
		if containsControlOrNull(rw.HostOverride) || strings.ContainsAny(rw.HostOverride, " \t/\\@?") {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid host_override %q", rw.HostOverride),
				Cause:   ErrInvalidConfig,
			}
		}
	}
	for k, v := range rw.SetRequestHeaders {
		if !isValidHeaderName(k) || !isValidHeaderValue(v) || isHopByHopHeaderName(k) {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid or forbidden request header rewrite %q", k),
				Cause:   ErrInvalidConfig,
			}
		}
	}
	for k, vv := range rw.AddRequestHeaders {
		if !isValidHeaderName(k) || isHopByHopHeaderName(k) {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid or forbidden request header rewrite %q", k),
				Cause:   ErrInvalidConfig,
			}
		}
		for _, v := range vv {
			if !isValidHeaderValue(v) {
				return &Error{
					Code:    CodeInvalidConfig,
					RouteID: routeID,
					Message: fmt.Sprintf("invalid header value for %q", k),
					Cause:   ErrInvalidConfig,
				}
			}
		}
	}
	for k, v := range rw.SetResponseHeaders {
		if !isValidHeaderName(k) || !isValidHeaderValue(v) || isHopByHopHeaderName(k) {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid or forbidden response header rewrite %q", k),
				Cause:   ErrInvalidConfig,
			}
		}
	}
	for k, vv := range rw.AddResponseHeaders {
		if !isValidHeaderName(k) || isHopByHopHeaderName(k) {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid or forbidden response header rewrite %q", k),
				Cause:   ErrInvalidConfig,
			}
		}
		for _, v := range vv {
			if !isValidHeaderValue(v) {
				return &Error{
					Code:    CodeInvalidConfig,
					RouteID: routeID,
					Message: fmt.Sprintf("invalid response header value for %q", k),
					Cause:   ErrInvalidConfig,
				}
			}
		}
	}
	for k, v := range rw.SetQueryParams {
		if containsControlOrNull(k) || containsControlOrNull(v) {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid query rewrite key/value for %q", k),
				Cause:   ErrInvalidConfig,
			}
		}
	}
	for k, vv := range rw.AddQueryParams {
		if containsControlOrNull(k) {
			return &Error{
				Code:    CodeInvalidConfig,
				RouteID: routeID,
				Message: fmt.Sprintf("invalid query rewrite key %q", k),
				Cause:   ErrInvalidConfig,
			}
		}
		for _, v := range vv {
			if containsControlOrNull(v) {
				return &Error{
					Code:    CodeInvalidConfig,
					RouteID: routeID,
					Message: fmt.Sprintf("invalid query rewrite value for %q", k),
					Cause:   ErrInvalidConfig,
				}
			}
		}
	}
	return nil
}

func normalizeHostPattern(raw string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(raw))
	if h == "" || h == "*" {
		return "*", nil
	}
	if containsControlOrNull(h) || strings.ContainsAny(h, " \t/\\@?") {
		return "", fmt.Errorf("invalid host pattern %q", raw)
	}
	if strings.HasPrefix(h, "*.") {
		rest := strings.TrimPrefix(h, "*.")
		if rest == "" || strings.Contains(rest, "*") || strings.HasPrefix(rest, ".") || strings.HasSuffix(rest, ".") {
			return "", fmt.Errorf("invalid wildcard host pattern %q", raw)
		}
		return "*." + rest, nil
	}
	if strings.Contains(h, "*") {
		return "", fmt.Errorf("wildcard '*' in host pattern %q is only supported as a leading '*.domain' prefix", raw)
	}
	if _, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return h, nil
	}
	if strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || strings.Contains(h, "..") {
		return "", fmt.Errorf("invalid host pattern %q", raw)
	}
	return h, nil
}

func normalizeRoutePrefix(p string) string {
	if p == "" || p == "/" {
		return "/"
	}
	return strings.TrimRight(p, "/")
}
