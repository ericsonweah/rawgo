package admin_test

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV3HeadlessDeliveryFeedsSEORelationalFormsWebhooksAndStaticExport(t *testing.T) {
	// Capture outbound signed webhooks
	var whMu sync.Mutex
	type capturedHook struct {
		event string
		ts    string
		sig   string
		body  []byte
	}
	var receivedHooks []capturedHook
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		whMu.Lock()
		receivedHooks = append(receivedHooks, capturedHook{
			event: r.Header.Get("X-RawGo-Webhook-Event"),
			ts:    r.Header.Get("X-RawGo-Webhook-Timestamp"),
			sig:   r.Header.Get("X-RawGo-Webhook-Signature"),
			body:  raw,
		})
		whMu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer hookSrv.Close()

	// Verify default SSRF guard blocks loopback URLs when AllowLocalWebhooks is false
	if err := admin.ValidateWebhookTargetURL(hookSrv.URL, false); err == nil {
		t.Fatalf("expected SSRF policy to reject loopback webhook URL when AllowLocalWebhooks=false")
	}

	repl := &memClusterReplicator{}
	panel, err := admin.New(admin.Config{
		BrandTitle:         "RawGo V3 Studio",
		SiteURL:            "https://studio.rawgo.example",
		CSRFSecret:         []byte("v3-test-secret-hmac-key-2026-rawgo"),
		ClusterReplicator:  repl,
		AllowLocalWebhooks: true,
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Admin") == "1" {
				return &admin.Principal{ID: "op_v3", Name: "V3 Chief", TenantID: "t_v3", IsSuperAdmin: true}, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	ctx := context.Background()
	op := &admin.Principal{ID: "op_v3", TenantID: "t_v3", IsSuperAdmin: true}
	csrf := panel.IssueCSRFToken(op)

	// --- Track 2A: Relational BelongsTo & HasMany ---
	if err := panel.RegisterResource(admin.ResourceSpec{
		Slug:         "accounts",
		Title:        "Enterprise Accounts",
		TenantScoped: true,
		Fields: []admin.FieldSpec{
			{Name: "company", Label: "Company Name", Type: admin.FieldText, Required: true},
		},
		HasMany: []admin.HasManySpec{
			{Resource: "environments", ForeignKey: "account_id", Title: "Provisioned Environments"},
		},
	}); err != nil {
		t.Fatalf("RegisterResource accounts: %v", err)
	}
	if err := panel.RegisterResource(admin.ResourceSpec{
		Slug:         "environments",
		Title:        "Cloud Environments",
		TenantScoped: true,
		Fields: []admin.FieldSpec{
			{
				Name:     "account_id",
				Label:    "Account",
				Type:     admin.FieldText,
				Required: true,
				BelongsTo: &admin.BelongsToSpec{
					Resource:      "accounts",
					DisplayField:  "company",
					EnforceExists: true,
				},
			},
			{Name: "region", Label: "Region", Type: admin.FieldText, Required: true},
		},
	}); err != nil {
		t.Fatalf("RegisterResource environments: %v", err)
	}

	// Foreign key to missing account must fail validation
	if _, err := panel.CreateRecord(ctx, op, "environments", map[string]any{
		"account_id": "acc_nonexistent",
		"region":     "us-east-1",
	}); err == nil {
		t.Fatalf("expected BelongsTo EnforceExists validation error for missing account")
	}

	acc, err := panel.CreateRecord(ctx, op, "accounts", map[string]any{"company": "Stark Orbital"})
	if err != nil {
		t.Fatalf("CreateRecord accounts: %v", err)
	}
	accID := acc["id"].(string)
	if _, err := panel.CreateRecord(ctx, op, "environments", map[string]any{
		"account_id": accID,
		"region":     "eu-west-1",
	}); err != nil {
		t.Fatalf("CreateRecord environments: %v", err)
	}

	accDetailReq := httptest.NewRequest(http.MethodGet, "/admin/resources/accounts/"+accID, nil)
	accDetailReq.Header.Set("X-Admin", "1")
	accDetailRec := httptest.NewRecorder()
	panel.ServeHTTP(accDetailRec, accDetailReq)
	if accDetailRec.Code != http.StatusOK ||
		!strings.Contains(accDetailRec.Body.String(), "Provisioned Environments (1)") ||
		!strings.Contains(accDetailRec.Body.String(), "eu-west-1") {
		t.Fatalf("expected inline HasMany sub-table on account detail page, got %d: %s", accDetailRec.Code, accDetailRec.Body.String())
	}

	// --- Track 3A: Register Signed Outbound Webhook ---
	whSecret := "whsec_v3_verify_hmac"
	_, err = panel.RegisterWebhook(ctx, op, admin.WebhookEndpoint{
		Name:      "Edge Sync",
		TargetURL: hookSrv.URL + "/events",
		Secret:    whSecret,
		Events:    []string{"cms.published", "form.submitted"},
		Active:    true,
	})
	if err != nil {
		t.Fatalf("RegisterWebhook: %v", err)
	}

	// --- Track 1: Headless Delivery Tokens, Feeds, Sitemap & SEO ---
	pubPost, err := panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title:   "Zero-Dependency Headless & Static Publishing",
		Slug:    "headless-static-v3",
		Excerpt: "RSS 2.0, Atom 1.0, JSON Feed 1.1, Sitemaps, and tar.gz static exports.",
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Universal Delivery"},
			{Type: "paragraph", Text: "Serve dynamic APIs, syndication feeds, or pure static HTML from one Go binary."},
		},
		Fields: map[string]any{"seo_title": "Headless V3</script><script>alert(1)</script>"},
	})
	if err != nil {
		t.Fatalf("SaveContent pubPost: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, op, "post", pubPost.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("TransitionContent published: %v", err)
	}

	// Unpublished draft must NEVER leak to feeds, delivery API, or static export
	_, err = panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title: "Secret Unpublished V3 Roadmap",
		Slug:  "secret-roadmap",
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Confidential internal notes."},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent draft: %v", err)
	}

	// Unauthenticated delivery request -> 401
	unauthDlv := httptest.NewRecorder()
	panel.ServeHTTP(unauthDlv, httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil))
	if unauthDlv.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without delivery token, got %d", unauthDlv.Code)
	}

	// Mint post-only delivery token
	dlvTok, err := panel.IssueDeliveryToken(op, "ios-client", []string{"post"}, time.Hour)
	if err != nil {
		t.Fatalf("IssueDeliveryToken: %v", err)
	}

	// Page type disallowed -> 403
	pageDlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/page", nil)
	pageDlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
	pageDlvRec := httptest.NewRecorder()
	panel.ServeHTTP(pageDlvRec, pageDlvReq)
	if pageDlvRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed content type, got %d", pageDlvRec.Code)
	}

	// Allowed post delivery -> 200 + ETag -> 304 Not Modified on conditional re-request!
	postDlvReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil)
	postDlvReq.Header.Set("Authorization", "Bearer "+dlvTok)
	postDlvRec := httptest.NewRecorder()
	panel.ServeHTTP(postDlvRec, postDlvReq)
	if postDlvRec.Code != http.StatusOK ||
		!strings.Contains(postDlvRec.Body.String(), "headless-static-v3") ||
		strings.Contains(postDlvRec.Body.String(), "secret-roadmap") {
		t.Fatalf("unexpected headless delivery response (%d): %s", postDlvRec.Code, postDlvRec.Body.String())
	}
	etag := postDlvRec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected strong ETag on headless delivery response")
	}
	condReq := httptest.NewRequest(http.MethodGet, "/admin/delivery/content/post", nil)
	condReq.Header.Set("Authorization", "Bearer "+dlvTok)
	condReq.Header.Set("If-None-Match", etag)
	condRec := httptest.NewRecorder()
	panel.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified for matching If-None-Match ETag, got %d", condRec.Code)
	}

	// Verify RSS 2.0, Atom 1.0, JSON Feed 1.1, XML Sitemap, and JSON-LD script-breakout safety
	rssXML := panel.RenderRSS20Feed("https://studio.rawgo.example", "t_v3")
	if err := xml.Unmarshal([]byte(rssXML), new(any)); err != nil || strings.Contains(rssXML, "secret-roadmap") {
		t.Fatalf("invalid RSS 2.0 XML or draft leak: err=%v xml=%s", err, rssXML)
	}
	atomXML := panel.RenderAtom10Feed("https://studio.rawgo.example", "t_v3")
	if err := xml.Unmarshal([]byte(atomXML), new(any)); err != nil {
		t.Fatalf("invalid Atom 1.0 XML: %v", err)
	}
	jfBytes, err := panel.RenderJSONFeed11("https://studio.rawgo.example", "t_v3")
	if err != nil || !json.Valid(jfBytes) || !strings.Contains(string(jfBytes), "https://jsonfeed.org/version/1.1") {
		t.Fatalf("invalid JSON Feed 1.1: err=%v body=%s", err, string(jfBytes))
	}
	sitemapXML := panel.RenderXMLSitemap("https://studio.rawgo.example", "t_v3")
	if !strings.Contains(sitemapXML, "https://studio.rawgo.example/posts/headless-static-v3") || strings.Contains(sitemapXML, "secret-roadmap") {
		t.Fatalf("unexpected sitemap XML: %s", sitemapXML)
	}
	seoHead := admin.RenderContentSEOHeadHTML("https://studio.rawgo.example", "RawGo V3", pubPost)
	if strings.Contains(seoHead, "</script><script>") || !strings.Contains(seoHead, "application/ld+json") {
		t.Fatalf("SEO JSON-LD failed script-breakout sanitization: %s", seoHead)
	}

	// --- Track 2B: Form Builder, Honeypot Spam Trap & Rate Limit ---
	_, err = panel.SaveForm(ctx, op, admin.FormSpec{
		Slug:                    "contact",
		Title:                   "Contact Engineering",
		MaxSubmissionsPerMinute: 2,
		Fields: []admin.FieldSpec{
			{Name: "email", Label: "Email", Type: admin.FieldEmail, Required: true},
			{Name: "message", Label: "Message", Type: admin.FieldTextarea, Required: true},
		},
	})
	if err != nil {
		t.Fatalf("SaveForm: %v", err)
	}

	sub1, err := panel.SubmitPublicForm(ctx, "t_v3", "contact", "203.0.113.10", map[string]any{
		"email":   "lead@enterprise.example",
		"message": "Interested in RawGo V3",
	})
	if err != nil || sub1.Status != "unread" {
		t.Fatalf("SubmitPublicForm valid failed: err=%v sub=%+v", err, sub1)
	}

	// Bot filling hidden _hp_website honeypot is quarantined as spam
	spamSub, err := panel.SubmitPublicForm(ctx, "t_v3", "contact", "203.0.113.10", map[string]any{
		"email":       "bot@spam.example",
		"message":     "Buy links",
		"_hp_website": "http://spam.example",
	})
	if err != nil || spamSub.Status != "spam" {
		t.Fatalf("expected honeypot submission quarantined as spam, got err=%v sub=%+v", err, spamSub)
	}

	// 3rd submission from same client within 1 minute exceeds MaxSubmissionsPerMinute=2 -> ErrOverloaded
	if _, err := panel.SubmitPublicForm(ctx, "t_v3", "contact", "203.0.113.10", map[string]any{
		"email":   "another@enterprise.example",
		"message": "Burst",
	}); !errors.Is(err, admin.ErrOverloaded) {
		t.Fatalf("expected ErrOverloaded on form rate limit, got %v", err)
	}

	// Verify outbound webhooks fired for cms.published and valid form.submitted (NOT for spam!), with valid HMAC signatures!
	whMu.Lock()
	hooksCopy := append([]capturedHook(nil), receivedHooks...)
	whMu.Unlock()
	if len(hooksCopy) != 2 {
		t.Fatalf("expected exactly 2 signed webhook deliveries (cms.published + valid form.submitted), got %d", len(hooksCopy))
	}
	for _, h := range hooksCopy {
		if !admin.VerifyWebhookSignature(whSecret, h.ts, h.sig, h.body, 5*time.Minute) {
			t.Fatalf("VerifyWebhookSignature failed for event %s", h.event)
		}
	}

	// --- Track 3B: Static Site Directory Export & .tar.gz Archive Stream ---
	exportDir := filepath.Join(t.TempDir(), "dist")
	manifest, err := panel.ExportStaticSite(ctx, op, admin.StaticExportOptions{
		SiteURL:   "https://studio.rawgo.example",
		OutputDir: exportDir,
	})
	if err != nil || manifest.PublishedCount != 1 {
		t.Fatalf("ExportStaticSite failed: err=%v manifest=%+v", err, manifest)
	}
	articleBytes, err := os.ReadFile(filepath.Join(exportDir, "posts", "headless-static-v3", "index.html"))
	if err != nil || !strings.Contains(string(articleBytes), "Universal Delivery") {
		t.Fatalf("exported static article HTML missing or incomplete: err=%v", err)
	}

	tarReq := httptest.NewRequest(http.MethodGet, "/admin/api/export/static.tar.gz", nil)
	tarReq.Header.Set("X-Admin", "1")
	tarReq.Header.Set("X-CSRF-Token", csrf)
	tarRec := httptest.NewRecorder()
	panel.ServeHTTP(tarRec, tarReq)
	if tarRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/api/export/static.tar.gz failed (%d)", tarRec.Code)
	}
	gzr, err := gzip.NewReader(tarRec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	foundEntries := make(map[string]bool)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("tar.Next: %v", err)
		}
		foundEntries[hdr.Name] = true
	}
	for _, want := range []string{"site/index.html", "site/posts/headless-static-v3/index.html", "site/feed.xml", "site/feed.json", "site/sitemap.xml", "site/manifest.json"} {
		if !foundEntries[want] {
			t.Fatalf("missing %q in exported static.tar.gz: got %v", want, foundEntries)
		}
	}

	// Verify V3 Forms & Webhooks replicate cleanly to ClusterReplicator follower!
	follower, err := admin.New(admin.Config{
		ClusterReplicator:    repl,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("follower New: %v", err)
	}
	if ok, err := follower.SyncFromClusterReplicator(ctx); err != nil || !ok {
		t.Fatalf("follower SyncFromClusterReplicator: ok=%v err=%v", ok, err)
	}
	if _, ok := follower.GetForm("t_v3", "contact"); !ok || len(follower.ListWebhooks("t_v3")) != 1 {
		t.Fatalf("follower did not receive replicated V3 forms and webhooks")
	}
}
