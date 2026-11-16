package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV4MultilingualContentPrivacyAnalyticsAndEditorialCoPilot(t *testing.T) {
	panel, err := admin.New(admin.Config{
		BrandTitle: "RawGo V4 Studio",
		SiteURL:    "https://press.rawgo.example",
		CSRFSecret: []byte("v4-test-secret-hmac-key-2026-rawgo"),
		Locales: []admin.LocaleSpec{
			{Code: "en", Label: "English", IsDefault: true},
			{Code: "es", Label: "Español"},
			{Code: "fr", Label: "Français"},
		},
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Admin") == "1" {
				return &admin.Principal{ID: "op_v4", Name: "V4 Editor", TenantID: "t_v4", IsSuperAdmin: true}, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	ctx := context.Background()
	op := &admin.Principal{ID: "op_v4", TenantID: "t_v4", IsSuperAdmin: true}
	csrf := panel.IssueCSRFToken(op)

	// 1. Create canonical English post + Spanish translation + publish
	post, err := panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "Distributed Systems Without Dependencies",
		Slug:    "distributed-systems",
		Excerpt: "How RawGo composes Raft, SQLite, and CRDTs.",
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Consensus & Storage"},
			{Type: "paragraph", Text: "Linearizable Raft replication and pure-Go SQLite WAL power multi-node clusters."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent en: %v", err)
	}
	if _, err := panel.SaveContentTranslation(ctx, op, "post", post.ID, "es", admin.ContentInput{
		Title:   "Sistemas Distribuidos Sin Dependencias",
		Slug:    "sistemas-distribuidos",
		Excerpt: "Cómo RawGo compone Raft, SQLite y CRDTs.",
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Consenso y Almacenamiento"},
			{Type: "paragraph", Text: "La replicación linealizable de Raft impulsa clústeres multinodo."},
		},
	}); err != nil {
		t.Fatalf("SaveContentTranslation es: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, op, "post", post.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("TransitionContent published: %v", err)
	}

	// Verify Headless Delivery API serves localized Spanish payload when ?locale=es is requested!
	dlvTok, _ := panel.IssueDeliveryToken(op, "web-i18n", []string{"post"}, time.Hour)
	esReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post?locale=es", nil)
	esReq.Header.Set("Authorization", "Bearer "+dlvTok)
	esRec := httptest.NewRecorder()
	panel.ServeHTTP(esRec, esReq)
	if esRec.Code != http.StatusOK || !strings.Contains(esRec.Body.String(), "Sistemas Distribuidos Sin Dependencias") {
		t.Fatalf("expected localized Spanish content from delivery API, got %d: %s", esRec.Code, esRec.Body.String())
	}

	// Verify Static Site Exporter emits hreflang links AND /es/posts/sistemas-distribuidos/index.html!
	outDir := t.TempDir()
	if _, err := panel.ExportStaticSite(ctx, op, admin.StaticExportOptions{
		SiteURL:   "https://press.rawgo.example",
		OutputDir: outDir,
	}); err != nil {
		t.Fatalf("ExportStaticSite: %v", err)
	}
	enHTML, err := os.ReadFile(filepath.Join(outDir, "posts", "distributed-systems", "index.html"))
	if err != nil || !strings.Contains(string(enHTML), `hreflang="es"`) {
		t.Fatalf("expected hreflang=es tag in canonical English static HTML: err=%v html=%s", err, string(enHTML))
	}
	esHTML, err := os.ReadFile(filepath.Join(outDir, "es", "posts", "sistemas-distribuidos", "index.html"))
	if err != nil || !strings.Contains(string(esHTML), "Consenso y Almacenamiento") {
		t.Fatalf("expected localized Spanish static HTML page: err=%v html=%s", err, string(esHTML))
	}

	// 2. Zero-Cookie Privacy-First Analytics Beacon (/admin/beacon) & Report (/admin/analytics)
	for i := 0; i < 2; i++ {
		bReq := httptest.NewRequest(http.MethodPost, "/admin/beacon", strings.NewReader(`{"tenant_id":"t_v4","content_id":"`+post.ID+`","path":"/posts/distributed-systems","event":"view","read_seconds":60}`))
		bReq.RemoteAddr = "198.51.100.42:54321"
		bReq.Header.Set("User-Agent", "TestReader/1.0")
		bRec := httptest.NewRecorder()
		panel.ServeHTTP(bRec, bReq)
		if bRec.Code != http.StatusNoContent {
			t.Fatalf("POST /admin/beacon view failed: %d", bRec.Code)
		}
	}
	compReq := httptest.NewRequest(http.MethodPost, "/admin/beacon", strings.NewReader(`{"tenant_id":"t_v4","content_id":"`+post.ID+`","path":"/posts/distributed-systems","event":"complete","read_seconds":95}`))
	compReq.RemoteAddr = "198.51.100.42:54321"
	compRec := httptest.NewRecorder()
	panel.ServeHTTP(compRec, compReq)
	if compRec.Code != http.StatusNoContent {
		t.Fatalf("POST /admin/beacon complete failed: %d", compRec.Code)
	}

	rep := panel.AnalyticsReport("t_v4")
	// 2 views from identical visitor on same UTC day -> Views=2, UniqueVisitors=1, ReadCompletions=1 (50% completion rate)
	if rep.TotalViews != 2 || rep.TotalUniqueVisitors != 1 || rep.TotalReadCompletions != 1 {
		t.Fatalf("unexpected privacy analytics report: %+v", rep)
	}

	analyticsHTMLReq := httptest.NewRequest(http.MethodGet, "/admin/analytics", nil)
	analyticsHTMLReq.Header.Set("X-Admin", "1")
	analyticsHTMLRec := httptest.NewRecorder()
	panel.ServeHTTP(analyticsHTMLRec, analyticsHTMLReq)
	if analyticsHTMLRec.Code != http.StatusOK || !strings.Contains(analyticsHTMLRec.Body.String(), "50.0% completion rate") {
		t.Fatalf("GET /admin/analytics failed (%d): %s", analyticsHTMLRec.Code, analyticsHTMLRec.Body.String())
	}

	// 3. Editorial Co-Pilot API (/admin/api/ai/assist)
	aiBody := `{"task":"seo_meta","title":"Zero-Dependency Go Architecture","blocks":[{"type":"paragraph","text":"RawGo delivers a full-stack ecosystem of 301 independent primitives with zero external dependencies."}]}`
	aiReq := httptest.NewRequest(http.MethodPost, "/admin/api/ai/assist", strings.NewReader(aiBody))
	aiReq.Header.Set("X-Admin", "1")
	aiReq.Header.Set("X-CSRF-Token", csrf)
	aiRec := httptest.NewRecorder()
	panel.ServeHTTP(aiRec, aiReq)
	if aiRec.Code != http.StatusOK {
		t.Fatalf("POST /admin/api/ai/assist failed (%d): %s", aiRec.Code, aiRec.Body.String())
	}
	var aiRes admin.AssistResponse
	_ = json.Unmarshal(aiRec.Body.Bytes(), &aiRes)
	if aiRes.SuggestedSlug != "zero-dependency-go-architecture" || len(aiRes.SuggestedTags) == 0 {
		t.Fatalf("unexpected Editorial Co-Pilot response: %+v", aiRes)
	}
}
