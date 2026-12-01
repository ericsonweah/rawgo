package core_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/config"
)

type testExtension struct {
	name     string
	attached bool
	started  bool
	stopped  bool
	order    *[]string
}

func (e *testExtension) Name() string { return e.name }
func (e *testExtension) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{{Name: "ai", ModulePath: "github.com/ericsonweah/rawgo/primitives/ai", Version: "v0.1.0"}}
}
func (e *testExtension) Attach(app *core.App) error {
	e.attached = true
	*e.order = append(*e.order, "attach:"+e.name)
	app.Router.Handle(http.MethodGet, "/ext/"+e.name, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ext:" + e.name))
	}))
	return nil
}
func (e *testExtension) Start(_ context.Context) error {
	e.started = true
	*e.order = append(*e.order, "start:"+e.name)
	return nil
}
func (e *testExtension) Shutdown(_ context.Context) error {
	e.stopped = true
	*e.order = append(*e.order, "stop:"+e.name)
	return nil
}

func TestCoreKernelLifecycleExtensionsAndReducedDependencyClosure(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-core-kernel-test-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	var events []string
	extA := &testExtension{name: "pack-a", order: &events}
	extB := &testExtension{name: "pack-b", order: &events}

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{extA, extB},
	})
	if err != nil {
		t.Fatalf("core.New failed: %v", err)
	}

	app.RegisterOperation("orders.total", func(_ context.Context, _ *core.App, in map[string]any) (any, error) {
		return map[string]any{"ok": true, "sku": in["sku"]}, nil
	})

	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	// Verify /healthz and /_core/manifest
	req := httptest.NewRequest(http.MethodGet, "/_core/manifest", nil)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status=%d body=%s", rec.Code, rec.Body.String())
	}
	var manifest map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if int(manifest["core_primitives"].(float64)) != 21 {
		t.Fatalf("expected 21 core primitives, got %v", manifest["core_primitives"])
	}
	if int(manifest["active_primitives"].(float64)) != 22 {
		t.Fatalf("expected 22 active primitives with extension, got %v", manifest["active_primitives"])
	}

	// Verify extension route
	extReq := httptest.NewRequest(http.MethodGet, "/ext/pack-a", nil)
	extRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(extRec, extReq)
	if extRec.Code != http.StatusOK || extRec.Body.String() != "ext:pack-a" {
		t.Fatalf("unexpected extension response: code=%d body=%q", extRec.Code, extRec.Body.String())
	}

	// Verify reusable business operation
	opRes, err := app.ExecuteOperation(ctx, "orders.total", map[string]any{"sku": "RG-100"})
	if err != nil {
		t.Fatalf("ExecuteOperation: %v", err)
	}
	if opRes.(map[string]any)["sku"] != "RG-100" {
		t.Fatalf("unexpected opRes: %+v", opRes)
	}

	// Verify duplicate extension rejection
	if dupErr := app.Use(extA); dupErr == nil {
		t.Fatal("expected duplicate extension registration to fail")
	}

	// Verify /livez and /readyz return 200 OK while active, then /readyz transitions to 503 during drain/Shutdown while /livez remains 200 OK.
	liveRec1 := httptest.NewRecorder()
	app.Handler().ServeHTTP(liveRec1, httptest.NewRequest(http.MethodGet, "/livez", nil))
	readyRec1 := httptest.NewRecorder()
	app.Handler().ServeHTTP(readyRec1, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if liveRec1.Code != http.StatusOK || readyRec1.Code != http.StatusOK {
		t.Fatalf("expected /livez=200 and /readyz=200 before shutdown, got live=%d ready=%d", liveRec1.Code, readyRec1.Code)
	}

	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}

	liveRec2 := httptest.NewRecorder()
	app.Handler().ServeHTTP(liveRec2, httptest.NewRequest(http.MethodGet, "/livez", nil))
	readyRec2 := httptest.NewRecorder()
	app.Handler().ServeHTTP(readyRec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if liveRec2.Code != http.StatusOK || readyRec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /livez=200 and /readyz=503 after shutdown drain, got live=%d ready=%d", liveRec2.Code, readyRec2.Code)
	}

	wantOrder := "attach:pack-a,attach:pack-b,start:pack-a,start:pack-b,stop:pack-b,stop:pack-a"
	if got := strings.Join(events, ","); got != wantOrder {
		t.Fatalf("extension lifecycle order mismatch: got %q, want %q", got, wantOrder)
	}

	// Verify authentic Go package dependency closure reduction:
	// github.com/ericsonweah/rawgo/mvc/core must depend on <= 35 github.com/ericsonweah/rawgo/primitives/* packages (vs 300+ for github.com/ericsonweah/rawgo/mvc).
	cmd := exec.Command("go", "list", "-deps", "github.com/ericsonweah/rawgo/mvc/core")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps github.com/ericsonweah/rawgo/mvc/core failed: %v\n%s", err, string(out))
	}
	rawgoDeps := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(line, "github.com/ericsonweah/rawgo/primitives/") {
			rawgoDeps++
		}
	}
	if rawgoDeps == 0 || rawgoDeps > 35 {
		t.Fatalf("expected github.com/ericsonweah/rawgo/mvc/core to depend on 1..35 primitives packages, got %d", rawgoDeps)
	}
}
