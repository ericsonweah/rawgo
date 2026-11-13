package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/feature"
)

func TestMVCFeatureIntegration_DurableRestart_Operations_AndRouteGuard(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", dataDir)

	app1, err := New(Options{Config: cfg, EnablePersistentFeatures: true})
	if err != nil {
		t.Fatalf("mvc.New app1 failed: %v", err)
	}
	_, err = app1.ExecuteOperation(context.Background(), "feature.upsert", map[string]any{
		"key":                  "instant-search",
		"enabled":              true,
		"rollout_basis_points": 10000,
		"default_variant":      "v2-bm25f",
	})
	if err != nil {
		t.Fatalf("feature.upsert failed: %v", err)
	}
	if err := app1.Shutdown(context.Background()); err != nil {
		t.Fatalf("app1.Shutdown failed: %v", err)
	}

	// Reopen and verify WAL recovery + route guard + bootstrap endpoint
	app2, err := New(Options{Config: cfg, EnablePersistentFeatures: true})
	if err != nil {
		t.Fatalf("mvc.New app2 failed: %v", err)
	}
	defer app2.Shutdown(context.Background())

	app2.MountFeatureRoutes("/api/features")
	app2.Router.Get("/beta-endpoint", func(w http.ResponseWriter, r *http.Request) {
		app2.RequireFeature("instant-search", nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("beta-ok"))
		})).ServeHTTP(w, r)
	})

	req := httptest.NewRequest(http.MethodGet, "/beta-endpoint?subject=user-1", nil)
	rec := httptest.NewRecorder()
	app2.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "beta-ok" {
		t.Fatalf("expected 200 beta-ok, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify bootstrap endpoint
	bootReq := httptest.NewRequest(http.MethodGet, "/api/features/bootstrap?subject=user-1", nil)
	bootRec := httptest.NewRecorder()
	app2.Router.ServeHTTP(bootRec, bootReq)
	var boot feature.ClientBootstrap
	if err := json.Unmarshal(bootRec.Body.Bytes(), &boot); err != nil {
		t.Fatalf("unmarshal bootstrap failed: %v", err)
	}
	if !boot.Evaluations["instant-search"].Enabled || boot.Evaluations["instant-search"].Variant != "v2-bm25f" {
		t.Fatalf("unexpected bootstrap evaluations: %+v", boot)
	}
}
