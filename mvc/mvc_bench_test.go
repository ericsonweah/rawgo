package mvc_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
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

// BenchmarkBaselineNetHTTPEditWorkflow measures the authenticated edit workload
// assembled directly with standalone primitives over net/http (session + CSRF + Gate +
// validation + store.DB update) as a baseline for BenchmarkMVCAuthenticatedEditWorkflow.
func BenchmarkBaselineNetHTTPEditWorkflow(b *testing.B) {
	ctx := context.Background()
	db, err := store.Open(b.TempDir())
	if err != nil {
		b.Fatalf("store.Open: %v", err)
	}
	defer db.Close()

	_ = db.WithTx(ctx, func(tx *store.Tx) error {
		_ = tx.CreateTable(store.TableSchema{
			Name: "incidents",
			Columns: []store.ColumnDef{
				{Name: "title", Required: true},
				{Name: "summary", Required: true},
				{Name: "severity", Required: true},
				{Name: "status", Required: true},
				{Name: "owner_id", Required: true},
			},
		})
		_, err := tx.Insert("incidents", store.Record{
			"id":       "inc-bench-1",
			"title":    "Initial Incident Title",
			"summary":  "Initial operational summary text",
			"severity": "medium",
			"status":   "open",
			"owner_id": "u-alice",
		})
		return err
	})

	gate := security.NewGate("admin")
	gate.DefinePolicy("incident.modify", func(_ context.Context, p *security.Principal, resource any) bool {
		rec, ok := resource.(store.Record)
		return ok && p != nil && rec.String("owner_id") == p.ID
	})
	sessMgr, _ := session.NewManager(session.Options{
		Store:      session.NewMemoryStore(),
		CookieName: "rawgo_bench_sid",
		Secret:     []byte("baseline-bench-secret-key-32byte"),
	})
	csrf, _ := security.NewCSRFProtector(security.CSRFOptions{
		Secret: []byte("baseline-bench-secret-key-32byte"),
	})
	alice := &security.Principal{ID: "u-alice", Email: "alice@ops.rawgo.local", Roles: []string{"engineer"}}

	rt := router.New(router.Options{EnableMethodSpoofing: true})
	rt.Use(sessMgr.Middleware)
	rt.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s := session.FromContext(r.Context()); s != nil && s.UserID() == "u-alice" {
				r = r.WithContext(security.WithPrincipal(r.Context(), alice))
			}
			next.ServeHTTP(w, r)
		})
	})
	rt.Use(csrf.Middleware)
	rt.Get("/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("u-alice")
		w.Header().Set("X-CSRF", security.CSRFTokenFromContext(r.Context()))
		w.WriteHeader(http.StatusOK)
	})
	rt.Put("/incidents/:id", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		incID := router.Param(r, "id")
		var existing store.Record
		_ = db.WithReadTx(r.Context(), func(tx *store.Tx) error {
			var gerr error
			existing, gerr = tx.Get("incidents", incID)
			return gerr
		})
		if err := gate.Authorize(r.Context(), p, "incident.modify", existing); err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		_ = r.ParseForm()
		title := r.FormValue("title")
		summary := r.FormValue("summary")
		severity := r.FormValue("severity")
		status := r.FormValue("status")
		v := validation.New().
			Required("title", title, "Title").MinLen("title", title, 4, "Title").MaxLen("title", title, 120, "Title").
			Required("summary", summary, "Summary").MinLen("summary", summary, 6, "Summary").
			Required("severity", severity, "Severity").In("severity", severity, []string{"low", "medium", "high", "critical"}, "Severity").
			Required("status", status, "Status").In("status", status, []string{"open", "investigating", "resolved"}, "Status")
		if !v.Valid() {
			http.Error(w, "Invalid", http.StatusUnprocessableEntity)
			return
		}
		_ = db.WithTx(r.Context(), func(tx *store.Tx) error {
			_, uerr := tx.Update("incidents", incID, map[string]any{
				"title":    title,
				"summary":  summary,
				"severity": severity,
				"status":   status,
			})
			return uerr
		})
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
	})

	bootReq := httptest.NewRequest(http.MethodGet, "/bootstrap", nil)
	bootRec := httptest.NewRecorder()
	rt.ServeHTTP(bootRec, bootReq)
	cookies := bootRec.Result().Cookies()
	csrfTok := bootRec.Header().Get("X-CSRF")

	formBody := url.Values{
		"_csrf":    {csrfTok},
		"_method":  {"PUT"},
		"title":    {"Updated Core Router Latency Spike"},
		"summary":  {"Mitigated BGP flap across edge transit links."},
		"severity": {"high"},
		"status":   {"investigating"},
	}.Encode()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/incidents/inc-bench-1", strings.NewReader(formBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			b.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	b.StopTimer()
}

// BenchmarkMVCAuthenticatedEditWorkflow measures the exact same authenticated edit
// submission workload routed through mvc.App and ExecuteOperation("incident.update").
func BenchmarkMVCAuthenticatedEditWorkflow(b *testing.B) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BenchMVCEditApp",
		"APP_SECRET": "benchmark-mvc-edit-secret-key-2026",
		"DATA_DIR":   b.TempDir(),
	}))
	if err != nil {
		b.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		b.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)
	app.Events.SetHistoryLimit(0)

	_ = app.DB.WithTx(ctx, func(tx *store.Tx) error {
		_ = tx.CreateTable(store.TableSchema{
			Name: "incidents",
			Columns: []store.ColumnDef{
				{Name: "title", Required: true},
				{Name: "summary", Required: true},
				{Name: "severity", Required: true},
				{Name: "status", Required: true},
				{Name: "owner_id", Required: true},
			},
		})
		_, err := tx.Insert("incidents", store.Record{
			"id":       "inc-bench-1",
			"title":    "Initial Incident Title",
			"summary":  "Initial operational summary text",
			"severity": "medium",
			"status":   "open",
			"owner_id": "u-alice",
		})
		return err
	})

	alice := &security.Principal{ID: "u-alice", Email: "alice@ops.rawgo.local", Roles: []string{"engineer"}}
	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		if userID == "u-alice" {
			return alice, nil
		}
		return nil, nil
	})
	app.Gate.DefinePolicy("incident.modify", func(_ context.Context, p *security.Principal, resource any) bool {
		rec, ok := resource.(store.Record)
		return ok && p != nil && rec.String("owner_id") == p.ID
	})
	app.RegisterOperation("incident.update", func(opCtx context.Context, a *mvc.App, input map[string]any) (any, error) {
		incID := input["id"].(string)
		var existing store.Record
		_ = a.DB.WithReadTx(opCtx, func(tx *store.Tx) error {
			var gerr error
			existing, gerr = tx.Get("incidents", incID)
			return gerr
		})
		p, _ := security.PrincipalFromContext(opCtx)
		if err := a.Gate.Authorize(opCtx, p, "incident.modify", existing); err != nil {
			return nil, err
		}
		title := input["title"].(string)
		summary := input["summary"].(string)
		severity := input["severity"].(string)
		status := input["status"].(string)
		v := validation.New().
			Required("title", title, "Title").MinLen("title", title, 4, "Title").MaxLen("title", title, 120, "Title").
			Required("summary", summary, "Summary").MinLen("summary", summary, 6, "Summary").
			Required("severity", severity, "Severity").In("severity", severity, []string{"low", "medium", "high", "critical"}, "Severity").
			Required("status", status, "Status").In("status", status, []string{"open", "investigating", "resolved"}, "Status")
		if !v.Valid() {
			return nil, v.Errors()
		}
		var updated store.Record
		_ = a.DB.WithTx(opCtx, func(tx *store.Tx) error {
			var uerr error
			updated, uerr = tx.Update("incidents", incID, map[string]any{
				"title":    title,
				"summary":  summary,
				"severity": severity,
				"status":   status,
			})
			return uerr
		})
		return updated, nil
	})

	app.Router.Get("/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		s := session.FromContext(r.Context())
		s.SetUserID("u-alice")
		w.Header().Set("X-CSRF", security.CSRFTokenFromContext(r.Context()))
		w.WriteHeader(http.StatusOK)
	})
	authed := app.Router.Group("", security.RequireAuthMiddleware("/login"))
	authed.Put("/incidents/:id", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_, err := app.ExecuteOperation(r.Context(), "incident.update", map[string]any{
			"id":       router.Param(r, "id"),
			"title":    r.FormValue("title"),
			"summary":  r.FormValue("summary"),
			"severity": r.FormValue("severity"),
			"status":   r.FormValue("status"),
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		app.RedirectWithFlash(w, r, "/dashboard", "success", "Incident updated.")
	}).Name("incidents.update")

	bootReq := httptest.NewRequest(http.MethodGet, "/bootstrap", nil)
	bootRec := httptest.NewRecorder()
	app.ServeHTTP(bootRec, bootReq)
	cookies := bootRec.Result().Cookies()
	csrfTok := bootRec.Header().Get("X-CSRF")

	formBody := url.Values{
		"_csrf":    {csrfTok},
		"_method":  {"PUT"},
		"title":    {"Updated Core Router Latency Spike"},
		"summary":  {"Mitigated BGP flap across edge transit links."},
		"severity": {"high"},
		"status":   {"investigating"},
	}.Encode()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/incidents/inc-bench-1", strings.NewReader(formBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			b.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	b.StopTimer()
}

type mvcBenchDeployInput struct {
	Name string
	Env  string
}

type mvcBenchDiscardWriter struct {
	hdr    http.Header
	status int
}

func (w *mvcBenchDiscardWriter) Header() http.Header  { return w.hdr }
func (w *mvcBenchDiscardWriter) WriteHeader(code int) { w.status = code }
func (w *mvcBenchDiscardWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(b), nil
}
func (w *mvcBenchDiscardWriter) reset() {
	clear(w.hdr)
	w.status = 0
}

// BenchmarkMVCTypedOperationExecution measures zero-boxing generic typed operation
// execution through mvc.ExecuteTypedOperation.
func BenchmarkMVCTypedOperationExecution(b *testing.B) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BenchMVCTypedApp",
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

	mvc.RegisterTypedOperation(app, "deploy.validate.typed", func(_ context.Context, _ *mvc.App, in mvcBenchDeployInput) (string, error) {
		if in.Name == "" || in.Env == "" {
			return "", nil
		}
		return in.Name, nil
	})

	ctx := context.Background()
	in := mvcBenchDeployInput{Name: "deploy-api", Env: "production"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := mvc.ExecuteTypedOperation[mvcBenchDeployInput, string](ctx, app, "deploy.validate.typed", in)
		if err != nil || out != "deploy-api" {
			b.Fatalf("out=%q err=%v", out, err)
		}
	}
	b.StopTimer()
}

// BenchmarkMVCHTTPEndToEndPrebuilt isolates mvc.App HTTP middleware + routing + Bearer auth +
// typed operation execution cost without per-iteration httptest.NewRequest / NewRecorder allocations.
func BenchmarkMVCHTTPEndToEndPrebuilt(b *testing.B) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BenchMVCHTTPPrebuiltApp",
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

	mvc.RegisterTypedOperation(app, "deploy.validate.typed", func(_ context.Context, _ *mvc.App, in mvcBenchDeployInput) (string, error) {
		return in.Name, nil
	})
	app.Router.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = mvc.ExecuteTypedOperation[mvcBenchDeployInput, string](r.Context(), app, "deploy.validate.typed", mvcBenchDeployInput{
			Name: "deploy-api",
			Env:  "production",
		})
		w.WriteHeader(http.StatusOK)
	}))

	tok, _ := app.TokenSigner.Sign("bench-user", 3600*1e9, nil)
	baseReq := httptest.NewRequest(http.MethodPost, "/api/deploy", nil)
	baseReq.Header.Set("Authorization", "Bearer "+tok)
	bodyBytes := []byte(`{}`)
	var bodyReader bytes.Reader
	rw := &mvcBenchDiscardWriter{hdr: make(http.Header, 12)}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bodyReader.Reset(bodyBytes)
		req := *baseReq
		req.Body = io.NopCloser(&bodyReader)
		rw.reset()
		app.ServeHTTP(rw, &req)
		if rw.status != http.StatusOK {
			b.Fatalf("status=%d", rw.status)
		}
	}
	b.StopTimer()
}

// BenchmarkTierB_Parallel_MVCHTTPEndToEnd measures multi-core parallel HTTP API throughput
// through mvc.App across GOMAXPROCS workers.
func BenchmarkTierB_Parallel_MVCHTTPEndToEnd(b *testing.B) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "BenchMVCParallelApp",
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

	mvc.RegisterTypedOperation(app, "deploy.validate.typed", func(_ context.Context, _ *mvc.App, in mvcBenchDeployInput) (string, error) {
		return in.Name, nil
	})
	app.Router.Handle(http.MethodPost, "/api/deploy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = mvc.ExecuteTypedOperation[mvcBenchDeployInput, string](r.Context(), app, "deploy.validate.typed", mvcBenchDeployInput{
			Name: "deploy-api",
			Env:  "production",
		})
		w.WriteHeader(http.StatusOK)
	}))

	tok, _ := app.TokenSigner.Sign("bench-user", 3600*1e9, nil)
	baseReq := httptest.NewRequest(http.MethodPost, "/api/deploy", nil)
	baseReq.Header.Set("Authorization", "Bearer "+tok)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		rw := &mvcBenchDiscardWriter{hdr: make(http.Header, 12)}
		for pb.Next() {
			req := *baseReq
			rw.reset()
			app.ServeHTTP(rw, &req)
			if rw.status != http.StatusOK {
				b.Fatalf("status=%d", rw.status)
			}
		}
	})
	b.StopTimer()
}

