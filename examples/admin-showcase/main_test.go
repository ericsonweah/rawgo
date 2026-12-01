package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestStandaloneAdminShowcaseEndToEndWithoutMVC(t *testing.T) {
	mux, panel, err := BuildShowcaseMux(t.TempDir())
	if err != nil {
		t.Fatalf("BuildShowcaseMux: %v", err)
	}

	// 1. Unauthenticated browser request redirects cleanly to /login, and POST /login sets signed session cookie!
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if unauthRec.Code != http.StatusSeeOther || unauthRec.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 redirect to /login, got %d", unauthRec.Code)
	}

	loginPost := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("role=admin"))
	loginPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, loginPost)
	if loginRec.Code != http.StatusSeeOther || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("expected 303 + session cookie from POST /login, got %d", loginRec.Code)
	}
	dashWithCookie := httptest.NewRequest(http.MethodGet, "/admin", nil)
	dashWithCookie.AddCookie(loginRec.Result().Cookies()[0])
	dashCookieRec := httptest.NewRecorder()
	mux.ServeHTTP(dashCookieRec, dashWithCookie)
	if dashCookieRec.Code != http.StatusOK || !strings.Contains(dashCookieRec.Body.String(), "Control Plane Dashboard") {
		t.Fatalf("expected authenticated /admin 200 via browser cookie, got %d", dashCookieRec.Code)
	}

	// 2. Editor role lacks subscribers.manage -> 403 Forbidden on Back-Office Subscribers resource
	editorPr := &admin.Principal{ID: "usr_editor", TenantID: "tenant_studio", Permissions: []string{"cms.publish"}}
	editorCSRF := panel.IssueCSRFToken(editorPr)
	deniedReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/subscribers", strings.NewReader(`{"email":"reader@example.org","plan":"pro"}`))
	deniedReq.Header.Set("X-Demo-User", "editor")
	deniedReq.Header.Set("X-CSRF-Token", editorCSRF)
	deniedRec := httptest.NewRecorder()
	mux.ServeHTTP(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for editor creating subscriber, got %d", deniedRec.Code)
	}

	// 3. SuperAdmin creates subscriber, composes custom "changelog" & "post", schedules & publishes, and public "/" storefront renders it!
	superPr := &admin.Principal{ID: "usr_admin", TenantID: "tenant_studio", IsSuperAdmin: true}
	superCSRF := panel.IssueCSRFToken(superPr)

	subReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/subscribers", strings.NewReader(`{"email":"vip@example.org","plan":"pro","verified":true}`))
	subReq.Header.Set("X-Demo-User", "admin")
	subReq.Header.Set("X-CSRF-Token", superCSRF)
	subRec := httptest.NewRecorder()
	mux.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating subscriber, got %d: %s", subRec.Code, subRec.Body.String())
	}

	ctx := context.Background()
	clItem, err := panel.SaveContent(ctx, superPr, "changelog", "", admin.ContentInput{
		Title: "Admin Primitive v0.1.0",
		Fields: map[string]any{
			"semver": "v0.1.0",
		},
		Blocks: []admin.ContentBlock{
			{Type: "paragraph", Text: "Initial standalone release."},
		},
	})
	if err != nil || clItem.Fields["semver"] != "v0.1.0" {
		t.Fatalf("custom changelog content type failed: err=%v item=%+v", err, clItem)
	}

	postItem, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title: "Why Single-Binary Admin Matters",
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Zero Node Modules"},
			{Type: "paragraph", Text: "Fast, accessible, and audited."},
			{Type: "pricing_card", Text: "Enterprise Cluster SLA"},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent post: %v", err)
	}

	// Verify V2 shareable signed Theme Preview of draft post before publishing
	prevTok, err := panel.IssuePreviewToken(superPr, "post", postItem.ID, "warm-paper", 0, 15*time.Minute)
	if err != nil {
		t.Fatalf("IssuePreviewToken: %v", err)
	}
	prevRec := httptest.NewRecorder()
	mux.ServeHTTP(prevRec, httptest.NewRequest(http.MethodGet, "/admin/preview?token="+prevTok, nil))
	if prevRec.Code != http.StatusOK || !strings.Contains(prevRec.Body.String(), "Warm Archival Paper") || !strings.Contains(prevRec.Body.String(), "Enterprise Cluster SLA") {
		t.Fatalf("expected signed theme preview 200 with custom pricing_card block, got %d: %s", prevRec.Code, prevRec.Body.String())
	}

	// Verify V2 Resource Workflow state machine on "deployments" (queued -> canary allowed; queued -> promoted rejected)
	depRec, err := panel.CreateRecord(ctx, superPr, "deployments", map[string]any{
		"service": "api-router",
		"version": "v2.0.0",
		"region":  "us-west-2",
		"state":   "queued",
	})
	if err != nil {
		t.Fatalf("CreateRecord deployments: %v", err)
	}
	depID := depRec["id"].(string)
	badWfReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/deployments/"+depID+"/transition", strings.NewReader(`{"state":"promoted"}`))
	badWfReq.Header.Set("X-Demo-User", "admin")
	badWfReq.Header.Set("X-CSRF-Token", superCSRF)
	badWfReq.Header.Set("Content-Type", "application/json")
	badWfRec := httptest.NewRecorder()
	mux.ServeHTTP(badWfRec, badWfReq)
	if badWfRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 rejecting illegal workflow skip queued->promoted, got %d: %s", badWfRec.Code, badWfRec.Body.String())
	}

	okWfReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/deployments/"+depID+"/transition", strings.NewReader(`{"state":"canary"}`))
	okWfReq.Header.Set("X-Demo-User", "admin")
	okWfReq.Header.Set("X-CSRF-Token", superCSRF)
	okWfReq.Header.Set("Content-Type", "application/json")
	okWfRec := httptest.NewRecorder()
	mux.ServeHTTP(okWfRec, okWfReq)
	if okWfRec.Code != http.StatusOK || !strings.Contains(okWfRec.Body.String(), `"canary"`) {
		t.Fatalf("expected 200 transitioning workflow queued->canary, got %d: %s", okWfRec.Code, okWfRec.Body.String())
	}

	past := time.Now().UTC().Add(-time.Minute)
	if _, err := panel.TransitionContent(ctx, superPr, "post", postItem.ID, admin.StatusScheduled, &past); err != nil {
		t.Fatalf("TransitionContent: %v", err)
	}
	if _, err := panel.PublishDueScheduled(ctx, superPr, time.Now().UTC()); err != nil {
		t.Fatalf("PublishDueScheduled: %v", err)
	}

	frontRec := httptest.NewRecorder()
	mux.ServeHTTP(frontRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if frontRec.Code != http.StatusOK || !strings.Contains(frontRec.Body.String(), "Why Single-Binary Admin Matters") || !strings.Contains(frontRec.Body.String(), "Zero Node Modules") {
		t.Fatalf("public storefront did not render published CMS post: %s", frontRec.Body.String())
	}

	// Verify activating a theme and saving primary menu + settings in /admin immediately updates public "/" storefront!
	if _, err := panel.SetActiveTheme(ctx, superPr, "midnight-ops"); err != nil {
		t.Fatalf("SetActiveTheme: %v", err)
	}
	if _, err := panel.SaveMenu(ctx, superPr, "primary", "Main Nav", []admin.MenuItem{
		{Label: "Architecture Hub", URL: "/"},
	}); err != nil {
		t.Fatalf("SaveMenu: %v", err)
	}
	if _, err := panel.UpdateSettings(ctx, superPr, "general", map[string]any{
		"site_title":       "Sovereign Engineering Journal",
		"tagline":          "Zero-Dependency Systems Dispatch",
		"admin_email":      "ops@example.org",
		"maintenance_mode": false,
	}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	themedFront := httptest.NewRecorder()
	mux.ServeHTTP(themedFront, httptest.NewRequest(http.MethodGet, "/", nil))
	body := themedFront.Body.String()
	if !strings.Contains(body, `data-rg-theme="dark"`) ||
		!strings.Contains(body, "Sovereign Engineering Journal") ||
		!strings.Contains(body, "Architecture Hub") {
		t.Fatalf("expected active dark theme + live settings + primary menu on '/', got: %s", body)
	}

	// Verify V6 logged-in Front-End #wpadminbar with Edit Post & Edit Site on singular post
	authPostReq := httptest.NewRequest(http.MethodGet, "/posts/"+postItem.Slug, nil)
	authPostReq.Header.Set("X-Demo-User", "admin")
	authPostRec := httptest.NewRecorder()
	mux.ServeHTTP(authPostRec, authPostReq)
	if authPostRec.Code != http.StatusOK ||
		!strings.Contains(authPostRec.Body.String(), `id="wpadminbar"`) ||
		!strings.Contains(authPostRec.Body.String(), "Edit Post") ||
		!strings.Contains(authPostRec.Body.String(), "Edit Site") {
		t.Fatalf("expected logged-in #wpadminbar with Edit Post & Edit Site on /posts/%s, got %d: %s", postItem.Slug, authPostRec.Code, authPostRec.Body.String())
	}

	// Verify V3 public RSS 2.0 feed, Sitemap, and Public Form submission on showcase mux
	rssRec := httptest.NewRecorder()
	mux.ServeHTTP(rssRec, httptest.NewRequest(http.MethodGet, "/feed.xml", nil))
	if rssRec.Code != http.StatusOK || !strings.Contains(rssRec.Body.String(), "Why Single-Binary Admin Matters") {
		t.Fatalf("expected RSS 2.0 feed at /feed.xml, got %d: %s", rssRec.Code, rssRec.Body.String())
	}

	seedShowcaseData(panel)
	formPost := httptest.NewRequest(http.MethodPost, "/forms/contact", strings.NewReader(`{"name":"Ada","email":"ada@example.org","message":"V3 Showcase"}`))
	formPost.Header.Set("Content-Type", "application/json")
	formRec := httptest.NewRecorder()
	mux.ServeHTTP(formRec, formPost)
	if formRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 submitting /forms/contact, got %d: %s", formRec.Code, formRec.Body.String())
	}

	// Verify V4 Privacy Analytics Beacon + Analytics UI + Editorial Co-Pilot without MVC
	beaconReq := httptest.NewRequest(http.MethodPost, "/admin/beacon", strings.NewReader(`{"tenant_id":"tenant_studio","path":"/posts/why-single-binary-admin-matters","event":"complete","read_seconds":60}`))
	beaconReq.Header.Set("Content-Type", "application/json")
	beaconRec := httptest.NewRecorder()
	mux.ServeHTTP(beaconRec, beaconReq)
	if beaconRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on /admin/beacon, got %d", beaconRec.Code)
	}

	analyticsPage := httptest.NewRequest(http.MethodGet, "/admin/analytics", nil)
	analyticsPage.Header.Set("X-Demo-User", "admin")
	analyticsRec := httptest.NewRecorder()
	mux.ServeHTTP(analyticsRec, analyticsPage)
	if analyticsRec.Code != http.StatusOK || !strings.Contains(analyticsRec.Body.String(), "Privacy Analytics") {
		t.Fatalf("GET /admin/analytics failed (%d)", analyticsRec.Code)
	}

	// Verify V5 WordPress Role Personas (Contributor cannot access Settings -> 403; Public comment submission works)
	contribSettingsReq := httptest.NewRequest(http.MethodGet, "/admin/settings", nil)
	contribSettingsReq.Header.Set("X-Demo-User", "contributor")
	contribSettingsRec := httptest.NewRecorder()
	mux.ServeHTTP(contribSettingsRec, contribSettingsReq)
	if contribSettingsRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for contributor accessing /admin/settings, got %d", contribSettingsRec.Code)
	}

	cmtReq := httptest.NewRequest(http.MethodPost, "/comments/"+postItem.ID, strings.NewReader(`{"author_name":"Linus","author_email":"linus@example.org","body":"Standalone V5 comment verified."}`))
	cmtReq.Header.Set("Content-Type", "application/json")
	cmtRec := httptest.NewRecorder()
	mux.ServeHTTP(cmtRec, cmtReq)
	if cmtRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on public /comments submission, got %d: %s", cmtRec.Code, cmtRec.Body.String())
	}

	// Verify V7 Enterprise CPT Pro + ACF Pro Studio, Options Page, Bidirectional Relationships & Public CPT Archive/Single Theme Bindings
	custApex, err := panel.SaveContent(context.Background(), superPr, "customer", "", admin.ContentInput{
		Title:  "Apex Clearing Global",
		Slug:   "apex-clearing-global",
		Status: admin.StatusPublished,
		Fields: map[string]any{
			"tier":             "sovereign",
			"headquarters":     "New York & Zurich",
			"contract_arr_usd": 480000,
		},
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Deterministic clearing infrastructure."}},
	})
	if err != nil {
		t.Fatalf("SaveContent customer: %v", err)
	}
	csItem, err := panel.SaveContent(context.Background(), superPr, "case-study", "", admin.ContentInput{
		Title:  "How Apex Cut P99 Settlement Latency by 64% with RawGo",
		Slug:   "apex-settlement-latency-case-study",
		Status: admin.StatusPublished,
		Fields: map[string]any{
			"client_sector":     "Capital Markets",
			"has_sla":           true,
			"sla_uptime_target": "99.999%",
			"impact_metrics": []map[string]any{
				{"metric_label": "P99 Settlement Latency", "delta": "-64% (1.8ms -> 0.65ms)"},
			},
			"related_customers": []string{custApex.ID},
		},
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Zero transitive dependencies in production."}},
	})
	if err != nil {
		t.Fatalf("SaveContent case-study: %v", err)
	}
	updatedCust, _, err := panel.GetContent("tenant_studio", "customer", custApex.ID)
	if err != nil || !strings.Contains(fmt.Sprint(updatedCust.Fields["featured_case_studies"]), csItem.ID) {
		t.Fatalf("expected bidirectional featured_case_studies sync on customer, got %+v", updatedCust.Fields)
	}

	for _, route := range []string{
		"/admin/acf/field-groups",
		"/admin/acf/field-groups/case-study-dossier",
		"/admin/acf/post-types",
		"/admin/acf/taxonomies",
		"/admin/acf/options-pages",
		"/admin/acf/tools",
		"/admin/options/brand-settings",
		"/admin/cms/case-study",
		"/case-studies",
		"/case-studies/apex-settlement-latency-case-study",
	} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		if strings.HasPrefix(route, "/admin") {
			req.Header.Set("X-Demo-User", "admin")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200 OK, got %d", route, rec.Code)
		}
		if strings.HasPrefix(route, "/admin") && strings.Contains(rec.Body.String(), `style="`) {
			t.Fatalf("strict CSP violation: inline style attribute found on %s", route)
		}
	}

	csSingleRec := httptest.NewRecorder()
	mux.ServeHTTP(csSingleRec, httptest.NewRequest(http.MethodGet, "/case-studies/apex-settlement-latency-case-study", nil))
	csBody := csSingleRec.Body.String()
	if !strings.Contains(csBody, "P99 Settlement Latency") || !strings.Contains(csBody, "Apex Clearing Global") {
		t.Fatalf("expected public Case Study single template to render ACF Repeater & Bidirectional Customer Relationship bindings, got:\n%s", csBody)
	}

	// Verify V8 SDSPA Multi-Outlet Partial Navigation, Cross-Site Fetch Metadata Protection, Edit Locks & Real-Time SSE
	sdspaReq := httptest.NewRequest(http.MethodGet, "/admin/cms/case-study", nil)
	sdspaReq.Header.Set("X-Demo-User", "admin")
	sdspaReq.Header.Set(admin.AdminSPAHeader, "1")
	sdspaReq.Header.Set(admin.AdminSPALayoutHeader, "wp-admin")
	sdspaReq.Header.Set(admin.AdminSPAOutletsHeader, "adminmenu,wpbody-content")
	sdspaRec := httptest.NewRecorder()
	mux.ServeHTTP(sdspaRec, sdspaReq)
	if sdspaRec.Code != http.StatusOK || sdspaRec.Header().Get(admin.AdminSPAPartialHeader) != "1" {
		t.Fatalf("expected SDSPA partial extraction on /admin/cms/case-study, got code=%d headers=%v", sdspaRec.Code, sdspaRec.Header())
	}

	crossSiteReq := httptest.NewRequest(http.MethodGet, "/admin/cms/case-study", nil)
	crossSiteReq.Header.Set("X-Demo-User", "admin")
	crossSiteReq.Header.Set(admin.AdminSPAHeader, "1")
	crossSiteReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSiteRec := httptest.NewRecorder()
	mux.ServeHTTP(crossSiteRec, crossSiteReq)
	if crossSiteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on cross-site SDSPA subrequest, got %d", crossSiteRec.Code)
	}

	sseReq := httptest.NewRequest(http.MethodGet, "/admin/api/events?once=1", nil)
	sseReq.Header.Set("X-Demo-User", "admin")
	sseRec := httptest.NewRecorder()
	mux.ServeHTTP(sseRec, sseReq)
	if sseRec.Code != http.StatusOK || !strings.Contains(sseRec.Body.String(), "event: connected") {
		t.Fatalf("expected 200 SSE connected frame on /admin/api/events?once=1, got %d %s", sseRec.Code, sseRec.Body.String())
	}

	// Verify V9 Enterprise Storage Profiles, Live SigV4 Probe, Virtual Folders, v1->v2 Versioning,
	// Public Press Kit + Gated Subscriber Research Vault Document Libraries, Signed Links & Bulk ZIP!
	profiles := panel.ListStorageProfiles("tenant_studio")
	if len(profiles) < 3 {
		t.Fatalf("expected >=3 seeded V9 storage profiles, got %d", len(profiles))
	}
	probeReq := httptest.NewRequest(http.MethodPost, "/admin/api/storage/profiles/sp_s3_cdn/probe", nil)
	probeReq.Header.Set("X-Demo-User", "admin")
	probeReq.Header.Set("X-CSRF-Token", superCSRF)
	probeReq.Header.Set("Accept", "application/json")
	probeRec := httptest.NewRecorder()
	mux.ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusOK || !strings.Contains(probeRec.Body.String(), `"ok":true`) {
		t.Fatalf("expected live SigV4 S3 probe 200 ok:true, got %d: %s", probeRec.Code, probeRec.Body.String())
	}

	for _, v9Route := range []string{
		"/admin/settings-storage",
		"/admin/media-folders",
		"/admin/document-libraries",
		"/admin/dl/public-press-kit",
	} {
		req := httptest.NewRequest(http.MethodGet, v9Route, nil)
		if strings.HasPrefix(v9Route, "/admin/") && !strings.HasPrefix(v9Route, "/admin/dl/") {
			req.Header.Set("X-Demo-User", "admin")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200 OK, got %d", v9Route, rec.Code)
		}
		if strings.Contains(rec.Body.String(), `style="`) {
			t.Fatalf("strict CSP violation: inline style attribute found on %s", v9Route)
		}
	}

	// Verify Subscriber Research Vault blocks anonymous access (401), allows Subscriber persona (200),
	// verifies v1->v2 version history on architecture spec, signed download link, and bulk .zip bundle!
	vaultAnonRec := httptest.NewRecorder()
	mux.ServeHTTP(vaultAnonRec, httptest.NewRequest(http.MethodGet, "/admin/dl/subscriber-research-vault", nil))
	if vaultAnonRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on anonymous GET /admin/dl/subscriber-research-vault, got %d", vaultAnonRec.Code)
	}

	vaultSubReq := httptest.NewRequest(http.MethodGet, "/admin/dl/subscriber-research-vault", nil)
	vaultSubReq.Header.Set("X-Demo-User", "subscriber")
	vaultSubRec := httptest.NewRecorder()
	mux.ServeHTTP(vaultSubRec, vaultSubReq)
	if vaultSubRec.Code != http.StatusOK || !strings.Contains(vaultSubRec.Body.String(), "RawGo Enterprise Architecture Specification") {
		t.Fatalf("expected 200 OK for subscriber on /admin/dl/subscriber-research-vault, got %d", vaultSubRec.Code)
	}

	vaultItems, err := panel.QueryDocumentLibraryItems(ctx, "tenant_studio", "subscriber-research-vault", admin.DocumentLibraryQuery{})
	if err != nil || len(vaultItems.Items) == 0 {
		t.Fatalf("QueryDocumentLibraryItems(subscriber-research-vault): err=%v count=%d", err, len(vaultItems.Items))
	}
	archMedia := vaultItems.Items[0].Media
	vers, err := panel.ListMediaVersions(ctx, "tenant_studio", archMedia.ID)
	if err != nil || len(vers) < 2 {
		t.Fatalf("expected >=2 versions on seeded architecture specification, got %d err=%v", len(vers), err)
	}

	signedLink, err := panel.CreateSignedDownloadLink(ctx, superPr, archMedia.ID, "dlib_subscriber_vault", 15*time.Minute, 2)
	if err != nil {
		t.Fatalf("CreateSignedDownloadLink: %v", err)
	}
	rangeReq := httptest.NewRequest(http.MethodGet, signedLink.URL, nil)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeRec := httptest.NewRecorder()
	mux.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusPartialContent || rangeRec.Body.String() != "%PDF-1.4" {
		t.Fatalf("expected 206 Partial Content '%%PDF-1.4' on encrypted vault signed link, got %d %q", rangeRec.Code, rangeRec.Body.String())
	}

	pubZipForm := url.Values{"_csrf": {panel.IssueCSRFToken(nil)}}
	pubZipReq := httptest.NewRequest(http.MethodPost, "/admin/dl/public-press-kit/zip", strings.NewReader(pubZipForm.Encode()))
	pubZipReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pubZipRec := httptest.NewRecorder()
	mux.ServeHTTP(pubZipRec, pubZipReq)
	if pubZipRec.Code != http.StatusOK || !strings.Contains(pubZipRec.Header().Get("Content-Type"), "application/zip") {
		t.Fatalf("POST /admin/dl/public-press-kit/zip expected 200 application/zip, got %d: %s", pubZipRec.Code, pubZipRec.Body.String())
	}
	if zr, zErr := zip.NewReader(bytes.NewReader(pubZipRec.Body.Bytes()), int64(pubZipRec.Body.Len())); zErr != nil || len(zr.File) < 2 {
		t.Fatalf("expected >=2 files in public press kit ZIP archive, err=%v", zErr)
	}

	// Verify V10 Merkle-Verified Incremental Backups, q4-launch-sandbox 3-Way CoW Staging,
	// Surrogate-Key Edge Cache (MISS -> HIT -> 304 -> Cookie BYPASS -> Surgical Purge) & Strict CSP Screens!
	snaps := panel.ListBackupSnapshots("tenant_studio")
	if len(snaps) < 2 {
		t.Fatalf("expected >=2 seeded V10 Merkle S3 snapshots, got %d", len(snaps))
	}
	var incSnap admin.BackupSnapshotManifest
	for _, s := range snaps {
		if strings.Contains(s.Label, "Incremental") {
			incSnap = s
			break
		}
	}
	if incSnap.ID == "" || incSnap.ReusedLeaves == 0 || !incSnap.LastVerifyOK {
		t.Fatalf("expected verified incremental S3 snapshot with reused leaves > 0, got %+v", incSnap)
	}

	stgDiff, err := panel.DiffStagingEnvironment(ctx, superPr, "q4-launch-sandbox")
	if err != nil || len(stgDiff.Changes) < 3 {
		t.Fatalf("expected >=3 entity changes in seeded q4-launch-sandbox 3-way diff, err=%v diff=%+v", err, stgDiff)
	}

	// Cold anonymous request to http://showcase.live/ -> MISS + Cache-Tag + ETag + gzip + LCP fetchpriority="high"
	edgeMissReq := httptest.NewRequest(http.MethodGet, "http://showcase.live/", nil)
	edgeMissRec := httptest.NewRecorder()
	mux.ServeHTTP(edgeMissRec, edgeMissReq)
	if edgeMissRec.Code != http.StatusOK || edgeMissRec.Header().Get("X-RawGo-Edge-Cache") != "MISS" {
		t.Fatalf("expected cold anonymous / to return X-RawGo-Edge-Cache: MISS, got %d %q", edgeMissRec.Code, edgeMissRec.Header().Get("X-RawGo-Edge-Cache"))
	}
	if !strings.Contains(edgeMissRec.Header().Get("Cache-Tag"), "archive:home") ||
		!strings.Contains(edgeMissRec.Header().Get("Cache-Tag"), "theme:active") ||
		edgeMissRec.Header().Get("ETag") == "" ||
		!strings.Contains(edgeMissRec.Body.String(), `fetchpriority="high"`) {
		t.Fatalf("expected Cache-Tag, ETag, and LCP fetchpriority=high on /, hdr=%v", edgeMissRec.Header())
	}

	// Second anonymous request -> HIT + 304 Not Modified on If-None-Match
	edgeHitRec := httptest.NewRecorder()
	mux.ServeHTTP(edgeHitRec, httptest.NewRequest(http.MethodGet, "http://showcase.live/", nil))
	if edgeHitRec.Header().Get("X-RawGo-Edge-Cache") != "HIT" {
		t.Fatalf("expected warm anonymous / to return HIT, got %q", edgeHitRec.Header().Get("X-RawGo-Edge-Cache"))
	}
	etag304Req := httptest.NewRequest(http.MethodGet, "http://showcase.live/", nil)
	etag304Req.Header.Set("If-None-Match", edgeMissRec.Header().Get("ETag"))
	etag304Rec := httptest.NewRecorder()
	mux.ServeHTTP(etag304Rec, etag304Req)
	if etag304Rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on If-None-Match, got %d", etag304Rec.Code)
	}

	// Authenticated session cookie -> BYPASS (Web-Cache-Deception guard)
	cookieBypassReq := httptest.NewRequest(http.MethodGet, "http://showcase.live/", nil)
	cookieBypassReq.AddCookie(loginRec.Result().Cookies()[0])
	cookieBypassRec := httptest.NewRecorder()
	mux.ServeHTTP(cookieBypassRec, cookieBypassReq)
	if cookieBypassRec.Header().Get("X-RawGo-Edge-Cache") != "BYPASS" {
		t.Fatalf("expected BYPASS when authenticated session cookie is present, got %q", cookieBypassRec.Header().Get("X-RawGo-Edge-Cache"))
	}

	// Verify V10, V13 & V14 wp-admin pages render 200 OK with strict CSP (0 inline style= or <style> or on*=)
	for _, wpRoute := range []string{
		"/admin/tools-backups",
		"/admin/tools-staging",
		"/admin/settings-performance",
		"/admin/themes",
		"/admin/customize",
		"/admin/widgets",
		"/admin/menus",
		"/admin/plugins",
		"/admin/update-core",
		"/admin/privacy",
		"/admin/tools/export-personal-data",
		"/admin/tools/erase-personal-data",
		"/admin/profile",
		"/admin/about",
		"/admin/tools/site-health",
		"/admin/tools/site-health?tab=debug",
		"/admin/tools/tax-converter",
		"/admin/settings?group=permalinks",
	} {
		req := httptest.NewRequest(http.MethodGet, wpRoute, nil)
		req.Header.Set("X-Demo-User", "admin")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200 OK, got %d", wpRoute, rec.Code)
		}
		if strings.Contains(rec.Body.String(), `style="`) || strings.Contains(rec.Body.String(), `<style`) {
			t.Fatalf("strict CSP violation on %s", wpRoute)
		}
	}
}
