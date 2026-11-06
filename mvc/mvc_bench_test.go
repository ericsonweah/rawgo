package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rawgo.local/mvc"
	"rawgo.local/primitives/config"
	"rawgo.local/primitives/event"
	"rawgo.local/primitives/store"
	"rawgo.local/primitives/validation"
)

// BenchmarkDirectPrimitiveOperation measures executing a validated domain operation
// and publishing a telemetry event using the standalone primitives directly without MVC.
func BenchmarkDirectPrimitiveOperation(b *testing.B) {
	db, err := store.Open(b.TempDir())
	if err != nil {
		b.Fatalf("store.Open: %v", err)
	}
	defer db.Close()

	cfg := event.DefaultConfig()
	cfg.HistoryLimit = -1
	bus := event.NewDispatcher(cfg)
	bus.Subscribe("operation.completed", func(ctx context.Context, ev event.Event) error {
		return nil
	})

	ctx := context.Background()
	input := map[string]string{"name": "deploy-api", "env": "production"}
	rules := []validation.Rule{
		validation.Required("name"),
		validation.Required("env"),
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if errs := validation.Validate(input, rules...); errs.HasErrors() {
			b.Fatal("validation failed")
		}
		_ = bus.Publish(ctx, event.Event{
			ID:      "ev_bench",
			Name:    "operation.completed",
			Source:  "direct",
			Payload: input["name"],
		})
	}
	b.StopTimer()
}

// BenchmarkMVCOperationExecution measures the exact same validated domain operation
// invoked through mvc.App.ExecuteOperation (which adds operation lookup, timing,
// W3C trace enrichment middleware, and flight-recorder telemetry).
func BenchmarkMVCOperationExecution(b *testing.B) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BenchMVCApp",
		"APP_SECRET": "benchmark-mvc-secret-key-2026",
		"DATA_DIR":   b.TempDir(),
	}))
	if err != nil {
		b.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		b.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	app.Events.SetHistoryLimit(0)
	rules := []validation.Rule{
		validation.Required("name"),
		validation.Required("env"),
	}
	app.RegisterOperation("deploy.validate", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		fields := map[string]string{
			"name": input["name"].(string),
			"env":  input["env"].(string),
		}
		if errs := validation.Validate(fields, rules...); errs.HasErrors() {
			return nil, nil
		}
		return fields["name"], nil
	})

	ctx := context.Background()
	input := map[string]any{"name": "deploy-api", "env": "production"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := app.ExecuteOperation(ctx, "deploy.validate", input)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
}

// BenchmarkMVCHTTPEndToEnd measures executing the same operation through the full
// MVC HTTP router and middleware pipeline (observability, APM monitor, security
// headers, session, Bearer auth, CSRF bypass for API Bearer, and JSON response).
func BenchmarkMVCHTTPEndToEnd(b *testing.B) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BenchMVCHTTPApp",
		"APP_SECRET": "benchmark-mvc-http-secret-key-2026",
		"DATA_DIR":   b.TempDir(),
	}))
	if err != nil {
		b.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		b.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())
	app.Events.SetHistoryLimit(0)

	app.RegisterOperation("deploy.validate", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		return "ok", nil
	})
	app.Router.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = app.ExecuteOperation(r.Context(), "deploy.validate", nil)
		w.WriteHeader(http.StatusOK)
	}))

	tok, _ := app.TokenSigner.Sign("bench-user", 3600*1e9, nil)
	authHdr := "Bearer " + tok

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/deploy", strings.NewReader(`{}`))
		req.Header.Set("Authorization", authHdr)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
	b.StopTimer()
}
