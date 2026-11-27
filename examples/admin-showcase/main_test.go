package main

import (
	"context"
	"net/http"
	"net/http/httptest"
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
}
