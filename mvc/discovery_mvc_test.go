package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/discovery"
)

func TestMVCDiscoveryIntegrationAndBridge(t *testing.T) {
	ctx := context.Background()
	cfg := config.New()
	cfg.Set("APP_NAME", "discovery-mvc-app")
	cfg.Set("APP_SECRET", "discovery-mvc-test-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify reusable business operation "discovery.register" and "discovery.resolve"
	regOut, err := app.ExecuteOperation(ctx, "discovery.register", map[string]any{
		"namespace":   "prod",
		"service":     "catalog",
		"instance_id": "cat-mvc-1",
		"address":     "http://10.80.0.1:8080",
		"protocol":    "http",
		"version":     "v2.0.0",
		"zone":        "us-east-1a",
		"owner_id":    "mvc-owner",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation discovery.register: %v", err)
	}
	regRes, ok := regOut.(discovery.RegisterResult)
	if !ok || regRes.LeaseID == "" {
		t.Fatalf("unexpected RegisterResult: %+v", regOut)
	}

	resOut, err := app.ExecuteOperation(ctx, "discovery.resolve", map[string]any{
		"namespace": "prod",
		"service":   "catalog",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation discovery.resolve: %v", err)
	}
	resolved := resOut.(discovery.ResolveResult)
	if len(resolved.Instances) != 1 || resolved.Instances[0].Addr() != "http://10.80.0.1:8080" {
		t.Fatalf("unexpected resolved instances: %+v", resolved)
	}

	// 2. Verify MicroserviceDiscoveryBridge composes discovery.Resolver with microservice.Resolver
	bridge := NewMicroserviceDiscoveryBridge(app.Discovery, "prod")
	msEps, err := bridge.Resolve(ctx, "catalog")
	if err != nil || len(msEps) != 1 || msEps[0].Addr != "http://10.80.0.1:8080" {
		t.Fatalf("MicroserviceDiscoveryBridge.Resolve failed: err=%v eps=%+v", err, msEps)
	}

	// 3. Verify draining via operation excludes instance from both discovery.Resolve and bridge.Resolve
	if _, err := app.ExecuteOperation(ctx, "discovery.drain", map[string]any{
		"namespace":   "prod",
		"service":     "catalog",
		"instance_id": "cat-mvc-1",
		"lease_id":    regRes.LeaseID,
	}); err != nil {
		t.Fatalf("ExecuteOperation discovery.drain: %v", err)
	}
	if _, err := bridge.Resolve(ctx, "catalog"); err == nil {
		t.Fatalf("expected bridge.Resolve to return error when instance is draining")
	}

	// 4. Verify MountDiscoveryEndpoints HTTP control plane integration
	app.MountDiscoveryEndpoints("/api/discovery")
	body, _ := json.Marshal(discovery.RegisterRequest{
		OwnerID: "http-owner",
		TTL:     30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "shipping",
			InstanceID: "shp-http-1",
			Endpoints:  []discovery.Endpoint{{Address: "http://10.80.0.2:8080"}},
		},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/discovery/v1/register", bytes.NewReader(body))
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/discovery/v1/register status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Verify Agent registration is cleaned up on app.Shutdown
	_, err = app.DiscoveryAgent.Register(ctx, discovery.RegisterRequest{
		TTL: 30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "agent-svc",
			InstanceID: "ag-1",
			Endpoints:  []discovery.Endpoint{{Address: "http://10.80.0.3:8080"}},
		},
	})
	if err != nil {
		t.Fatalf("DiscoveryAgent.Register: %v", err)
	}
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}
	if _, err := app.Discovery.Resolve(ctx, discovery.ResolveQuery{Namespace: "prod", Service: "agent-svc"}); !errors.Is(err, discovery.ErrClosed) {
		t.Fatalf("expected ErrClosed after app.Shutdown, got %v", err)
	}
}
