package rawhttp

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AccessLogEntry contains structured request/response telemetry for access logging.
type AccessLogEntry struct {
	Timestamp     time.Time         `json:"timestamp"`
	RequestID     string            `json:"request_id,omitempty"`
	CorrelationID string            `json:"correlation_id,omitempty"`
	Method        string            `json:"method"`
	Path          string            `json:"path"`
	RedactedQuery string            `json:"query,omitempty"`
	RoutePattern  string            `json:"route_pattern"`
	Status        int               `json:"status"`
	BytesIn       int64             `json:"bytes_in"`
	BytesOut      int64             `json:"bytes_out"`
	Duration      time.Duration     `json:"duration"`
	DurationMS    float64           `json:"duration_ms"`
	ClientIP      string            `json:"client_ip"`
	Protocol      string            `json:"protocol"`
	UserAgent     string            `json:"user_agent,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
}

// AccessLogConfig configures structured access logging and sensitive data redaction.
type AccessLogConfig struct {
	Logger             *slog.Logger
	OnLog              func(entry AccessLogEntry)
	IncludeHeaders     bool
	SensitiveHeaders   []string
	SensitiveQueryKeys []string
	SkipPaths          []string
}

// AccessLogMiddleware records structured access logs while redacting credentials,
// cookies, tokens, and sensitive query parameters.
func AccessLogMiddleware(cfg AccessLogConfig) Middleware {
	sensHeaders := map[string]bool{
		"authorization":       true,
		"proxy-authorization": true,
		"cookie":              true,
		"set-cookie":          true,
		"x-api-key":           true,
		"x-csrf-token":        true,
	}
	for _, h := range cfg.SensitiveHeaders {
		sensHeaders[strings.ToLower(strings.TrimSpace(h))] = true
	}

	sensQuery := map[string]bool{
		"token":         true,
		"access_token":  true,
		"refresh_token": true,
		"password":      true,
		"secret":        true,
		"api_key":       true,
		"apikey":        true,
		"key":           true,
	}
	for _, q := range cfg.SensitiveQueryKeys {
		sensQuery[strings.ToLower(strings.TrimSpace(q))] = true
	}

	skip := make(map[string]bool, len(cfg.SkipPaths))
	for _, p := range cfg.SkipPaths {
		skip[strings.TrimSpace(p)] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if skip[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}

			start := time.Now()
			rec, ownedRec := acquireResponseRecorder(w)
			next.ServeHTTP(rec, r)
			dur := time.Since(start)
			status := rec.Status()
			bytesOut := rec.BytesWritten()
			releaseResponseRecorder(rec, ownedRec)

			routePattern := "UNMATCHED"
			if src := serverReqCtxFrom(r.Context()); src != nil && src.matchedLabel != "" {
				routePattern = src.matchedLabel
			} else if info, ok := MatchedRouteFromContext(r.Context()); ok && info.Pattern != "" {
				routePattern = info.Method + " " + info.Pattern
			}

			clientIP := extractHostIP(r.RemoteAddr)
			if id, ok := ClientIdentityFromContext(r.Context()); ok && id.ClientIP != "" {
				clientIP = id.ClientIP
			}

			var bytesIn int64
			if r.ContentLength > 0 {
				bytesIn = r.ContentLength
			}

			var hdrMap map[string]string
			if cfg.IncludeHeaders {
				hdrMap = make(map[string]string, len(r.Header))
				for k, vals := range r.Header {
					if sensHeaders[strings.ToLower(k)] {
						hdrMap[k] = "[REDACTED]"
					} else {
						hdrMap[k] = strings.Join(vals, ", ")
					}
				}
			}

			entry := AccessLogEntry{
				Timestamp:     start.UTC(),
				RequestID:     RequestIDFromContext(r.Context()),
				CorrelationID: CorrelationIDFromContext(r.Context()),
				Method:        r.Method,
				Path:          r.URL.Path,
				RedactedQuery: redactQueryString(r.URL.RawQuery, sensQuery),
				RoutePattern:  routePattern,
				Status:        status,
				BytesIn:       bytesIn,
				BytesOut:      bytesOut,
				Duration:      dur,
				DurationMS:    float64(dur.Microseconds()) / 1000.0,
				ClientIP:      clientIP,
				Protocol:      r.Proto,
				UserAgent:     r.UserAgent(),
				Headers:       hdrMap,
			}

			if cfg.OnLog != nil {
				cfg.OnLog(entry)
			}
			if cfg.Logger != nil {
				level := slog.LevelInfo
				if entry.Status >= 500 {
					level = slog.LevelError
				} else if entry.Status >= 400 {
					level = slog.LevelWarn
				}
				cfg.Logger.Log(r.Context(), level, "http_access",
					slog.String("request_id", entry.RequestID),
					slog.String("method", entry.Method),
					slog.String("path", entry.Path),
					slog.String("route", entry.RoutePattern),
					slog.Int("status", entry.Status),
					slog.Int64("bytes_out", entry.BytesOut),
					slog.Float64("duration_ms", entry.DurationMS),
					slog.String("client_ip", entry.ClientIP),
				)
			}
		})
	}
}

func redactQueryString(rawQuery string, sensitive map[string]bool) string {
	if rawQuery == "" {
		return ""
	}
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		kv := strings.SplitN(part, "=", 2)
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		if sensitive[key] {
			parts[i] = kv[0] + "=REDACTED"
		}
	}
	return strings.Join(parts, "&")
}

// RouteMetricsSnapshot reports aggregated metrics for a single route pattern.
type RouteMetricsSnapshot struct {
	Route           string  `json:"route"`
	Requests        uint64  `json:"requests"`
	Errors          uint64  `json:"errors"`
	Status2xx       uint64  `json:"status_2xx"`
	Status3xx       uint64  `json:"status_3xx"`
	Status4xx       uint64  `json:"status_4xx"`
	Status5xx       uint64  `json:"status_5xx"`
	TotalBytesIn    int64   `json:"total_bytes_in"`
	TotalBytesOut   int64   `json:"total_bytes_out"`
	TotalDurationMS float64 `json:"total_duration_ms"`
	AvgDurationMS   float64 `json:"avg_duration_ms"`
	MaxDurationMS   float64 `json:"max_duration_ms"`
}

// MetricsSnapshot provides a point-in-time snapshot of server-wide and route-scoped metrics.
type MetricsSnapshot struct {
	TotalRequests       uint64                 `json:"total_requests"`
	ActiveRequests      int64                  `json:"active_requests"`
	TotalErrors         uint64                 `json:"total_errors"`
	TotalPanics         uint64                 `json:"total_panics"`
	TotalBytesIn        int64                  `json:"total_bytes_in"`
	TotalBytesOut       int64                  `json:"total_bytes_out"`
	ActiveConnections   int64                  `json:"active_connections"`
	TotalConnections    uint64                 `json:"total_connections"`
	RejectedConnections uint64                 `json:"rejected_connections"`
	UpgradedConnections uint64                 `json:"upgraded_connections"`
	OverloadRejections  uint64                 `json:"overload_rejections"`
	RateLimitRejections uint64                 `json:"rate_limit_rejections"`
	Routes              []RouteMetricsSnapshot `json:"routes"`
}

// MetricsHook is an optional callback invoked after each request completes.
type MetricsHook func(route string, status int, duration time.Duration, bytesIn, bytesOut int64)

type routeBucket struct {
	requests      atomic.Uint64
	errors        atomic.Uint64
	status2xx     atomic.Uint64
	status3xx     atomic.Uint64
	status4xx     atomic.Uint64
	status5xx     atomic.Uint64
	bytesIn       atomic.Int64
	bytesOut      atomic.Int64
	totalDurNanos atomic.Int64
	maxDurNanos   atomic.Int64
}

// MetricsCollector aggregates server and route-level telemetry with strict cardinality bounds.
type MetricsCollector struct {
	maxRoutes int

	totalRequests       atomic.Uint64
	activeRequests      atomic.Int64
	totalErrors         atomic.Uint64
	totalPanics         atomic.Uint64
	totalBytesIn        atomic.Int64
	totalBytesOut       atomic.Int64
	activeConns         atomic.Int64
	totalConns          atomic.Uint64
	rejectedConns       atomic.Uint64
	upgradedConns       atomic.Uint64
	overloadRejections  atomic.Uint64
	rateLimitRejections atomic.Uint64

	mu      sync.RWMutex
	routes  map[string]*routeBucket
	hook    MetricsHook
	hasHook atomic.Bool
}

// NewMetricsCollector creates a bounded-cardinality MetricsCollector tracking at most maxRoutes
// distinct route patterns (default 1024; additional distinct keys aggregate under "OVERFLOW").
func NewMetricsCollector(maxRoutes int) *MetricsCollector {
	if maxRoutes <= 0 {
		maxRoutes = 1024
	}
	return &MetricsCollector{
		maxRoutes: maxRoutes,
		routes:    make(map[string]*routeBucket),
	}
}

// SetHook registers a consumer MetricsHook callback.
func (mc *MetricsCollector) SetHook(hook MetricsHook) {
	mc.mu.Lock()
	mc.hook = hook
	mc.hasHook.Store(hook != nil)
	mc.mu.Unlock()
}

// RecordRequest updates server-wide and route-pattern counters for a completed request.
func (mc *MetricsCollector) RecordRequest(routePattern string, status int, dur time.Duration, bytesIn, bytesOut int64) {
	if routePattern == "" {
		routePattern = "UNMATCHED"
	}
	if status >= 500 {
		mc.totalErrors.Add(1)
	}
	if bytesIn > 0 {
		mc.totalBytesIn.Add(bytesIn)
	}
	if bytesOut > 0 {
		mc.totalBytesOut.Add(bytesOut)
	}

	b := mc.getOrCreateBucket(routePattern)
	b.requests.Add(1)
	switch {
	case status >= 500:
		b.status5xx.Add(1)
		b.errors.Add(1)
	case status >= 400:
		b.status4xx.Add(1)
	case status >= 300:
		b.status3xx.Add(1)
	default:
		b.status2xx.Add(1)
	}
	if bytesIn > 0 {
		b.bytesIn.Add(bytesIn)
	}
	if bytesOut > 0 {
		b.bytesOut.Add(bytesOut)
	}
	nanos := dur.Nanoseconds()
	b.totalDurNanos.Add(nanos)
	for {
		prev := b.maxDurNanos.Load()
		if nanos <= prev || b.maxDurNanos.CompareAndSwap(prev, nanos) {
			break
		}
	}

	if mc.hasHook.Load() {
		mc.mu.RLock()
		h := mc.hook
		mc.mu.RUnlock()
		if h != nil {
			h(routePattern, status, dur, bytesIn, bytesOut)
		}
	}
}

func (mc *MetricsCollector) getOrCreateBucket(key string) *routeBucket {
	mc.mu.RLock()
	b, ok := mc.routes[key]
	mc.mu.RUnlock()
	if ok {
		return b
	}

	mc.mu.Lock()
	defer mc.mu.Unlock()
	if b, ok = mc.routes[key]; ok {
		return b
	}
	if len(mc.routes) >= mc.maxRoutes {
		key = "OVERFLOW"
		if b, ok = mc.routes[key]; ok {
			return b
		}
	}
	b = &routeBucket{}
	mc.routes[key] = b
	return b
}

// Snapshot returns a point-in-time MetricsSnapshot across all tracked routes.
func (mc *MetricsCollector) Snapshot() MetricsSnapshot {
	mc.mu.RLock()
	keys := make([]string, 0, len(mc.routes))
	buckets := make(map[string]*routeBucket, len(mc.routes))
	for k, v := range mc.routes {
		keys = append(keys, k)
		buckets[k] = v
	}
	mc.mu.RUnlock()

	sort.Strings(keys)
	routeSnaps := make([]RouteMetricsSnapshot, 0, len(keys))
	for _, k := range keys {
		b := buckets[k]
		reqs := b.requests.Load()
		totalMS := float64(b.totalDurNanos.Load()) / 1e6
		var avgMS float64
		if reqs > 0 {
			avgMS = totalMS / float64(reqs)
		}
		routeSnaps = append(routeSnaps, RouteMetricsSnapshot{
			Route:           k,
			Requests:        reqs,
			Errors:          b.errors.Load(),
			Status2xx:       b.status2xx.Load(),
			Status3xx:       b.status3xx.Load(),
			Status4xx:       b.status4xx.Load(),
			Status5xx:       b.status5xx.Load(),
			TotalBytesIn:    b.bytesIn.Load(),
			TotalBytesOut:   b.bytesOut.Load(),
			TotalDurationMS: totalMS,
			AvgDurationMS:   avgMS,
			MaxDurationMS:   float64(b.maxDurNanos.Load()) / 1e6,
		})
	}

	return MetricsSnapshot{
		TotalRequests:       mc.totalRequests.Load(),
		ActiveRequests:      mc.activeRequests.Load(),
		TotalErrors:         mc.totalErrors.Load(),
		TotalPanics:         mc.totalPanics.Load(),
		TotalBytesIn:        mc.totalBytesIn.Load(),
		TotalBytesOut:       mc.totalBytesOut.Load(),
		ActiveConnections:   mc.activeConns.Load(),
		TotalConnections:    mc.totalConns.Load(),
		RejectedConnections: mc.rejectedConns.Load(),
		UpgradedConnections: mc.upgradedConns.Load(),
		OverloadRejections:  mc.overloadRejections.Load(),
		RateLimitRejections: mc.rateLimitRejections.Load(),
		Routes:              routeSnaps,
	}
}

// TraceHook starts a trace span for an incoming HTTP request and returns a child context
// and a finish callback invoked with the final HTTP status code.
type TraceHook func(ctx context.Context, r *http.Request) (context.Context, func(status int))

// TraceMiddleware instruments requests using a consumer-supplied TraceHook.
func TraceMiddleware(hook TraceHook) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hook == nil {
				next.ServeHTTP(w, r)
				return
			}
			rec := WrapResponseWriter(w)
			ctx, finish := hook(r.Context(), r)
			if finish != nil {
				defer func() { finish(rec.Status()) }()
			}
			next.ServeHTTP(rec, r.WithContext(ctx))
		})
	}
}

// HealthHandler returns a lightweight liveness endpoint handler (200 OK).
func HealthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		SetNoStore(w)
		_ = JSON(w, http.StatusOK, map[string]any{
			"status": "ok",
		})
	}
}

// ReadinessProbe is a function checked by ReadinessHandler to verify downstream dependencies.
type ReadinessProbe struct {
	Name  string
	Check func(ctx context.Context) error
}

// ReadinessHandler returns a readiness endpoint handler that verifies the Server is not
// draining and executes all registered ReadinessProbes.
func ReadinessHandler(srv *Server, probes ...ReadinessProbe) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		SetNoStore(w)
		if srv != nil && srv.IsDraining() {
			_ = JSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "draining",
				"ready":  false,
			})
			return
		}
		results := make(map[string]string, len(probes))
		allReady := true
		for _, p := range probes {
			if p.Check == nil {
				continue
			}
			if err := p.Check(r.Context()); err != nil {
				allReady = false
				results[p.Name] = "failed: " + err.Error()
			} else {
				results[p.Name] = "ok"
			}
		}
		status := http.StatusOK
		state := "ready"
		if !allReady {
			status = http.StatusServiceUnavailable
			state = "degraded"
		}
		_ = JSON(w, status, map[string]any{
			"status": state,
			"ready":  allReady,
			"checks": results,
		})
	}
}

// DiagnosticsConfig controls access to the operational diagnostics endpoint.
type DiagnosticsConfig struct {
	AuthToken         string
	AllowLoopbackOnly bool
}

// DiagnosticsHandler returns an access-controlled HTTP handler exposing server metrics,
// protocol support, and registered routes. By default, it denies access unless
// DiagnosticsConfig.AuthToken matches or AllowLoopbackOnly is satisfied.
func DiagnosticsHandler(srv *Server, cfg DiagnosticsConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		SetNoStore(w)
		authorized := false

		if cfg.AuthToken != "" {
			tok, ok := BearerToken(r)
			if !ok {
				tok = Header(r, "X-Diagnostics-Token")
			}
			if len(tok) == len(cfg.AuthToken) &&
				subtle.ConstantTimeCompare([]byte(tok), []byte(cfg.AuthToken)) == 1 {
				authorized = true
			}
		} else if cfg.AllowLoopbackOnly {
			peerIP := extractHostIP(r.RemoteAddr)
			if addr, err := netip.ParseAddr(peerIP); err == nil && addr.Unmap().IsLoopback() {
				authorized = true
			}
		}

		if !authorized {
			_ = WriteError(w, r, ErrForbidden)
			return
		}

		var snap MetricsSnapshot
		var routes []RouteInfo
		if srv != nil {
			snap = srv.Metrics().Snapshot()
			routes = srv.Router().Routes()
		}

		_ = JSON(w, http.StatusOK, map[string]any{
			"metrics":   snap,
			"protocols": ProtocolSupportMatrix(),
			"routes":    routes,
		})
	}
}
