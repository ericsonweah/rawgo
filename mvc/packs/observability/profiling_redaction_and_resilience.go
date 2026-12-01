package observability

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/logger"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/resilience"
)

func (p *Pack) attachProfilingRedactionAndResilience(app *core.App) error {
	p.Redactor = logger.NewStructuralPIIRedactor(logger.PIIRedactorConfig{
		PreserveEmailDomain: true,
	})

	atCfg := resilience.DefaultAdaptiveThrottleConfig(app.Config.String("APP_NAME", "rawgo-core") + "-sre-throttle")
	if p.opts.AdaptiveThrottle != nil {
		atCfg = *p.opts.AdaptiveThrottle
	}
	at, err := resilience.NewAdaptiveThrottle(atCfg)
	if err != nil {
		return err
	}
	p.Throttle = at

	klCfg := resilience.KeyedRateLimiterConfig{
		MaxKeys: 4096,
		Template: resilience.RateLimiterConfig{
			Name:  "observability-tenant-limiter",
			Rate:  100,
			Burst: 50,
		},
	}
	if p.opts.TenantRateLimit != nil {
		klCfg = *p.opts.TenantRateLimit
	}
	kl, err := resilience.NewKeyedRateLimiter(klCfg)
	if err != nil {
		return err
	}
	p.TenantLimiter = kl

	// 1. Live pprof-friendly Runtime Profile capture
	app.RegisterOperation("observability.profile.capture", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		focus, _ := input["focus"].(string)
		if strings.TrimSpace(focus) == "" {
			focus = "goroutine"
		}
		return observe.CaptureLiveRuntimeProfile(focus, 15*time.Millisecond, 8), nil
	})
	app.Router.Handle(http.MethodGet, "/_packs/observability/profile", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		focus := r.URL.Query().Get("focus")
		if strings.TrimSpace(focus) == "" {
			focus = "goroutine"
		}
		snap := observe.CaptureLiveRuntimeProfile(focus, 15*time.Millisecond, 8)
		_ = rawhttp.JSON(w, http.StatusOK, snap)
	}))

	// 2. Bounded-cardinality OpenMetrics text exposition
	app.RegisterOperation("observability.metrics.openmetrics", func(_ context.Context, a *core.App, _ map[string]any) (any, error) {
		if a == nil || a.Metrics == nil {
			return "", nil
		}
		return a.Metrics.OpenMetricsText(), nil
	})
	app.Router.Handle(http.MethodGet, "/_packs/observability/metrics/openmetrics", observe.OpenMetricsHandler(app.Metrics, nil))

	// 3. Structural PII & Secret Redaction
	app.RegisterOperation("observability.logs.redact", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		txt, _ := input["text"].(string)
		return map[string]any{"redacted": p.Redactor.RedactString(txt)}, nil
	})
	app.Router.Handle(http.MethodPost, "/_packs/observability/logs/redact", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"redacted": p.Redactor.RedactString(req.Text)})
	}))

	// 4. Adaptive Throttle & Keyed Rate-Limiter Telemetry
	app.RegisterOperation("observability.resilience.status", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return map[string]any{
			"adaptive_throttle": p.Throttle.Snapshot(),
			"tenant_limiter":    p.TenantLimiter.Snapshot(),
		}, nil
	})
	app.Router.Handle(http.MethodGet, "/_packs/observability/resilience/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"adaptive_throttle": p.Throttle.Snapshot(),
			"tenant_limiter":    p.TenantLimiter.Snapshot(),
		})
	}))

	return nil
}

// ResilienceMiddleware wraps next with bounded per-tenant/IP token-bucket rate limiting (429)
// and Google SRE Chapter 21 adaptive overload shedding (503).
func (p *Pack) ResilienceMiddleware(next http.Handler) http.Handler {
	if p == nil || next == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
		if key == "" {
			key = r.RemoteAddr
			if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
				key = host
			}
		}
		if p.TenantLimiter != nil && key != "" && !p.TenantLimiter.Allow(key) {
			w.Header().Set("Retry-After", "1")
			_ = rawhttp.JSON(w, http.StatusTooManyRequests, map[string]any{
				"error": "tenant rate limit exceeded",
			})
			return
		}
		if p.Throttle != nil && !p.Throttle.Allow() {
			w.Header().Set("Retry-After", "2")
			_ = rawhttp.JSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "adaptive overload throttle shed request",
			})
			return
		}
		rec := &statusCaptureWriter{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		if p.Throttle != nil {
			if rec.code >= http.StatusInternalServerError {
				p.Throttle.RecordReject()
			} else {
				p.Throttle.RecordAccept()
			}
		}
	})
}
