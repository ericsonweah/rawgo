package mvc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/search"
)

func TestMVCSearchIntegration_DurableRestart_Operations_AndHTTPRoutes(t *testing.T) {
	// 1. Verify github.com/ericsonweah/rawgo/primitives/search v0.2.0 is registered in IntegratedPrimitives()
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "search" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/search" && p.Version == "v0.2.0" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/search v0.2.0 in mvc.IntegratedPrimitives()")
	}

	dataDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	app1, err := mvc.New(mvc.Options{
		Config:                 cfg,
		DataDir:                dataDir,
		EnablePersistentSearch: true,
	})
	if err != nil {
		t.Fatalf("mvc.New(app1): %v", err)
	}

	// 2. Index via reusable MVC operation ("search.index")
	_, err = app1.ExecuteOperation(context.Background(), "search.index", map[string]any{
		"id": "kb-passkeys",
		"fields": map[string]string{
			"title": "FIDO2 Passkey Deployment Guide",
			"body":  "Configure WebAuthn Relying Party origins and <script>xss</script> safety.",
		},
		"facets": map[string][]string{
			"category": {"security"},
		},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(search.index): %v", err)
	}
	if err := app1.Shutdown(context.Background()); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	// 3. Restart a fresh MVC instance on the same DataDir and verify WAL recovery + GET /api/search!
	app2, err := mvc.New(mvc.Options{
		Config:                 cfg,
		DataDir:                dataDir,
		EnablePersistentSearch: true,
	})
	if err != nil {
		t.Fatalf("mvc.New(app2): %v", err)
	}
	defer app2.Shutdown(context.Background())

	app2.MountSearchRoutes("/api/search")

	rec := httptest.NewRecorder()
	app2.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/search?q=passkey+webauthn&facet=category", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/search status=%d body=%s", rec.Code, rec.Body.String())
	}

	var res search.SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode SearchResult: %v", err)
	}
	if res.Total != 1 || res.Hits[0].ID != "kb-passkeys" {
		t.Fatalf("unexpected search result after restart: %+v", res)
	}
	if strings.Contains(res.Hits[0].Highlights["body"], "<script>") {
		t.Fatalf("unescaped <script> in highlight output: %s", res.Hits[0].Highlights["body"])
	}
	if len(res.Facets["category"]) != 1 || res.Facets["category"][0].Value != "security" {
		t.Fatalf("unexpected category facets: %+v", res.Facets)
	}
}
