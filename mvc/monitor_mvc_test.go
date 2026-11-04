package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rawgo.local/mvc"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/monitor"
	"rawgo.local/primitives/security"
)

func TestMVCMonitorIntegrationEndToEnd(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "MonitorMVCTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "test-secret-for-monitor-mvc-integration-12345",
		"DATA_DIR":   t.TempDir(),
	}))

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "admin-user", Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Register a parameterized MVC route and verify APM tracing + route normalization
	app.Router.Get("/api/projects/:id", func(w http.ResponseWriter, r *http.Request) {
		_ = app.TrackMonitoredOperation(r.Context(), "db", "SelectProject", func(opCtx context.Context) error {
			time.Sleep(1 * time.Millisecond)
			return nil
		})
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	req := httptest.NewRequest(http.MethodGet, "/api/projects/987654", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/projects/987654 status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") == "" || rec.Header().Get("traceparent") == "" {
		t.Fatalf("expected X-Request-ID and traceparent headers from Monitor APM middleware, got %v", rec.Header())
	}

	// 2. Verify /livez and /readyz probes
	for _, probePath := range []string{"/livez", "/readyz"} {
		pReq := httptest.NewRequest(http.MethodGet, probePath, nil)
		pRec := httptest.NewRecorder()
		app.Router.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (%s)", probePath, pRec.Code, pRec.Body.String())
		}
	}

	// 3. Verify /_monitor requires authentication, and succeeds with valid Bearer token
	unauthReq := httptest.NewRequest(http.MethodGet, "/_monitor", nil)
	unauthRec := httptest.NewRecorder()
	app.Router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusSeeOther && unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /_monitor status = %d, want redirect or 401", unauthRec.Code)
	}

	tok, err := app.TokenSigner.Sign("admin-1", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	dashReq := httptest.NewRequest(http.MethodGet, "/_monitor", nil)
	dashReq.Header.Set("Authorization", "Bearer "+tok)
	dashRec := httptest.NewRecorder()
	app.Router.ServeHTTP(dashRec, dashReq)
	if dashRec.Code != http.StatusOK || !strings.Contains(dashRec.Body.String(), "MonitorMVCTest") {
		t.Fatalf("authenticated /_monitor status = %d, body len = %d", dashRec.Code, dashRec.Body.Len())
	}

	// 4. Verify reusable operations ("monitor.snapshot", "monitor.health", "monitor.evaluate_alerts")
	snapAny, err := app.ExecuteOperation(ctx, "monitor.snapshot", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(monitor.snapshot): %v", err)
	}
	snap, ok := snapAny.(monitor.MonitorSnapshot)
	if !ok {
		t.Fatalf("expected MonitorSnapshot, got %T", snapAny)
	}
	if len(snap.RecentSpans) < 2 {
		t.Fatalf("expected at least 2 recorded spans (HTTP + db.SelectProject), got %d", len(snap.RecentSpans))
	}

	// 5. Verify Alert -> MVC Event Bus integration
	var alertEvents atomic.Int32
	app.Events.Subscribe("monitor.alert.firing", func(ctx context.Context, ev event.Event) error {
		alertEvents.Add(1)
		return nil
	})
	app.Monitor.Alerts.RegisterRule(monitor.AlertRule{
		Name:        "CustomThresholdAlert",
		Severity:    monitor.SeverityCritical,
		Description: "custom threshold breached",
		Condition: func(s monitor.MonitorSnapshot) (bool, float64, string) {
			return true, 99.9, "threshold 99.9 > 50"
		},
	})
	_, err = app.ExecuteOperation(ctx, "monitor.evaluate_alerts", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(monitor.evaluate_alerts): %v", err)
	}
	if alertEvents.Load() != 1 {
		t.Fatalf("expected 1 monitor.alert.firing event on MVC Event Bus, got %d", alertEvents.Load())
	}
}
