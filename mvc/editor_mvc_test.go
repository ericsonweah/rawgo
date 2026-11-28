package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/editor"
)

func TestMVCEditorIntegration(t *testing.T) {
	tmpDir := t.TempDir()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGo Editor MVC Test",
		"APP_ENV":    "testing",
		"APP_SECRET": "0123456789abcdef0123456789abcdef",
		"DATA_DIR":   tmpDir,
	}))
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.EditorServer == nil || app.EditorStore == nil || app.EditorRegistry == nil {
		t.Fatalf("expected EditorServer, EditorStore, and EditorRegistry to be initialized on mvc.App")
	}

	// Verify "editor" is listed in IntegratedPrimitives()
	found := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "editor" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/editor" && p.Version == "v0.1.1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/editor v0.1.0 in IntegratedPrimitives()")
	}

	// 1. Test reusable MVC operation editor.document.save & editor.document.load
	ctx := context.Background()
	saveResAny, err := app.ExecuteOperation(ctx, "editor.document.save", map[string]any{
		"id":            "mvc-spec",
		"title":         "MVC Spec",
		"mode":          "markdown",
		"language":      "markdown",
		"content":       "# MVC Editor\n\nIntegrated with **zero** third-party dependencies.",
		"base_revision": 0,
		"actor_id":      "mvc-test",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(editor.document.save) failed: %v", err)
	}
	saveRes := saveResAny.(editor.SaveResult)
	if saveRes.Document.Revision != 1 {
		t.Fatalf("expected revision 1, got %d", saveRes.Document.Revision)
	}

	// 2. Test HTTP endpoints mounted on app.Router (/api/editor/...)
	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	// Asset endpoint
	jsResp, err := http.Get(ts.URL + "/api/editor/assets/rawgo-editor.js")
	if err != nil {
		t.Fatalf("GET /api/editor/assets/rawgo-editor.js failed: %v", err)
	}
	_ = jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK {
		t.Fatalf("JS asset status = %d, want 200", jsResp.StatusCode)
	}

	// Document GET endpoint
	getResp, err := http.Get(ts.URL + "/api/editor/documents/mvc-spec")
	if err != nil {
		t.Fatalf("GET /api/editor/documents/mvc-spec failed: %v", err)
	}
	defer getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("document GET status = %d, want 200", getResp.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(getResp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode document response failed: %v", err)
	}
	previewHTML, _ := payload["previewHtml"].(string)
	if !strings.Contains(previewHTML, "<strong>zero</strong>") {
		t.Fatalf("expected rendered Markdown preview HTML from MVC endpoint, got %q", previewHTML)
	}

	// Document PUT endpoint via X-Requested-With header
	putBody, _ := json.Marshal(editor.SaveRequest{
		Mode:          editor.ModeMarkdown,
		Content:       "# MVC Editor v2\n",
		BaseRevision:  1,
		ClientSaveSeq: 42,
	})
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/editor/documents/mvc-spec", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	requesttest.AddCSRF(t, app.CSRF, putReq)
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT /api/editor/documents/mvc-spec failed: %v", err)
	}
	defer putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200", putResp.StatusCode)
	}

	// 3. Test RenderEditorWidget helper
	widget := app.RenderEditorWidget(editor.TextareaWidgetConfig{
		ID:         "post-body",
		Name:       "body",
		DocumentID: "mvc-spec",
		Mode:       editor.ModeMarkdown,
	})
	if !strings.Contains(widget, `data-endpoint="/api/editor/documents/mvc-spec"`) {
		t.Fatalf("expected MVC endpoint in RenderEditorWidget output: %s", widget)
	}
}
