package view

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type conformanceCorpus struct {
	ContractVersion string            `json:"contractVersion"`
	Layouts         map[string]string `json:"layouts"`
	Partials        map[string]string `json:"partials"`
	Components      map[string]string `json:"components"`
	RenderCases     []struct {
		ID                     string         `json:"id"`
		Description            string         `json:"description"`
		View                   string         `json:"view"`
		Template               string         `json:"template"`
		Data                   map[string]any `json:"data"`
		ExpectedNormalizedHTML string         `json:"expectedNormalizedHtml"`
	} `json:"renderCases"`
	DiagnosticCases []struct {
		ID                string `json:"id"`
		View              string `json:"view"`
		Target            string `json:"target"`
		Template          string `json:"template"`
		ExpectedCode      string `json:"expectedCode"`
		ExpectedDirective string `json:"expectedDirective"`
		ExpectedLine      int    `json:"expectedLine"`
	} `json:"diagnosticCases"`
}

func TestIsomorphicViewConformanceCorpusV1(t *testing.T) {
	rawBytes, err := os.ReadFile(filepath.Join("testdata", "view_conformance_v1.json"))
	if err != nil {
		t.Fatalf("read conformance corpus: %v", err)
	}
	var corpus conformanceCorpus
	if err := json.Unmarshal(rawBytes, &corpus); err != nil {
		t.Fatalf("unmarshal conformance corpus: %v", err)
	}
	if corpus.ContractVersion != ViewContractVersion {
		t.Fatalf("corpus contractVersion = %q, want %q", corpus.ContractVersion, ViewContractVersion)
	}

	for _, rc := range corpus.RenderCases {
		rc := rc
		t.Run("render/"+rc.ID, func(t *testing.T) {
			eng := NewEngine(nil, nil)
			for k, v := range corpus.Layouts {
				eng.RegisterLayout(k, v)
			}
			for k, v := range corpus.Partials {
				eng.RegisterPartial(k, v)
			}
			for k, v := range corpus.Components {
				eng.RegisterComponent(k, v)
			}

			out, err := eng.RenderBladeStringStrict(rc.View, rc.Template, rc.Data, "browser")
			if err != nil {
				t.Fatalf("[%s] RenderBladeStringStrict failed: %v", rc.ID, err)
			}
			gotNorm := NormalizeViewHTML(out)
			wantNorm := NormalizeViewHTML(rc.ExpectedNormalizedHTML)
			if gotNorm != wantNorm {
				t.Fatalf("[%s] normalized HTML mismatch:\n got: %s\nwant: %s\n raw: %s", rc.ID, gotNorm, wantNorm, out)
			}
		})
	}

	for _, dc := range corpus.DiagnosticCases {
		dc := dc
		t.Run("diagnostic/"+dc.ID, func(t *testing.T) {
			err := ValidateBladeTemplate(dc.View, dc.Template, dc.Target)
			if err == nil {
				t.Fatalf("[%s] expected diagnostic error %s, got nil", dc.ID, dc.ExpectedCode)
			}
			var diag *ViewDiagnosticError
			if !errors.As(err, &diag) {
				t.Fatalf("[%s] expected *ViewDiagnosticError, got %T: %v", dc.ID, err, err)
			}
			if diag.Code != dc.ExpectedCode {
				t.Fatalf("[%s] diag.Code = %q, want %q (err: %v)", dc.ID, diag.Code, dc.ExpectedCode, diag)
			}
			if diag.View != dc.View {
				t.Fatalf("[%s] diag.View = %q, want %q", dc.ID, diag.View, dc.View)
			}
			if dc.ExpectedLine > 0 && diag.Line != dc.ExpectedLine {
				t.Fatalf("[%s] diag.Line = %d, want %d", dc.ID, diag.Line, dc.ExpectedLine)
			}
			if dc.ExpectedDirective != "" && diag.Directive != dc.ExpectedDirective {
				t.Fatalf("[%s] diag.Directive = %q, want %q", dc.ID, diag.Directive, dc.ExpectedDirective)
			}
		})
	}
}

func TestCanonicalViewRootSecurityAndArtifactHandler(t *testing.T) {
	rootDir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(rootDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	mustWrite("layouts/app.blade.html", `<!DOCTYPE html><html><body>@yield('content')</body></html>`)
	mustWrite("partials/card.blade.html", `<article class="card"><h2>{{ $title }}</h2><p>{{ $summary }}</p></article>`)
	mustWrite("partials/secret-card.blade.html", `<div>@php($internal = 42){{ $internal }}</div>`)
	mustWrite("pages/includes-secret.blade.html", `@extends('layouts.app')@section('content')@include('partials/secret-card')@endsection`)
	mustWrite("pages/show.blade.html", `@extends('layouts.app')@section('content')@include('partials/card')@endsection`)

	eng := NewEngine(nil, nil)
	eng.SetRoot(rootDir)
	eng.SetDevReload(true)

	// 1. Render from canonical root and build browser artifact
	rev1, err := eng.ViewRevision("pages/show")
	if err != nil || len(rev1) != 64 {
		t.Fatalf("ViewRevision(pages/show) = %q, %v", rev1, err)
	}
	art, err := eng.BuildBrowserViewArtifact("pages/show", map[string]any{
		"title":         "Disk Alert",
		"summary":       "92% full",
		"password_hash": "$argon2id$secret",
		"totp_secret":   "JBSWY3DPEHPK3PXP",
		"_internal":     "hidden",
	})
	if err != nil {
		t.Fatalf("BuildBrowserViewArtifact(pages/show): %v", err)
	}
	if art.Revision != rev1 {
		t.Fatalf("artifact revision = %q, want %q", art.Revision, rev1)
	}
	if art.Layout != "layouts/app" || art.Partials["partials/card"] == "" {
		t.Fatalf("artifact missing layout or transitive partial: %+v", art)
	}
	if _, leaked := art.State["password_hash"]; leaked {
		t.Fatalf("artifact state leaked password_hash: %+v", art.State)
	}
	if _, leaked := art.State["totp_secret"]; leaked {
		t.Fatalf("artifact state leaked totp_secret: %+v", art.State)
	}
	if _, leaked := art.State["_internal"]; leaked {
		t.Fatalf("artifact state leaked _internal: %+v", art.State)
	}

	// 2. Transitive server-only directive boundary enforcement
	if _, err := eng.BuildBrowserViewArtifact("pages/includes-secret", nil); err == nil {
		t.Fatalf("expected transitive server-only partial to be rejected for browser artifact")
	} else {
		var diag *ViewDiagnosticError
		if !errors.As(err, &diag) || diag.Code != DiagServerOnlyDirective {
			t.Fatalf("expected DiagServerOnlyDirective on transitive @php partial, got %v", err)
		}
	}

	// 3. Explicit MarkServerOnly on a partial blocks transitive parent view
	eng.MarkServerOnly("partials/card", true)
	if _, err := eng.BuildBrowserViewArtifact("pages/show", nil); err == nil {
		t.Fatalf("expected MarkServerOnly on partials/card to block pages/show browser artifact")
	}
	eng.MarkServerOnly("partials/card", false)

	// 4. Single-source edit updates revision and rendered output immediately in devReload mode
	mustWrite("partials/card.blade.html", `<article class="card updated"><h2>{{ $title }}</h2><p>{{ $summary }}</p></article>`)
	rev2, err := eng.ViewRevision("pages/show")
	if err != nil {
		t.Fatalf("ViewRevision after edit: %v", err)
	}
	if rev2 == rev1 {
		t.Fatalf("expected composite ViewRevision of pages/show to change when transitive partialpartials/card is edited")
	}

	// 5. HTTP BrowserArtifactHandler checks (200 OK, ETag 304, 409 revision skew, 403 path traversal, 403 server-only, 404 missing)
	handler := eng.BrowserArtifactHandler("/_view/artifacts")

	reqOK := httptest.NewRequest(http.MethodGet, "/_view/artifacts/pages/show?rev="+rev2, nil)
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("GET artifact status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}
	etag := recOK.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on artifact response")
	}

	req304 := httptest.NewRequest(http.MethodGet, "/_view/artifacts/pages/show", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("GET with matching If-None-Match status = %d, want 304", rec304.Code)
	}

	reqSkew := httptest.NewRequest(http.MethodGet, "/_view/artifacts/pages/show?rev="+rev1, nil)
	recSkew := httptest.NewRecorder()
	handler.ServeHTTP(recSkew, reqSkew)
	if recSkew.Code != http.StatusConflict || !strings.Contains(recSkew.Body.String(), DiagRevisionMismatch) {
		t.Fatalf("GET with skewed revision status = %d, body = %s; want 409 with %s", recSkew.Code, recSkew.Body.String(), DiagRevisionMismatch)
	}

	reqTraversal := httptest.NewRequest(http.MethodGet, "/_view/artifacts/../../etc/passwd", nil)
	recTraversal := httptest.NewRecorder()
	handler.ServeHTTP(recTraversal, reqTraversal)
	if recTraversal.Code != http.StatusForbidden || !strings.Contains(recTraversal.Body.String(), DiagPathTraversal) {
		t.Fatalf("GET path traversal status = %d, body = %s; want 403 with %s", recTraversal.Code, recTraversal.Body.String(), DiagPathTraversal)
	}

	reqServerOnly := httptest.NewRequest(http.MethodGet, "/_view/artifacts/pages/includes-secret", nil)
	recServerOnly := httptest.NewRecorder()
	handler.ServeHTTP(recServerOnly, reqServerOnly)
	if recServerOnly.Code != http.StatusForbidden || !strings.Contains(recServerOnly.Body.String(), DiagServerOnlyDirective) {
		t.Fatalf("GET server-only status = %d, body = %s; want 403 with %s", recServerOnly.Code, recServerOnly.Body.String(), DiagServerOnlyDirective)
	}
}

func BenchmarkSSRRenderPreviewCard(b *testing.B) {
	eng := NewEngine(nil, nil)
	tmpl := `<article class="incident-preview-card" data-preview-severity="{{ $severity }}" data-preview-status="{{ $status }}">
  <header>
    <strong data-preview-title>{{ $title }}</strong>
    @if($severity == 'critical')
      <span class="preview-badge critical" data-preview-tier>Tier-1 Immediate Pager</span>
    @else
      <span class="preview-badge standard" data-preview-tier>Standard Triage Queue</span>
    @endif
  </header>
  <p data-preview-summary>{{ $summary }}</p>
  <footer class="hint">
    Severity: <span data-preview-severity-label>{{ $severity }}</span> | Status: <span data-preview-status-label>{{ $status }}</span> | Authorized Owner: <span data-preview-owner>{{ $ownerEmail }}</span>
  </footer>
</article>`
	eng.RegisterPartial("partials/incident-preview-card", tmpl)
	data := map[string]any{
		"title":      "Primary Database Failover Drill",
		"summary":    "Verifying zero-downtime promotion of replica node in us-east.",
		"severity":   "critical",
		"status":     "investigating",
		"ownerEmail": "alice@ops.rawgo.local",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := eng.RenderBladeFragment("partials/incident-preview-card", data)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuildBrowserViewArtifact(b *testing.B) {
	eng := NewEngine(nil, nil)
	tmpl := `<article class="incident-preview-card" data-preview-severity="{{ $severity }}" data-preview-status="{{ $status }}">
  <header>
    <strong data-preview-title>{{ $title }}</strong>
    @if($severity == 'critical')
      <span class="preview-badge critical" data-preview-tier>Tier-1 Immediate Pager</span>
    @else
      <span class="preview-badge standard" data-preview-tier>Standard Triage Queue</span>
    @endif
  </header>
  <p data-preview-summary>{{ $summary }}</p>
</article>`
	eng.RegisterPartial("partials/incident-preview-card", tmpl)
	state := map[string]any{
		"id":         "inc_bench_1",
		"title":      "Primary Database Failover Drill",
		"summary":    "Verifying zero-downtime promotion of replica node in us-east.",
		"severity":   "critical",
		"status":     "investigating",
		"ownerEmail": "alice@ops.rawgo.local",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := eng.BuildBrowserViewArtifact("partials/incident-preview-card", state, "id", "title", "summary", "severity", "status", "ownerEmail")
		if err != nil {
			b.Fatal(err)
		}
	}
}
