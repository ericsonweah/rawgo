package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/validation"
)

func TestContainerLifetimesValidationAndCycleDiagnostics(t *testing.T) {
	ctx := context.Background()
	c := mvc.NewContainer()

	var singletonBuilds, scopedBuilds, transientBuilds int
	var closedOrder []string

	if err := mvc.ProvideTyped[string](c, "cfg.dsn", mvc.LifetimeSingleton, nil, func(ctx context.Context, c *mvc.Container) (string, error) {
		singletonBuilds++
		return "store://local", nil
	}, func(ctx context.Context, val string) error {
		closedOrder = append(closedOrder, "cfg.dsn")
		return nil
	}); err != nil {
		t.Fatalf("ProvideTyped cfg.dsn: %v", err)
	}

	// Duplicate registration must fail with ErrDuplicateService
	if err := mvc.ProvideTyped[string](c, "cfg.dsn", mvc.LifetimeSingleton, nil, func(ctx context.Context, c *mvc.Container) (string, error) {
		return "dup", nil
	}, nil); !errors.Is(err, mvc.ErrDuplicateService) {
		t.Fatalf("expected ErrDuplicateService, got %v", err)
	}

	if err := mvc.ProvideTyped[string](c, "repo.users", mvc.LifetimeSingleton, []string{"cfg.dsn"}, func(ctx context.Context, c *mvc.Container) (string, error) {
		dsn, err := mvc.ResolveTyped[string](ctx, c, "cfg.dsn")
		if err != nil {
			return "", err
		}
		return "repo(" + dsn + ")", nil
	}, func(ctx context.Context, val string) error {
		closedOrder = append(closedOrder, "repo.users")
		return nil
	}); err != nil {
		t.Fatalf("ProvideTyped repo.users: %v", err)
	}

	if err := mvc.ProvideTyped[int](c, "req.scope_id", mvc.LifetimeScoped, []string{"repo.users"}, func(ctx context.Context, c *mvc.Container) (int, error) {
		scopedBuilds++
		return scopedBuilds, nil
	}, nil); err != nil {
		t.Fatalf("ProvideTyped req.scope_id: %v", err)
	}

	if err := mvc.ProvideTyped[int](c, "nonce.transient", mvc.LifetimeTransient, nil, func(ctx context.Context, c *mvc.Container) (int, error) {
		transientBuilds++
		return transientBuilds, nil
	}, nil); err != nil {
		t.Fatalf("ProvideTyped nonce.transient: %v", err)
	}

	if err := c.BootEager(ctx); err != nil {
		t.Fatalf("BootEager: %v", err)
	}
	if singletonBuilds != 1 {
		t.Fatalf("expected singleton built once during BootEager, got %d", singletonBuilds)
	}

	// Scoped resolution within two independent child scopes
	scopeA := c.NewScope()
	scopeB := c.NewScope()
	idA1, _ := mvc.ResolveTyped[int](ctx, scopeA, "req.scope_id")
	idA2, _ := mvc.ResolveTyped[int](ctx, scopeA, "req.scope_id")
	idB1, _ := mvc.ResolveTyped[int](ctx, scopeB, "req.scope_id")
	if idA1 != 1 || idA2 != 1 || idB1 != 2 {
		t.Fatalf("unexpected scoped IDs: idA1=%d idA2=%d idB1=%d", idA1, idA2, idB1)
	}

	// Transient resolution builds a new value every time
	t1, _ := mvc.ResolveTyped[int](ctx, c, "nonce.transient")
	t2, _ := mvc.ResolveTyped[int](ctx, c, "nonce.transient")
	if t1 != 1 || t2 != 2 {
		t.Fatalf("expected transient builds 1 and 2, got %d and %d", t1, t2)
	}

	// Close container and verify reverse topological teardown order
	if err := c.Close(ctx); err != nil {
		t.Fatalf("c.Close: %v", err)
	}
	if got := strings.Join(closedOrder, ","); got != "repo.users,cfg.dsn" {
		t.Fatalf("closedOrder = %q, want %q", got, "repo.users,cfg.dsn")
	}

	// Verify MissingDependency and DependencyCycle diagnostics
	cMissing := mvc.NewContainer()
	_ = mvc.ProvideTyped[string](cMissing, "svc.a", mvc.LifetimeSingleton, []string{"svc.nonexistent"}, func(ctx context.Context, c *mvc.Container) (string, error) {
		return "a", nil
	}, nil)
	if _, err := cMissing.Validate(); !errors.Is(err, mvc.ErrMissingDependency) {
		t.Fatalf("expected ErrMissingDependency, got %v", err)
	}

	cCycle := mvc.NewContainer()
	_ = mvc.ProvideTyped[string](cCycle, "alpha", mvc.LifetimeSingleton, []string{"beta"}, func(ctx context.Context, c *mvc.Container) (string, error) {
		return "a", nil
	}, nil)
	_ = mvc.ProvideTyped[string](cCycle, "beta", mvc.LifetimeSingleton, []string{"alpha"}, func(ctx context.Context, c *mvc.Container) (string, error) {
		return "b", nil
	}, nil)
	if _, err := cCycle.Validate(); !errors.Is(err, mvc.ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle, got %v", err)
	}
}

func TestModulesSelectiveLifecyclePartialStartupUnwindAndResourceOwnership(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "LifecycleTestApp",
		"APP_SECRET": "lifecycle-test-secret-key-2026",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	if app.LifecycleState() != mvc.StateConstructed {
		t.Fatalf("initial state = %s, want %s", app.LifecycleState(), mvc.StateConstructed)
	}

	var events []string
	var externalClosed bool

	// External application-provided resource (OwnedByFramework: false): must NEVER be closed by MVC
	if err := app.RegisterResource(mvc.ManagedResource{
		Name:             "external-pool",
		OwnedByFramework: false,
		Start: func(ctx context.Context) error {
			events = append(events, "start:external-pool")
			return nil
		},
		Close: func(ctx context.Context) error {
			externalClosed = true
			events = append(events, "close:external-pool")
			return nil
		},
	}); err != nil {
		t.Fatalf("RegisterResource external-pool: %v", err)
	}

	// Framework-owned resource 1
	if err := app.RegisterResource(mvc.ManagedResource{
		Name:             "owned-res-1",
		OwnedByFramework: true,
		Start: func(ctx context.Context) error {
			events = append(events, "start:owned-res-1")
			return nil
		},
		Close: func(ctx context.Context) error {
			events = append(events, "close:owned-res-1")
			return nil
		},
	}); err != nil {
		t.Fatalf("RegisterResource owned-res-1: %v", err)
	}

	// Module B depends on Module A, and fails during OnStart on the first attempt
	failStart := true
	if err := app.RegisterModule(mvc.ModuleSpec{
		Name:      "mod.billing",
		DependsOn: []string{"mod.accounts"},
		OnStart: func(ctx context.Context, a *mvc.App) error {
			events = append(events, "start:mod.billing")
			if failStart {
				return errors.New("payment gateway unreachable")
			}
			return nil
		},
		OnStop: func(ctx context.Context, a *mvc.App) error {
			events = append(events, "stop:mod.billing")
			return nil
		},
	}); err != nil {
		t.Fatalf("RegisterModule mod.billing: %v", err)
	}

	if err := app.RegisterModule(mvc.ModuleSpec{
		Name: "mod.accounts",
		Register: func(a *mvc.App, c *mvc.Container) error {
			a.RegisterOperation("accounts.ping", func(ctx context.Context, app *mvc.App, input map[string]any) (any, error) {
				return "pong", nil
			})
			return nil
		},
		OnStart: func(ctx context.Context, a *mvc.App) error {
			events = append(events, "start:mod.accounts")
			return nil
		},
		OnStop: func(ctx context.Context, a *mvc.App) error {
			events = append(events, "stop:mod.accounts")
			return nil
		},
	}); err != nil {
		t.Fatalf("RegisterModule mod.accounts: %v", err)
	}

	// Attempt 1: mod.billing fails in OnStart -> mod.accounts and owned-res-1 unwind in reverse order!
	err = app.StartWithOptions(ctx, mvc.StartOptions{Mode: mvc.ModeCLI})
	var startErr *mvc.StartupError
	if !errors.As(err, &startErr) || startErr.Step != "module.start:mod.billing" {
		t.Fatalf("expected *mvc.StartupError at module.start:mod.billing, got %v", err)
	}
	if app.LifecycleState() != mvc.StateFailed {
		t.Fatalf("state after partial-startup failure = %s, want %s", app.LifecycleState(), mvc.StateFailed)
	}
	if externalClosed {
		t.Fatalf("external resource (OwnedByFramework=false) must NOT be closed by MVC during unwind")
	}
	wantTrace1 := "start:external-pool,start:owned-res-1,start:mod.accounts,start:mod.billing,stop:mod.accounts,close:owned-res-1"
	if got := strings.Join(events, ","); got != wantTrace1 {
		t.Fatalf("unwind trace = %q, want %q", got, wantTrace1)
	}

	// Attempt 2: Fix mod.billing and start cleanly in ModeCLI, then ShutdownGraceful
	events = nil
	failStart = false
	if err := app.StartWithOptions(ctx, mvc.StartOptions{Mode: mvc.ModeCLI}); err != nil {
		t.Fatalf("StartWithOptions attempt 2: %v", err)
	}
	if app.LifecycleState() != mvc.StateReady {
		t.Fatalf("state = %s, want %s", app.LifecycleState(), mvc.StateReady)
	}

	res, err := app.ExecuteOperation(ctx, "accounts.ping", nil)
	if err != nil || res != "pong" {
		t.Fatalf("ExecuteOperation(accounts.ping) = %v, %v", res, err)
	}

	if err := app.ShutdownGraceful(ctx); err != nil {
		t.Fatalf("ShutdownGraceful: %v", err)
	}
	if app.LifecycleState() != mvc.StateStopped {
		t.Fatalf("state after ShutdownGraceful = %s, want %s", app.LifecycleState(), mvc.StateStopped)
	}
	if externalClosed {
		t.Fatalf("external resource (OwnedByFramework=false) must NOT be closed by MVC on ShutdownGraceful")
	}
	wantTrace2 := "start:external-pool,start:owned-res-1,start:mod.accounts,start:mod.billing,stop:mod.billing,stop:mod.accounts,close:owned-res-1"
	if got := strings.Join(events, ","); got != wantTrace2 {
		t.Fatalf("clean lifecycle trace = %q, want %q", got, wantTrace2)
	}
}

func TestTrustBoundariesBackgroundContextValidationAndProductionErrors(t *testing.T) {
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "SecurityBoundaryApp",
		"APP_ENV":    "production",
		"APP_SECRET": "security-boundary-secret-key-2026",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(context.Background())

	// 1. BackgroundContext preserves TraceContext & Principal without inheriting request cancellation
	reqCtx, cancelReq := context.WithCancel(context.Background())
	reqCtx = observe.WithTraceContext(reqCtx, observe.TraceContext{TraceID: "trace-abc", SpanID: "span-123"})
	reqCtx = security.WithPrincipal(reqCtx, &security.Principal{ID: "usr-9", Username: "alice"})

	bgCtx, cancelBg := app.BackgroundContext(reqCtx, time.Second)
	defer cancelBg()
	cancelReq() // Cancel the HTTP request context immediately

	if bgCtx.Err() != nil {
		t.Fatalf("expected BackgroundContext to remain active after request context cancellation, got %v", bgCtx.Err())
	}
	tc, ok := observe.TraceContextFromContext(bgCtx)
	if !ok || tc.TraceID != "trace-abc" {
		t.Fatalf("expected TraceID=trace-abc in BackgroundContext, got %+v", tc)
	}
	p, ok := security.PrincipalFromContext(bgCtx)
	if !ok || p == nil || p.ID != "usr-9" {
		t.Fatalf("expected Principal usr-9 in BackgroundContext, got %+v", p)
	}

	// 2. TrustBoundaryMiddleware, BindAndValidateRequest, and WriteProductionSafeError
	mw := app.TrustBoundaryMiddleware(mvc.TrustBoundaryConfig{
		MaxBodyBytes:         128,
		AllowedHosts:         []string{"app.example.com"},
		TrustedProxies:       []string{"10.0.0.1"},
		EnforceBrowserOrigin: true,
	})

	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/fail" {
			app.WriteProductionSafeError(w, r, http.StatusInternalServerError, "Unable to process order", errors.New("sql: disk /var/db/secret.wal full"))
			return
		}
		fields, vErrs, bErr := app.BindAndValidateRequest(w, r, 128, func(v *validation.Validator, fields map[string]string) {
			v.Required("title", fields["title"], "Title")
		})
		if bErr != nil {
			http.Error(w, "payload too large or malformed", http.StatusRequestEntityTooLarge)
			return
		}
		if vErrs.HasErrors() {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(vErrs.First("title")))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ip=" + mvc.ResolvedClientIPFromContext(r.Context()) + " title=" + fields["title"]))
	}))

	// 2a. Untrusted Host rejected with 400
	rHost := httptest.NewRequest(http.MethodGet, "http://evil.example.org/items", nil)
	wHost := httptest.NewRecorder()
	handler.ServeHTTP(wHost, rHost)
	if wHost.Code != http.StatusBadRequest {
		t.Fatalf("untrusted Host status = %d, want 400", wHost.Code)
	}

	// 2b. Cross-site Origin rejected with 403
	rOrigin := httptest.NewRequest(http.MethodPost, "http://app.example.com/items", strings.NewReader("title=ok"))
	rOrigin.Header.Set("Origin", "https://attacker.example.net")
	wOrigin := httptest.NewRecorder()
	handler.ServeHTTP(wOrigin, rOrigin)
	if wOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-site Origin status = %d, want 403", wOrigin.Code)
	}

	// 2c. Spoofed X-Forwarded-For from untrusted peer (198.51.100.7) is ignored; trusted proxy (10.0.0.1) is honored
	rSpoof := httptest.NewRequest(http.MethodPost, "http://app.example.com/items", strings.NewReader("title=hello"))
	rSpoof.RemoteAddr = "198.51.100.7:54321"
	rSpoof.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rSpoof.Header.Set("X-Forwarded-For", "1.2.3.4")
	wSpoof := httptest.NewRecorder()
	handler.ServeHTTP(wSpoof, rSpoof)
	if wSpoof.Code != http.StatusOK || !strings.Contains(wSpoof.Body.String(), "ip=198.51.100.7 title=hello") {
		t.Fatalf("spoofed XFF response = %d %q", wSpoof.Code, wSpoof.Body.String())
	}

	rTrusted := httptest.NewRequest(http.MethodPost, "http://app.example.com/items", strings.NewReader(`{"title":"json-item"}`))
	rTrusted.RemoteAddr = "10.0.0.1:443"
	rTrusted.Header.Set("Content-Type", "application/json")
	rTrusted.Header.Set("X-Forwarded-For", "203.0.113.50, 10.0.0.1")
	wTrusted := httptest.NewRecorder()
	handler.ServeHTTP(wTrusted, rTrusted)
	if wTrusted.Code != http.StatusOK || !strings.Contains(wTrusted.Body.String(), "ip=203.0.113.50 title=json-item") {
		t.Fatalf("trusted proxy XFF response = %d %q", wTrusted.Code, wTrusted.Body.String())
	}

	// 2d. Production error response hides internal filesystem/database error strings
	rFail := httptest.NewRequest(http.MethodGet, "http://app.example.com/api/fail", nil)
	wFail := httptest.NewRecorder()
	handler.ServeHTTP(wFail, rFail)
	if wFail.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", wFail.Code)
	}
	if strings.Contains(wFail.Body.String(), "/var/db/secret.wal") || !strings.Contains(wFail.Body.String(), "Unable to process order") {
		t.Fatalf("production error leaked internal detail: %s", wFail.Body.String())
	}
}
