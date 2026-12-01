package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	obspack "github.com/ericsonweah/rawgo/mvc/packs/observability"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/resilience"
)

func TestObservabilityPackLiveProfilerRedactionOpenMetricsAndResilience(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "ObsResilienceApp")
	cfg.Set("APP_SECRET", "obs-resilience-secret-0123456789")

	pack := obspack.New(obspack.Options{
		TenantRateLimit: &resilience.KeyedRateLimiterConfig{
			MaxKeys: 64,
			Template: resilience.RateLimiterConfig{
				Name:  "strict-tenant-burst",
				Rate:  1,
				Burst: 2,
			},
		},
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Live pprof-friendly goroutine profile endpoint
	profRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(profRec, httptest.NewRequest(http.MethodGet, "/_packs/observability/profile?focus=goroutine", nil))
	if profRec.Code != http.StatusOK || !strings.Contains(profRec.Body.String(), "goroutine") {
		t.Fatalf("GET /_packs/observability/profile = %d: %s", profRec.Code, profRec.Body.String())
	}

	// 2. Bounded OpenMetrics exposition
	app.Metrics.Counter("obs_custom_requests_total").Inc()
	omRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(omRec, httptest.NewRequest(http.MethodGet, "/_packs/observability/metrics/openmetrics", nil))
	if omRec.Code != http.StatusOK || !strings.Contains(omRec.Body.String(), "obs_custom_requests_total") {
		t.Fatalf("GET /_packs/observability/metrics/openmetrics = %d: %s", omRec.Code, omRec.Body.String())
	}

	// 3. Structural PII & Secret Redaction endpoint
	redPayload, _ := json.Marshal(map[string]string{
		"text": "Authorization: Bearer sk_live_998877665544332211 contact=ops@rawgo.dev",
	})
	redRec := httptest.NewRecorder()
	redReq := httptest.NewRequest(http.MethodPost, "/_packs/observability/logs/redact", bytes.NewReader(redPayload))
	redReq.Header.Set("Content-Type", "application/json")
	requesttest.AddCSRF(t, app.CSRF, redReq)
	app.Handler().ServeHTTP(redRec, redReq)
	if redRec.Code != http.StatusOK || strings.Contains(redRec.Body.String(), "sk_live_") || strings.Contains(redRec.Body.String(), "ops@") {
		t.Fatalf("expected secret & email local-part scrubbed, got code=%d body=%s", redRec.Code, redRec.Body.String())
	}

	// 4. ResilienceMiddleware per-tenant 429 burst enforcement + AdaptiveThrottle status
	protected := pack.ResilienceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := 1; i <= 3; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/work", nil)
		req.Header.Set("X-Tenant-ID", "tenant-burst")
		protected.ServeHTTP(rec, req)
		if i <= 2 && rec.Code != http.StatusOK {
			t.Fatalf("call %d expected 200 OK, got %d", i, rec.Code)
		}
		if i == 3 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("call 3 expected 429 Too Many Requests, got %d", rec.Code)
		}
	}

	resStatusRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(resStatusRec, httptest.NewRequest(http.MethodGet, "/_packs/observability/resilience/status", nil))
	if resStatusRec.Code != http.StatusOK || !strings.Contains(resStatusRec.Body.String(), "adaptive_throttle") {
		t.Fatalf("GET /_packs/observability/resilience/status = %d: %s", resStatusRec.Code, resStatusRec.Body.String())
	}
}
