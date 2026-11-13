package mvc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	rawjs "github.com/ericsonweah/rawgo/primitives/js"
)

func TestMVCJSIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	// 1. Verify "js" is registered in IntegratedPrimitives()
	found := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "js" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/js" && p.Version == "v1.0.0" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected github.com/ericsonweah/rawgo/primitives/js v1.0.0 in IntegratedPrimitives()")
	}

	// 2. Verify /_js/rawgo-js.mjs is served through app.Router with identical SRI ETag
	req := httptest.NewRequest(http.MethodGet, "/_js/rawgo-js.mjs", nil)
	rec := httptest.NewRecorder()
	app.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_js/rawgo-js.mjs, got %d", rec.Code)
	}
	wantSRI, err := rawjs.SubresourceIntegrity("rawgo-js.mjs")
	if err != nil {
		t.Fatalf("SubresourceIntegrity failed: %v", err)
	}
	if gotETag := rec.Header().Get("ETag"); gotETag != `"`+wantSRI+`"` {
		t.Fatalf("ETag mismatch: got %q, want %q", gotETag, `"`+wantSRI+`"`)
	}

	// 3. Verify fingerprinted asset path in app.Assets
	assetURL := app.Assets.Path("rawgo-js.mjs")
	if !strings.HasPrefix(assetURL, "/assets/rawgo-js.") {
		t.Fatalf("unexpected asset URL from app.Assets: %q", assetURL)
	}

	// 4. Verify reusable MVC operations ("js.manifest", "js.serialize_state", "js.import_map")
	manifestOut, err := app.ExecuteOperation(context.Background(), "js.manifest", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(js.manifest) failed: %v", err)
	}
	manifest, ok := manifestOut.(map[string]rawjs.AssetInfo)
	if !ok || manifest["rawgo-js.mjs"].SRI != wantSRI {
		t.Fatalf("unexpected js.manifest result: %+v", manifestOut)
	}

	serializedOut, err := app.ExecuteOperation(context.Background(), "js.serialize_state", map[string]any{
		"state": map[string]any{"counter": 7, "tag": "</script>"},
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(js.serialize_state) failed: %v", err)
	}
	serializedStr, ok := serializedOut.(string)
	if !ok || strings.Contains(serializedStr, "</script>") {
		t.Fatalf("unexpected serialized state: %v", serializedOut)
	}

	// 5. Verify template helper functions (rawgoJSImportMap, rawgoJSScriptTag, rawgoJSState)
	if err := app.Views.RegisterPage("js_test", `{{ rawgoJSImportMap "n1" }}{{ rawgoJSScriptTag "rawgo-js.mjs" "n1" }}{{ rawgoJSState "st1" .Data.State }}`); err != nil {
		t.Fatalf("RegisterPage failed: %v", err)
	}
	viewRec := httptest.NewRecorder()
	viewReq := httptest.NewRequest(http.MethodGet, "/js_test", nil)
	app.RenderView(viewRec, viewReq, http.StatusOK, "js_test", "JS Test", map[string]any{
		"State": map[string]any{"ready": true},
	}, nil, nil)
	rendered := viewRec.Body.String()
	if !strings.Contains(rendered, `<script type="importmap" nonce="n1">`) ||
		!strings.Contains(rendered, `integrity="`+wantSRI+`"`) ||
		!strings.Contains(rendered, `id="st1"`) {
		t.Fatalf("unexpected rendered template output:\n%s", rendered)
	}
}
