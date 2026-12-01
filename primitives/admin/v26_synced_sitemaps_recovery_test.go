package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV26SyncedBlocksWPSitemapsMaintenanceAndRecoveryMode(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v26_super",
		Name:         "Margaret Hamilton",
		Email:        "hamilton@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Apollo Guidance Publishing",
		SiteURL:    "https://apollo.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v26-synced-sitemaps-recovery-secret"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Anon") == "1" {
				return nil, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	csrf := panel.IssueCSRFToken(superPr)
	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://apollo.rawgo.dev",
	})

	// Create a user + Application Password so we can exercise `/wp-json/wp/v2/blocks` over HTTP Basic Auth too.
	createdUser, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "hamilton",
		Email:       "hamilton@rawgo.dev",
		DisplayName: "Margaret Hamilton",
		Password:    "ApolloGuidance1969!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawAppPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, createdUser.ID, "Gutenberg Synced Blocks CLI")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("hamilton:"+rawAppPW))

	// =========================================================================
	// 1. Synced Reusable Blocks (`wp_block`) — Live Update Across Posts, Portable JSON & REST `/wp/v2/blocks`
	// =========================================================================
	ctaBlock, err := panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		Title:       "Launch Readiness CTA",
		Slug:        "launch-cta",
		Description: "Global mission status callout",
		SyncStatus:  "synced",
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Telemetry Status: GO FOR ORBIT V1."},
		},
	})
	if err != nil {
		t.Fatalf("SaveSyncedBlock: %v", err)
	}
	if ctaBlock.Version != 1 {
		t.Fatalf("expected version 1, got %d", ctaBlock.Version)
	}

	// Create two independent published posts referencing `launch-cta` via shortcode and custom `synced_block`
	postA, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "Flight Plan Alpha",
		Slug:   "flight-plan-alpha",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: `[wp_block id="launch-cta"]`},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent postA: %v", err)
	}
	pageB, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:  "Mission Control Handbook",
		Slug:   "mission-handbook",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{
			{Type: "synced_block", Attrs: map[string]string{"ref": ctaBlock.ID}},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent pageB: %v", err)
	}

	usages := panel.CountSyncedBlockUsages("")
	if usages[ctaBlock.ID] < 2 {
		t.Fatalf("expected at least 2 usages for synced block, got %d", usages[ctaBlock.ID])
	}

	// Verify both public renders contain V1 text
	for _, path := range []string{"/flight-plan-alpha", "/mission-handbook"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Anon", "1")
		rr := httptest.NewRecorder()
		pubSite.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "GO FOR ORBIT V1") {
			t.Fatalf("expected %s to render V1 synced block, code=%d body=%s", path, rr.Code, rr.Body.String())
		}
	}

	// Update the synced block ONCE via `/wp-json/wp/v2/blocks/{id}` -> both postA, pageB, and `/wp-json/wp/v2/posts/{id}` update immediately!
	restUpdateBody, _ := json.Marshal(map[string]any{
		"title":   "Launch Readiness CTA",
		"content": "Telemetry Status: LUNAR TOUCHDOWN CONFIRMED V2.",
	})
	restReq := httptest.NewRequest(http.MethodPost, "/wp-json/wp/v2/blocks/"+ctaBlock.ID, bytes.NewReader(restUpdateBody))
	restReq.Header.Set("Authorization", basicHeader)
	restReq.Header.Set("Content-Type", "application/json")
	restRR := httptest.NewRecorder()
	pubSite.ServeHTTP(restRR, restReq)
	if restRR.Code != http.StatusOK || !strings.Contains(restRR.Body.String(), `"version":2`) {
		t.Fatalf("REST update /wp/v2/blocks failed: code=%d body=%s", restRR.Code, restRR.Body.String())
	}

	for _, path := range []string{"/flight-plan-alpha", "/mission-handbook", "/wp-json/wp/v2/posts/" + postA.ID, "/wp-json/wp/v2/pages/" + pageB.ID} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Anon", "1")
		rr := httptest.NewRecorder()
		pubSite.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "LUNAR TOUCHDOWN CONFIRMED V2") {
			t.Fatalf("expected %s to reflect live V2 synced block update, code=%d body=%s", path, rr.Code, rr.Body.String())
		}
	}

	// Cycle guard: two blocks referencing each other must terminate cleanly without infinite recursion.
	_, _ = panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		Title:       "Cycle A",
		Slug:        "cycle-a",
		ContentText: `[wp_block id="cycle-b"] Safe Leaf`,
	})
	_, _ = panel.SaveSyncedBlock(ctx, superPr, admin.SyncedBlockInput{
		Title:       "Cycle B",
		Slug:        "cycle-b",
		ContentText: `[wp_block id="cycle-a"] Inner Leaf`,
	})
	expandedCycle := panel.ExpandSyncedBlocksHTML(ctx, "", "https://apollo.rawgo.dev", `<p>[wp_block id="cycle-a"]</p>`)
	if !strings.Contains(expandedCycle, "Safe Leaf") || !strings.Contains(expandedCycle, "Inner Leaf") {
		t.Fatalf("expected bounded cycle expansion to preserve leaf content, got: %s", expandedCycle)
	}

	// Portable WordPress `wp_block` `.json` export & import + `/admin/synced-blocks` UI
	exportedJSON, err := panel.ExportSyncedBlockPortableJSON("", ctaBlock.ID)
	if err != nil || !bytes.Contains(exportedJSON, []byte(`"__file": "wp_block"`)) {
		t.Fatalf("ExportSyncedBlockPortableJSON failed: err=%v json=%s", err, string(exportedJSON))
	}
	uiGet := httptest.NewRequest(http.MethodGet, "/admin/synced-blocks", nil)
	uiRR := httptest.NewRecorder()
	panel.ServeHTTP(uiRR, uiGet)
	if uiRR.Code != http.StatusOK || !strings.Contains(uiRR.Body.String(), "Launch Readiness CTA") {
		t.Fatalf("GET /admin/synced-blocks failed: code=%d", uiRR.Code)
	}

	impForm := url.Values{
		"_csrf":       {csrf},
		"form_action": {"import_json"},
		"raw_json":    {`{"__file":"wp_block","title":"Imported Banner","slug":"imported-banner","syncStatus":"synced","content":"Imported portable wp_block body."}`},
	}
	impPost := httptest.NewRequest(http.MethodPost, "/admin/synced-blocks", strings.NewReader(impForm.Encode()))
	impPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	impRR := httptest.NewRecorder()
	panel.ServeHTTP(impRR, impPost)
	if impRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/synced-blocks import_json expected 303, got %d", impRR.Code)
	}
	if _, ok := panel.GetSyncedBlock("", "imported-banner"); !ok {
		t.Fatalf("expected imported-banner synced block to exist")
	}

	// =========================================================================
	// 2. WordPress 5.5+ Hierarchical XML Sitemaps (`wp-sitemap.xml`, provider sheets, `.xsl` & `DiscourageSearchEngines`)
	// =========================================================================
	catTerm, err := panel.CreateTerm(ctx, superPr, "category", "Guidance Computers", "guidance-computers", "", "")
	if err != nil {
		t.Fatalf("CreateTerm: %v", err)
	}
	_, err = panel.SaveContent(ctx, superPr, "post", postA.ID, admin.ContentInput{
		Title:    postA.Title,
		Slug:     postA.Slug,
		Status:   admin.StatusPublished,
		AuthorID: createdUser.ID,
		TermIDs:  []string{catTerm.ID},
		Blocks:   postA.Blocks,
	})
	if err != nil {
		t.Fatalf("attach category & author to postA: %v", err)
	}

	robotsReq := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	robotsReq.Header.Set("X-Anon", "1")
	robotsRR := httptest.NewRecorder()
	pubSite.ServeHTTP(robotsRR, robotsReq)
	if !strings.Contains(robotsRR.Body.String(), "Sitemap: https://apollo.rawgo.dev/wp-sitemap.xml") {
		t.Fatalf("expected /robots.txt to advertise /wp-sitemap.xml, got: %s", robotsRR.Body.String())
	}

	idxReq := httptest.NewRequest(http.MethodGet, "/wp-sitemap.xml", nil)
	idxReq.Header.Set("X-Anon", "1")
	idxRR := httptest.NewRecorder()
	pubSite.ServeHTTP(idxRR, idxReq)
	idxXML := idxRR.Body.String()
	if idxRR.Code != http.StatusOK ||
		!strings.Contains(idxXML, "<sitemapindex") ||
		!strings.Contains(idxXML, "/wp-sitemap-posts-post-1.xml") ||
		!strings.Contains(idxXML, "/wp-sitemap-posts-page-1.xml") ||
		!strings.Contains(idxXML, "/wp-sitemap-taxonomies-category-1.xml") ||
		!strings.Contains(idxXML, "/wp-sitemap-users-1.xml") {
		t.Fatalf("unexpected /wp-sitemap.xml output: code=%d xml=%s", idxRR.Code, idxXML)
	}

	for _, sheet := range []struct {
		path   string
		expect string
	}{
		{"/wp-sitemap-posts-post-1.xml", "/flight-plan-alpha"},
		{"/wp-sitemap-posts-page-1.xml", "/mission-handbook"},
		{"/wp-sitemap-taxonomies-category-1.xml", "/category/guidance-computers"},
		{"/wp-sitemap-users-1.xml", "/author/hamilton"},
		{"/wp-sitemap.xsl", "<xsl:stylesheet"},
	} {
		req := httptest.NewRequest(http.MethodGet, sheet.path, nil)
		req.Header.Set("X-Anon", "1")
		rr := httptest.NewRecorder()
		pubSite.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), sheet.expect) {
			t.Fatalf("GET %s expected 200 containing %q, got code=%d body=%s", sheet.path, sheet.expect, rr.Code, rr.Body.String())
		}
	}

	// Enabling `DiscourageSearchEngines` disables `/wp-sitemap.xml` with `404 Not Found` (matching WP 5.5+).
	if _, err := panel.UpdateSettings(ctx, superPr, "reading", map[string]any{"discourage_search_engines": true}); err != nil {
		t.Fatalf("UpdateSettings reading: %v", err)
	}
	disabledRR := httptest.NewRecorder()
	disabledReq := httptest.NewRequest(http.MethodGet, "/wp-sitemap.xml", nil)
	disabledReq.Header.Set("X-Anon", "1")
	pubSite.ServeHTTP(disabledRR, disabledReq)
	if disabledRR.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for /wp-sitemap.xml when DiscourageSearchEngines=true, got %d", disabledRR.Code)
	}
	_, _ = panel.UpdateSettings(ctx, superPr, "reading", map[string]any{"discourage_search_engines": false})

	// =========================================================================
	// 3. Maintenance Mode (`503` + `Retry-After`) & WordPress 5.2+ Recovery Mode Crash Guard
	// =========================================================================
	maintForm := url.Values{
		"_csrf":               {csrf},
		"form_action":         {"save_maintenance"},
		"enabled":             {"1"},
		"headline":            {"Avionics Upgrade in Progress"},
		"message":             {"Guidance telemetry resumes shortly."},
		"retry_after_seconds": {"900"},
	}
	maintPost := httptest.NewRequest(http.MethodPost, "/admin/tools/maintenance", strings.NewReader(maintForm.Encode()))
	maintPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	maintPostRR := httptest.NewRecorder()
	panel.ServeHTTP(maintPostRR, maintPost)
	if maintPostRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/tools/maintenance expected 303, got %d", maintPostRR.Code)
	}

	// Anonymous visitor receives HTTP 503 + Retry-After: 900
	anonReq := httptest.NewRequest(http.MethodGet, "/flight-plan-alpha", nil)
	anonReq.Header.Set("X-Anon", "1")
	anonRR := httptest.NewRecorder()
	pubSite.ServeHTTP(anonRR, anonReq)
	if anonRR.Code != http.StatusServiceUnavailable || anonRR.Header().Get("Retry-After") != "900" || !strings.Contains(anonRR.Body.String(), "Avionics Upgrade in Progress") {
		t.Fatalf("expected 503 Maintenance Mode for anonymous visitor, got code=%d retry=%q body=%s", anonRR.Code, anonRR.Header().Get("Retry-After"), anonRR.Body.String())
	}

	// Signed-in Administrator bypasses 503 and sees live site + `#wp-admin-bar-maintenance`!
	adminSiteReq := httptest.NewRequest(http.MethodGet, "/flight-plan-alpha", nil)
	adminSiteRR := httptest.NewRecorder()
	pubSite.ServeHTTP(adminSiteRR, adminSiteReq)
	if adminSiteRR.Code != http.StatusOK || !strings.Contains(adminSiteRR.Body.String(), "wp-admin-bar-maintenance") {
		t.Fatalf("expected logged-in admin to bypass 503 and see #wp-admin-bar-maintenance, got code=%d", adminSiteRR.Code)
	}

	// Register and activate a buggy plugin that panics inside PublicBannerHook -> Crash Guard isolates & pauses it!
	shouldPanic := true
	if err := panel.RegisterPlugin(admin.PluginSpec{
		PluginManifest: admin.PluginManifest{
			Slug:        "faulty-telemetry-bar",
			Name:        "Faulty Telemetry Bar",
			Version:     "1.0.0",
			Description: "Simulates an uncaught plugin panic.",
		},
		PublicBannerHook: func(tenantID string, settings admin.Record) string {
			if shouldPanic {
				panic("nil telemetry pointer dereference")
			}
			return `<div class="recovered-plugin-banner">Telemetry Nominal</div>`
		},
	}); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	if _, err := panel.ActivatePlugin(ctx, superPr, "faulty-telemetry-bar"); err != nil {
		t.Fatalf("ActivatePlugin: %v", err)
	}
	if !panel.IsPluginActive("", "faulty-telemetry-bar") {
		t.Fatalf("expected faulty-telemetry-bar to start active")
	}

	// Trigger public render -> panic is caught by Crash Guard without crashing the HTTP request!
	crashRR := httptest.NewRecorder()
	pubSite.ServeHTTP(crashRR, httptest.NewRequest(http.MethodGet, "/flight-plan-alpha", nil))
	if crashRR.Code != http.StatusOK {
		t.Fatalf("expected Crash Guard to keep public render alive with 200 OK, got %d", crashRR.Code)
	}
	if !panel.IsPluginPausedByFault("", "faulty-telemetry-bar") || panel.IsPluginActive("", "faulty-telemetry-bar") {
		t.Fatalf("expected faulty-telemetry-bar to be automatically paused by Recovery Mode Crash Guard")
	}

	// Enter Recovery Mode via signed `rm_token` -> sets `HttpOnly` `rg_recovery_mode` cookie
	rmTok := panel.IssueRecoveryModeToken("", time.Hour)
	enterReq := httptest.NewRequest(http.MethodGet, "/admin/recovery-mode?action=enter_recovery_mode&rm_token="+url.QueryEscape(rmTok), nil)
	enterRR := httptest.NewRecorder()
	panel.ServeHTTP(enterRR, enterReq)
	if enterRR.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on enter_recovery_mode, got %d", enterRR.Code)
	}
	var recCookie *http.Cookie
	for _, ck := range enterRR.Result().Cookies() {
		if ck.Name == "rg_recovery_mode" {
			recCookie = ck
		}
	}
	if recCookie == nil || !recCookie.HttpOnly {
		t.Fatalf("expected HttpOnly rg_recovery_mode cookie, got %+v", recCookie)
	}

	// Inspect `/admin/tools/maintenance` screen with cookie -> shows Recovery Mode banner, `<input ... switch>`, and fault row
	maintScreenReq := httptest.NewRequest(http.MethodGet, "/admin/tools/maintenance", nil)
	maintScreenReq.AddCookie(recCookie)
	maintScreenRR := httptest.NewRecorder()
	panel.ServeHTTP(maintScreenRR, maintScreenReq)
	screenHTML := maintScreenRR.Body.String()
	if maintScreenRR.Code != http.StatusOK ||
		!strings.Contains(screenHTML, "Recovery Mode Active") ||
		!strings.Contains(screenHTML, "faulty-telemetry-bar") ||
		!strings.Contains(screenHTML, "switch") {
		t.Fatalf("unexpected /admin/tools/maintenance HTML: code=%d", maintScreenRR.Code)
	}

	// Fix plugin & click Resume -> plugin becomes active again and renders its banner!
	shouldPanic = false
	resumeForm := url.Values{
		"_csrf":       {csrf},
		"form_action": {"resume_plugin"},
		"plugin_slug": {"faulty-telemetry-bar"},
	}
	resumeReq := httptest.NewRequest(http.MethodPost, "/admin/tools/maintenance", strings.NewReader(resumeForm.Encode()))
	resumeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resumeRR := httptest.NewRecorder()
	panel.ServeHTTP(resumeRR, resumeReq)
	if resumeRR.Code != http.StatusSeeOther || !panel.IsPluginActive("", "faulty-telemetry-bar") {
		t.Fatalf("expected Resume to restore faulty-telemetry-bar active state, code=%d", resumeRR.Code)
	}

	resumedPubRR := httptest.NewRecorder()
	pubSite.ServeHTTP(resumedPubRR, httptest.NewRequest(http.MethodGet, "/flight-plan-alpha", nil))
	if !strings.Contains(resumedPubRR.Body.String(), "Telemetry Nominal") {
		t.Fatalf("expected resumed plugin banner to render on public site")
	}
}
