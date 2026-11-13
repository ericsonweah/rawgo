package mvc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/proxy"
)

func TestProxyMVCIntegrationAndDiscoveryBridge(t *testing.T) {
	// 1. Verify "proxy" is registered in IntegratedPrimitives()
	found := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "proxy" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/proxy" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/proxy in IntegratedPrimitives()")
	}

	// 2. Start two test upstream servers
	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "up1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("up1:" + r.URL.Path))
	}))
	defer up1.Close()

	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "up2")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("up2:" + r.URL.Path))
	}))
	defer up2.Close()

	cfg := config.New()
	cfg.Set("APP_NAME", "ProxyMVCTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	var completedEvents atomic.Int32
	app.Events.Subscribe("proxy.request.completed", func(_ context.Context, _ event.Event) error {
		completedEvents.Add(1)
		return nil
	})

	// 3. Configure initial pool and route on app.Proxy using the standalone proxy public API
	if err := app.Proxy.UpsertPool(proxy.PoolConfig{
		Name:     "orders-pool",
		Balancer: proxy.BalancerRoundRobin,
		Backends: []proxy.BackendConfig{
			{ID: "up1", URL: up1.URL, Weight: 1},
		},
	}); err != nil {
		t.Fatalf("UpsertPool: %v", err)
	}
	if err := app.Proxy.UpsertRoute(proxy.RouteConfig{
		ID:         "orders-route",
		PathPrefix: "/gateway/orders",
		Pool:       "orders-pool",
		Rewrite: proxy.RewriteConfig{
			StripPrefix: "/gateway",
		},
	}); err != nil {
		t.Fatalf("UpsertRoute: %v", err)
	}

	app.MountProxy("/gateway")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/gateway/orders/42", nil)
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "up1:/orders/42" {
		t.Fatalf("unexpected gateway response: status=%d body=%q", rec.Code, rec.Body.String())
	}

	if completedEvents.Load() < 1 {
		t.Fatalf("expected proxy.request.completed event to be published on app.Events")
	}

	// 4. Register both up1 and up2 in app.Discovery and sync to app.Proxy via MVC operation
	up1HostPort := strings.TrimPrefix(up1.URL, "http://")
	up2HostPort := strings.TrimPrefix(up2.URL, "http://")
	for _, item := range []struct{ id, addr string }{
		{"up1", up1HostPort},
		{"up2", up2HostPort},
	} {
		if _, err := app.ExecuteOperation(ctx, "discovery.register", map[string]any{
			"namespace":   "default",
			"service":     "orders-svc",
			"instance_id": item.id,
			"address":     item.addr,
			"protocol":    "http",
		}); err != nil {
			t.Fatalf("discovery.register %s: %v", item.id, err)
		}
	}

	syncOut, err := app.ExecuteOperation(ctx, "proxy.sync_discovery_pool", map[string]any{
		"namespace": "default",
		"service":   "orders-svc",
		"pool":      "orders-pool",
	})
	if err != nil {
		t.Fatalf("proxy.sync_discovery_pool: %v", err)
	}
	syncMap, _ := syncOut.(map[string]any)
	if syncMap["synced_backends"] != 2 {
		t.Fatalf("expected 2 synced backends, got %v", syncOut)
	}

	// Drain up1 via MVC operation and verify traffic routes solely to up2
	if _, err := app.ExecuteOperation(ctx, "proxy.drain_backend", map[string]any{
		"pool":       "orders-pool",
		"backend_id": "up1",
	}); err != nil {
		t.Fatalf("proxy.drain_backend: %v", err)
	}

	for i := 0; i < 4; i++ {
		r2 := httptest.NewRecorder()
		app.ServeHTTP(r2, httptest.NewRequest(http.MethodGet, "/gateway/orders/99", nil))
		if r2.Header().Get("X-Upstream") != "up2" {
			t.Fatalf("expected traffic on up2 after draining up1, got %q", r2.Header().Get("X-Upstream"))
		}
	}

	snapAny, err := app.ExecuteOperation(ctx, "proxy.snapshot", nil)
	if err != nil {
		t.Fatalf("proxy.snapshot: %v", err)
	}
	snap, ok := snapAny.(proxy.ProxySnapshot)
	if !ok || snap.RequestsTotal < 5 {
		t.Fatalf("unexpected proxy snapshot: %+v", snapAny)
	}
}
