package js

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestIIFEBundleSynchronized(t *testing.T) {
	expected, err := BuildIIFEBundle()
	if err != nil {
		t.Fatalf("BuildIIFEBundle failed: %v", err)
	}
	if os.Getenv("UPDATE_IIFE") == "1" {
		if err := os.WriteFile("assets/rawgo-js.iife.js", expected, 0o644); err != nil {
			t.Fatalf("failed writing assets/rawgo-js.iife.js: %v", err)
		}
	}
	actual, err := os.ReadFile("assets/rawgo-js.iife.js")
	if err != nil {
		t.Fatalf("failed reading assets/rawgo-js.iife.js: %v", err)
	}
	if !bytes.Equal(actual, expected) {
		t.Fatalf("assets/rawgo-js.iife.js is out of sync with .mjs sources (run with UPDATE_IIFE=1 to regenerate)")
	}
}

func TestAssetCatalogAndSRI(t *testing.T) {
	names := AssetNames()
	if len(names) != 7 {
		t.Fatalf("expected 7 canonical assets, got %d: %v", len(names), names)
	}
	for _, name := range names {
		raw, info, err := GetAsset(name)
		if err != nil {
			t.Fatalf("GetAsset(%q) failed: %v", name, err)
		}
		if len(raw) == 0 || info.Size != len(raw) {
			t.Fatalf("asset %q size mismatch: len=%d info.Size=%d", name, len(raw), info.Size)
		}
		sum := sha256.Sum256(raw)
		wantSRI := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
		if info.SRI != wantSRI {
			t.Fatalf("asset %q SRI mismatch: got %q, want %q", name, info.SRI, wantSRI)
		}

		// Lookup by fingerprinted filename must return identical payload
		byPrint, printInfo, err := GetAsset(info.FingerprintedName)
		if err != nil {
			t.Fatalf("GetAsset(fingerprinted %q) failed: %v", info.FingerprintedName, err)
		}
		if !bytes.Equal(raw, byPrint) || printInfo.SHA256Hex != info.SHA256Hex {
			t.Fatalf("fingerprinted lookup mismatch for %q", name)
		}

		// Report sizes for audit evidence
		t.Logf("Asset %-18s size=%6d bytes  fingerprinted=%s  sri=%s", name, info.Size, info.FingerprintedName, info.SRI)
	}
}

func TestImportMapAndScriptTagHTML(t *testing.T) {
	htmlSnippet, cspHash, err := ImportMapHTML("/_js", "nonce-abc")
	if err != nil {
		t.Fatalf("ImportMapHTML failed: %v", err)
	}
	str := string(htmlSnippet)
	if !strings.Contains(str, `<script type="importmap" nonce="nonce-abc">`) {
		t.Fatalf("unexpected importmap tag: %s", str)
	}
	if !strings.Contains(str, `"rawgo-js"`) || !strings.Contains(str, `"rawgo-js/reactivity"`) {
		t.Fatalf("importmap missing expected specifiers: %s", str)
	}
	if !strings.HasPrefix(cspHash, "'sha256-") || !strings.HasSuffix(cspHash, "'") {
		t.Fatalf("unexpected CSP hash format: %s", cspHash)
	}

	scriptTag, err := ScriptTagHTML("/_js", "rawgo-js.mjs", "nonce-abc")
	if err != nil {
		t.Fatalf("ScriptTagHTML failed: %v", err)
	}
	if !strings.Contains(string(scriptTag), `type="module"`) || !strings.Contains(string(scriptTag), `integrity="sha256-`) {
		t.Fatalf("unexpected module script tag: %s", scriptTag)
	}

	iifeTag, err := ScriptTagHTML("/_js", "rawgo-js.iife.js", "")
	if err != nil {
		t.Fatalf("ScriptTagHTML(iife) failed: %v", err)
	}
	if !strings.Contains(string(iifeTag), `<script defer src="/_js/rawgo-js.`) {
		t.Fatalf("unexpected iife script tag: %s", iifeTag)
	}
}

func TestAssetHandlerCachingAndSecurity(t *testing.T) {
	handler := NewAssetHandler("/_js")
	manifest, err := Manifest("/_js")
	if err != nil {
		t.Fatalf("Manifest failed: %v", err)
	}
	mainInfo := manifest["rawgo-js.mjs"]

	// 1. Canonical URL request -> 200 OK + must-revalidate Cache-Control
	req1 := httptest.NewRequest(http.MethodGet, "/_js/rawgo-js.mjs", nil)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec1.Code)
	}
	if ct := rec1.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if nosniff := rec1.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff, got %q", nosniff)
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag header")
	}

	// 2. Conditional If-None-Match -> 304 Not Modified
	req304 := httptest.NewRequest(http.MethodGet, "/_js/rawgo-js.mjs", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Fatalf("expected empty 304 body, got %d bytes", rec304.Body.Len())
	}

	// 3. Fingerprinted URL request -> immutable Cache-Control
	reqImm := httptest.NewRequest(http.MethodGet, mainInfo.FingerprintedURL, nil)
	recImm := httptest.NewRecorder()
	handler.ServeHTTP(recImm, reqImm)
	if recImm.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for fingerprinted URL %s, got %d", mainInfo.FingerprintedURL, recImm.Code)
	}
	if cc := recImm.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control, got %q", cc)
	}

	// 4. Reject POST -> 405 Method Not Allowed
	reqPost := httptest.NewRequest(http.MethodPost, "/_js/rawgo-js.mjs", nil)
	recPost := httptest.NewRecorder()
	handler.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", recPost.Code)
	}

	// 5. Reject path traversal -> 404 Not Found
	for _, badPath := range []string{"/_js/../go.mod", "/_js/..%2fgo.mod", "/_js/sub/file.mjs"} {
		reqBad := httptest.NewRequest(http.MethodGet, badPath, nil)
		recBad := httptest.NewRecorder()
		handler.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %q, got %d", badPath, recBad.Code)
		}
	}
}

func TestSerializeStateAndXSSProtection(t *testing.T) {
	state := map[string]any{
		"count":   42,
		"evilTag": "</script><script>alert('xss')</script>",
	}
	serialized, err := SerializeState(state)
	if err != nil {
		t.Fatalf("SerializeState failed: %v", err)
	}
	if strings.Contains(serialized, "</script>") || strings.Contains(serialized, "<script>") {
		t.Fatalf("SerializeState failed to escape script tags: %s", serialized)
	}

	scriptHTML, err := StateScriptHTML("app-state", state)
	if err != nil {
		t.Fatalf("StateScriptHTML failed: %v", err)
	}
	if !strings.Contains(string(scriptHTML), `<script type="application/json" data-rg-state id="app-state">`) {
		t.Fatalf("unexpected StateScriptHTML output: %s", scriptHTML)
	}

	// Prototype-pollution keys must be rejected
	for _, forbidden := range []string{"__proto__", "constructor", "prototype"} {
		bad := map[string]any{
			"nested": map[string]any{
				forbidden: "polluted",
			},
		}
		if _, err := SerializeState(bad); !errors.Is(err, ErrForbiddenStateKey) {
			t.Fatalf("expected ErrForbiddenStateKey for key %q, got %v", forbidden, err)
		}
	}

	// Size limit check
	large := map[string]any{"blob": strings.Repeat("a", 2048)}
	if _, err := SerializeStateWithLimit(large, 512); !errors.Is(err, ErrStateTooLarge) {
		t.Fatalf("expected ErrStateTooLarge, got %v", err)
	}
}

func TestWriteValidationErrorsAndReloadHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	err := WriteValidationErrors(rec, http.StatusUnprocessableEntity, "Invalid form submission", map[string][]string{
		"email":     {"Email is required"},
		"__proto__": {"Should be stripped"},
	})
	if err != nil {
		t.Fatalf("WriteValidationErrors failed: %v", err)
	}
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	var decoded ValidationPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("failed decoding validation payload: %v", err)
	}
	if decoded.Message != "Invalid form submission" || len(decoded.Errors["email"]) != 1 {
		t.Fatalf("unexpected decoded payload: %+v", decoded)
	}
	if _, exists := decoded.Errors["__proto__"]; exists {
		t.Fatal("__proto__ key was not stripped from validation errors")
	}

	recReload := httptest.NewRecorder()
	TriggerFullPageReload(recReload, "/login")
	if recReload.Header().Get("X-RawGo-JS-Reload") != "true" || recReload.Header().Get("X-RawGo-JS-Location") != "/login" {
		t.Fatalf("unexpected reload headers: %+v", recReload.Header())
	}
}
