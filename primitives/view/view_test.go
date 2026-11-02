package view_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rawgo.local/primitives/view"
)

func TestViewEngineEscapingLayoutsFragmentsAndFingerprintedAssets(t *testing.T) {
	assets := view.NewAssetManager("/assets")
	eng := view.NewEngine(assets, nil)

	eng.SetLayout(`<!DOCTYPE html>
<html lang="en">
<head>
  <title>{{.Title}}</title>
  <link rel="stylesheet" href="{{asset "rawgo.css"}}">
</head>
<body>
  <main>{{template "content" .}}</main>
  <script src="{{asset "rawgo.js"}}" defer></script>
</body>
</html>`)

	eng.RegisterPartial("alert_badge", `<span class="badge">{{.}}</span>`)

	err := eng.RegisterPage("incidents/new", `
<form method="POST" action="/incidents">
  {{csrfField .CSRFToken}}
  {{methodField "POST"}}
  <div class="field">
    <label for="title">Incident Title</label>
    <input type="text" id="title" name="title" value="{{oldValue .Old "title" ""}}" {{ariaInvalid .Errors "title"}}>
    {{if hasError .Errors "title"}}
      <div class="error-msg server-error">{{fieldError .Errors "title"}}</div>
    {{end}}
  </div>
  {{block "summary_fragment" .}}
    <div id="summary">{{template "alert_badge" .Title}}</div>
  {{end}}
</form>`)
	if err != nil {
		t.Fatalf("RegisterPage: %v", err)
	}

	// 1. Full page render escapes XSS payloads in Title, CSRFToken, and Old input
	pd := view.PageData{
		Title:     `<script>alert("xss")</script>`,
		CSRFToken: `tok"><script>evil()</script>`,
		Errors:    map[string][]string{"title": {"Incident Title is required."}},
		Old:       map[string]string{"title": `"><img src=x onerror=alert(1)>`},
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/incidents/new", nil)
	if err := eng.Render(rec, req, http.StatusUnprocessableEntity, "incidents/new", pd); err != nil {
		t.Fatalf("Render: %v", err)
	}
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	if strings.Contains(body, `<script>alert("xss")</script>`) || strings.Contains(body, `<img src=x`) {
		t.Fatalf("XSS payload was not escaped in rendered HTML:\n%s", body)
	}
	if !strings.Contains(body, `aria-invalid="true"`) || !strings.Contains(body, "Incident Title is required.") {
		t.Errorf("missing error message or aria-invalid in body:\n%s", body)
	}

	// 2. Fragment render via X-RawGo-Fragment renders only the requested block
	fragReq := httptest.NewRequest(http.MethodGet, "/incidents/new", nil)
	fragReq.Header.Set("X-RawGo-Fragment", "summary_fragment")
	fragRec := httptest.NewRecorder()
	if err := eng.Render(fragRec, fragReq, http.StatusOK, "incidents/new", pd); err != nil {
		t.Fatalf("Render fragment: %v", err)
	}
	if strings.Contains(fragRec.Body.String(), "<!DOCTYPE html>") || !strings.Contains(fragRec.Body.String(), `<div id="summary">`) {
		t.Errorf("unexpected fragment output: %s", fragRec.Body.String())
	}

	// 3. Fingerprinted asset serving + ETag 304 + path traversal rejection
	cssPath := assets.Path("rawgo.css")
	if !strings.HasPrefix(cssPath, "/assets/rawgo.") || !strings.HasSuffix(cssPath, ".css") {
		t.Fatalf("unexpected fingerprinted css path: %s", cssPath)
	}
	cssRec := httptest.NewRecorder()
	assets.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, cssPath, nil))
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), ":user-invalid") {
		t.Fatalf("asset GET status=%d", cssRec.Code)
	}
	etag := cssRec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on asset response")
	}

	// Conditional GET with If-None-Match returns 304
	condReq := httptest.NewRequest(http.MethodGet, cssPath, nil)
	condReq.Header.Set("If-None-Match", etag)
	condRec := httptest.NewRecorder()
	assets.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Errorf("If-None-Match status = %d, want 304", condRec.Code)
	}

	// Path traversal on asset server is rejected
	travRec := httptest.NewRecorder()
	assets.ServeHTTP(travRec, httptest.NewRequest(http.MethodGet, "/assets/../go.mod", nil))
	if travRec.Code != http.StatusForbidden && travRec.Code != http.StatusNotFound {
		t.Errorf("traversal status = %d, want 403 or 404", travRec.Code)
	}

	// Built-in JS includes progressive fragment swap and View Transitions support
	jsPath := assets.Path("rawgo.js")
	jsRec := httptest.NewRecorder()
	assets.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, jsPath, nil))
	if jsRec.Code != http.StatusOK || !strings.Contains(jsRec.Body.String(), "startViewTransition") || !strings.Contains(jsRec.Body.String(), "data-raw-form") {
		t.Errorf("rawgo.js missing progressive fragment swap runtime")
	}
}

func TestReactiveIsomorphicStateImportMapAndModuleDirHandler(t *testing.T) {
	// 1. StateSerializer contract: escapes <, U+2028, U+2029 and strips prototype-pollution keys
	scriptHTML, err := view.ReactiveStateScript(
		map[string]any{
			"xss":       "</script><script>alert(1)</script>",
			"__proto__": "polluted",
		},
		map[string]any{
			"totalIncidents":    3,
			"criticalIncidents": 1,
		},
		[]view.HydrationBoundary{
			{
				ID:     "incident-table-island",
				Policy: "visible",
				Props:  map[string]any{"pageSize": 20},
			},
		},
		"rawgo-test-v1",
	)
	if err != nil {
		t.Fatalf("ReactiveStateScript: %v", err)
	}
	str := string(scriptHTML)
	if strings.Contains(str, "</script><script>") {
		t.Fatalf("ReactiveStateScript failed to escape </script>: %s", str)
	}
	if !strings.Contains(str, `id="__RAWNODE_STATE__"`) || !strings.Contains(str, `"totalIncidents":3`) || !strings.Contains(str, `"incident-table-island"`) {
		t.Errorf("unexpected ReactiveStateScript output: %s", str)
	}
	if strings.Contains(str, "__proto__") {
		t.Errorf("expected __proto__ key to be stripped: %s", str)
	}

	// 2. ImportMap & CSP SHA-256 hash
	im := string(view.ReactiveImportMap("/reactive"))
	if !strings.Contains(im, `"@rawgo/reactive":"/reactive/index.js"`) || !strings.Contains(im, `"@rawgo/reactive/reactivity":"/reactive/libs/reactivity.js"`) {
		t.Errorf("unexpected importmap: %s", im)
	}
	cspHash := view.ReactiveImportMapCSPHash("/reactive")
	if !strings.HasPrefix(cspHash, "'sha256-") {
		t.Errorf("unexpected CSP hash: %s", cspHash)
	}

	// 3. NewModuleDirHandler serves .js with ETag/304 and blocks path traversal & hidden files
	modDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(modDir, "index.js"), []byte("export const version = '2.1.0';\n"), 0o600)
	_ = os.WriteFile(filepath.Join(modDir, ".secret.js"), []byte("secret"), 0o600)

	h := view.NewModuleDirHandler(modDir, "/reactive")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/reactive/index.js", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("GET /reactive/index.js status=%d content-type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Conditional ETag 304
	condReq := httptest.NewRequest(http.MethodGet, "/reactive/index.js", nil)
	condReq.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	condRec := httptest.NewRecorder()
	h.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Errorf("expected 304 Not Modified, got %d", condRec.Code)
	}

	// Traversal & dotfile blocked with 403
	for _, bad := range []string{"/reactive/../index.js", "/reactive/.secret.js"} {
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, bad, nil))
		if badRec.Code != http.StatusForbidden {
			t.Errorf("GET %s status=%d, want 403", bad, badRec.Code)
		}
	}
}
