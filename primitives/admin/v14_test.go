package admin_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func extractCSRFToken(htmlBody string) string {
	const needle = `name="_csrf" value="`
	idx := strings.Index(htmlBody, needle)
	if idx < 0 {
		return ""
	}
	rest := htmlBody[idx+len(needle):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func TestV14WordPressUpdatesPrivacyPersonalDataProfileAndAppPasswords(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	adminPr := &admin.Principal{
		ID:           "usr_admin_v14",
		Name:         "Grace Hopper",
		Email:        "grace@example.test",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	var authMode = "session" // "session" | "none"
	panel, err := admin.New(admin.Config{
		BrandTitle: "RawGo V14 Parity",
		SiteURL:    "http://example.test",
		DataDir:    dataDir,
		CSRFSecret: []byte("v14-wp-updates-privacy-profile-csrf"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			if authMode == "session" {
				return adminPr, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// Ensure user account exists for Grace Hopper with deterministic username.
	acct := panel.EnsurePrincipalUserAccount(adminPr)
	if acct.Email == "" {
		t.Fatalf("expected user account email to be populated")
	}

	// 1. Verify all V14 HTML screens render cleanly under strict CSP + accessibility invariants,
	//    and verify #adminmenu + #wpadminbar expose Updates, Privacy, Export Personal Data & Erase Personal Data.
	v14Screens := []string{
		"/admin/update-core",
		"/admin/privacy",
		"/admin/privacy?tab=policyguide",
		"/admin/tools/export-personal-data",
		"/admin/tools/erase-personal-data",
		"/admin/profile",
	}
	for _, route := range v14Screens {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		assertStrictCSPAndAccessibleHTML(t, route, rec)
	}

	updRec := httptest.NewRecorder()
	panel.ServeHTTP(updRec, httptest.NewRequest(http.MethodGet, "/admin/update-core", nil))
	updHTML := updRec.Body.String()
	for _, want := range []string{
		`id="wp-admin-bar-updates"`,
		`data-sdspa-oob="#wp-admin-bar-updates"`,
		`/admin/assets/admin.css?ver=`,
		`/admin/assets/admin.js?ver=`,
		`class="rg-update-core-card"`,
		`class="plugin-title column-primary"`,
		`href="/admin/update-core"`,
		`href="/admin/privacy"`,
		`href="/admin/tools/export-personal-data"`,
		`href="/admin/tools/erase-personal-data"`,
		`RawGo Updates`,
		`Re-install version 0.5.0`,
	} {
		if !strings.Contains(updHTML, want) {
			t.Fatalf("expected /admin/update-core HTML to contain %q", want)
		}
	}

	// Verify admin.css suppresses programmatic focus box on #rg-main-content and returns strong ETag + 304 Not Modified
	cssRec := httptest.NewRecorder()
	panel.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/admin/assets/admin.css?ver=test", nil))
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), "#rg-main-content:focus-visible") {
		t.Fatalf("expected /admin/assets/admin.css to include #rg-main-content:focus-visible outline suppression")
	}
	etag := cssRec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on /admin/assets/admin.css")
	}
	css304Req := httptest.NewRequest(http.MethodGet, "/admin/assets/admin.css?ver=test", nil)
	css304Req.Header.Set("If-None-Match", etag)
	css304Rec := httptest.NewRecorder()
	panel.ServeHTTP(css304Rec, css304Req)
	if css304Rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on matching If-None-Match, got %d", css304Rec.Code)
	}

	// Verify modern-web-guidance `copy-button` markup on Policy Guide
	guideRec := httptest.NewRecorder()
	panel.ServeHTTP(guideRec, httptest.NewRequest(http.MethodGet, "/admin/privacy?tab=policyguide", nil))
	guideHTML := guideRec.Body.String()
	if !strings.Contains(guideHTML, `command="--copy"`) || !strings.Contains(guideHTML, `class="rg-copy-tip" role="status"`) {
		t.Fatalf("expected Policy Guide to render Invoker Commands --copy button with sibling role=\"status\" live region")
	}

	// 2. Dashboard -> Updates: register a theme with an available update, verify TotalUpdates,
	//    then bulk-update plugins & themes via POST /admin/update-core until TotalUpdates == 0.
	panel.RegisterTheme(admin.ThemeSpec{
		ID:               "twenty-twenty-six",
		Title:            "Twenty Twenty-Six",
		Version:          "1.0.0",
		AvailableVersion: "1.1.0",
		Description:      "Clean block theme with available update.",
	})
	sumBefore := panel.GetUpdateCoreSummary("")
	if len(sumBefore.PluginUpdates) == 0 || len(sumBefore.ThemeUpdates) == 0 || sumBefore.TotalUpdates < 2 {
		t.Fatalf("expected both plugin and theme updates before upgrade, got %+v", sumBefore)
	}

	csrf := extractCSRFToken(updHTML)
	if csrf == "" {
		t.Fatalf("expected CSRF token in /admin/update-core")
	}

	// Bulk update all pending plugins via POST /admin/update-core
	plgForm := url.Values{"_csrf": {csrf}, "_intent": {"update_plugins"}}
	for _, pl := range sumBefore.PluginUpdates {
		plgForm.Add("checked_plugins", pl.Slug)
	}
	plgUpdReq := httptest.NewRequest(http.MethodPost, "/admin/update-core", strings.NewReader(plgForm.Encode()))
	plgUpdReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	plgUpdRec := httptest.NewRecorder()
	panel.ServeHTTP(plgUpdRec, plgUpdReq)
	if plgUpdRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/update-core (update_plugins) status=%d, body=%s", plgUpdRec.Code, plgUpdRec.Body.String())
	}

	// Bulk update all pending themes via POST /admin/update-core
	thForm := url.Values{"_csrf": {csrf}, "_intent": {"update_themes"}}
	for _, th := range sumBefore.ThemeUpdates {
		thForm.Add("checked_themes", th.ID)
	}
	thUpdReq := httptest.NewRequest(http.MethodPost, "/admin/update-core", strings.NewReader(thForm.Encode()))
	thUpdReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	thUpdRec := httptest.NewRecorder()
	panel.ServeHTTP(thUpdRec, thUpdReq)
	if thUpdRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/update-core (update_themes) status=%d", thUpdRec.Code)
	}

	sumAfter := panel.GetUpdateCoreSummary("")
	if sumAfter.TotalUpdates != 0 {
		t.Fatalf("expected 0 remaining updates after bulk plugin+theme updates, got %+v", sumAfter)
	}
	reVerified, err := panel.ReinstallCoreVerify(ctx, adminPr)
	if err != nil || reVerified.ReinstalledCount != 1 {
		t.Fatalf("ReinstallCoreVerify err=%v state=%+v", err, reVerified)
	}

	// 3. Settings -> Privacy: create default Privacy Policy draft page, publish it, and verify footer link on PublicSiteHandler.
	privPage, err := panel.CreateDefaultPrivacyPolicyPage(ctx, adminPr)
	if err != nil {
		t.Fatalf("CreateDefaultPrivacyPolicyPage: %v", err)
	}
	if privPage.Status != admin.StatusDraft || len(privPage.Blocks) < 10 {
		t.Fatalf("unexpected default Privacy Policy page: status=%s blocks=%d", privPage.Status, len(privPage.Blocks))
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "page", privPage.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Publish Privacy Policy page: %v", err)
	}

	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{})
	pubRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(pubRec, httptest.NewRequest(http.MethodGet, "/", nil))
	pubHTML := pubRec.Body.String()
	if !strings.Contains(pubHTML, `class="privacy-policy-link"`) || !strings.Contains(pubHTML, `Privacy Policy`) {
		t.Fatalf("expected PublicSiteHandler footer to render published Privacy Policy link")
	}
	if !strings.Contains(pubHTML, `id="wpadminbar"`) {
		t.Fatalf("expected PublicSiteHandler to render #wpadminbar by default for logged-in operator")
	}

	// 4. Tools -> Export Personal Data (.zip) & Erase Personal Data (PII anonymization).
	seededPost, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:         "GDPR Subject Access Post",
		Slug:          "gdpr-subject-post",
		CommentStatus: "open",
		Blocks:        []admin.ContentBlock{{Type: "paragraph", Text: "Testing personal data export and erasure."}},
	})
	if err != nil {
		t.Fatalf("SaveContent seededPost: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "post", seededPost.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Publish seededPost: %v", err)
	}
	if _, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   seededPost.ID,
		AuthorName:  "Alice Subject",
		AuthorEmail: "alice@subject.test",
		AuthorURL:   "https://alice.example.test",
		AuthorIP:    "203.0.113.42",
		UserAgent:   "TestBrowser/1.0",
		Body:        "Please export and then anonymize my comment metadata.",
	}); err != nil {
		t.Fatalf("SubmitComment: %v", err)
	}

	expReq, err := panel.CreatePersonalDataRequest(ctx, adminPr, "export", "alice@subject.test", true)
	if err != nil {
		t.Fatalf("CreatePersonalDataRequest export: %v", err)
	}
	zipBytes, zipName, err := panel.BuildPersonalDataExportZip(ctx, adminPr, expReq.ID)
	if err != nil {
		t.Fatalf("BuildPersonalDataExportZip: %v", err)
	}
	if !strings.HasSuffix(zipName, ".zip") || len(zipBytes) == 0 {
		t.Fatalf("unexpected export zip %q (%d bytes)", zipName, len(zipBytes))
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	zipEntries := map[string]string{}
	for _, f := range zr.File {
		rc, oErr := f.Open()
		if oErr != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, oErr)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		zipEntries[f.Name] = string(raw)
	}
	if !strings.Contains(zipEntries["index.html"], "Personal Data Export") || !strings.Contains(zipEntries["export.json"], "alice@subject.test") {
		t.Fatalf("expected index.html and export.json inside GDPR export archive, got keys=%v", len(zipEntries))
	}

	eraseReq, err := panel.CreatePersonalDataRequest(ctx, adminPr, "erase", "alice@subject.test", true)
	if err != nil {
		t.Fatalf("CreatePersonalDataRequest erase: %v", err)
	}
	erased, err := panel.ExecutePersonalDataErasure(ctx, adminPr, eraseReq.ID)
	if err != nil {
		t.Fatalf("ExecutePersonalDataErasure: %v", err)
	}
	if erased.RemovedCount < 1 || erased.Status != "request-completed" {
		t.Fatalf("expected at least 1 anonymized record and request-completed status, got %+v", erased)
	}
	commentsAfter := panel.QueryComments(adminPr, admin.CommentQuery{Search: "anonymize my comment metadata"}).Items
	if len(commentsAfter) != 1 || commentsAfter[0].AuthorEmail != "" || commentsAfter[0].AuthorName != "Anonymous" || commentsAfter[0].AuthorIP != "0.0.0.0" {
		t.Fatalf("expected comment PII to be anonymized while preserving body, got %+v", commentsAfter)
	}

	// 5. Users -> Profile: Personal Options (Admin Color Scheme "midnight", DisableVisualEditor=true, ShowToolbarOnSite=false)
	profForm := url.Values{
		"_csrf":                 {csrf},
		"display_name":          {"Rear Admiral Grace"},
		"email":                 {acct.Email},
		"locale":                {"en"},
		"admin_color":           {"midnight"},
		"disable_visual_editor": {"true"},
		"has_toolbar_pref":      {"1"},
		// admin_bar_front intentionally omitted (unchecked) -> ShowToolbarOnSite = false
	}
	profPostReq := httptest.NewRequest(http.MethodPost, "/admin/profile", strings.NewReader(profForm.Encode()))
	profPostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	profPostRec := httptest.NewRecorder()
	panel.ServeHTTP(profPostRec, profPostReq)
	if profPostRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/profile status=%d body=%s", profPostRec.Code, profPostRec.Body.String())
	}

	// Verify body carries data-wp-color-scheme="midnight"
	profGetRec := httptest.NewRecorder()
	panel.ServeHTTP(profGetRec, httptest.NewRequest(http.MethodGet, "/admin/profile", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/profile (midnight)", profGetRec)
	if !strings.Contains(profGetRec.Body.String(), `data-wp-color-scheme="midnight"`) {
		t.Fatalf("expected <body> to persist data-wp-color-scheme=\"midnight\"")
	}

	// Verify DisableVisualEditor=true defaults /admin/cms/post/new to Classic Editor mode (not Gutenberg fullscreen)
	newPostEditorRec := httptest.NewRecorder()
	panel.ServeHTTP(newPostEditorRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/new", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/cms/post/new (classic via profile)", newPostEditorRec)
	if strings.Contains(newPostEditorRec.Body.String(), "is-fullscreen-mode") {
		t.Fatalf("expected DisableVisualEditor=true to default editor to Classic mode rather than fullscreen block editor")
	}

	// Verify ShowToolbarOnSite=false suppresses #wpadminbar on PublicSiteHandler
	pubNoBarRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(pubNoBarRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(pubNoBarRec.Body.String(), `id="wpadminbar"`) {
		t.Fatalf("expected ShowToolbarOnSite=false to hide front-end #wpadminbar")
	}

	// 6. WordPress 5.6+ Application Passwords: mint secret, revoke other browser sessions,
	//    authenticate stateless REST API calls (`GET /admin/api/updates` + `POST /admin/api/cms/post`)
	//    via `Authorization: Basic` WITHOUT cookies or CSRF tokens, then revoke and verify 401!
	appSecret, appRec, err := panel.MintApplicationPassword(ctx, adminPr, "Headless Deploy CLI")
	if err != nil {
		t.Fatalf("MintApplicationPassword: %v", err)
	}
	if len(strings.ReplaceAll(appSecret, " ", "")) != 24 || appRec.PasswordHash != "" {
		t.Fatalf("expected 24-char formatted secret and scrubbed PasswordHash, got secret=%q rec=%+v", appSecret, appRec)
	}

	// Increment SessionEpoch via Log Out Everywhere Else — Application Password should remain valid!
	newEpoch, err := panel.RevokeOtherSessions(ctx, adminPr)
	if err != nil || newEpoch < 1 {
		t.Fatalf("RevokeOtherSessions err=%v epoch=%d", err, newEpoch)
	}

	// Disable session authenticator so only HTTP Basic Application Password can authenticate!
	authMode = "none"
	basicToken := base64.StdEncoding.EncodeToString([]byte(acct.Username + ":" + appSecret))

	apiGetReq := httptest.NewRequest(http.MethodGet, "/admin/api/updates", nil)
	apiGetReq.Header.Set("Authorization", "Basic "+basicToken)
	apiGetRec := httptest.NewRecorder()
	panel.ServeHTTP(apiGetRec, apiGetReq)
	if apiGetRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/api/updates via Basic App Password status=%d body=%s", apiGetRec.Code, apiGetRec.Body.String())
	}

	// State-changing POST /admin/api/cms/post via Application Password (no CSRF token required!)
	postPayload, _ := json.Marshal(map[string]any{
		"title":  "Created via WP Application Password",
		"slug":   "created-via-app-password",
		"blocks": []map[string]any{{"type": "paragraph", "text": "Authenticated over HTTP Basic."}},
	})
	apiPostReq := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post", bytes.NewReader(postPayload))
	apiPostReq.Header.Set("Authorization", "Basic "+basicToken)
	apiPostReq.Header.Set("Content-Type", "application/json")
	apiPostReq.RemoteAddr = "198.51.100.77:54321"
	apiPostRec := httptest.NewRecorder()
	panel.ServeHTTP(apiPostRec, apiPostReq)
	if apiPostRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/api/cms/post via Basic App Password status=%d body=%s", apiPostRec.Code, apiPostRec.Body.String())
	}

	// Verify LastUsedAt and LastIP were recorded on the Application Password
	listedPWs := panel.ListApplicationPasswords(adminPr)
	if len(listedPWs) != 1 || listedPWs[0].LastUsedAt == nil || listedPWs[0].LastIP != "198.51.100.77" {
		t.Fatalf("expected LastUsedAt and LastIP=198.51.100.77 on listed Application Password, got %+v", listedPWs)
	}

	// Revoke the Application Password and confirm subsequent Basic Auth fails with 401 Unauthorized
	if err := panel.RevokeApplicationPassword(ctx, adminPr, appRec.UUID); err != nil {
		t.Fatalf("RevokeApplicationPassword: %v", err)
	}
	revokedReq := httptest.NewRequest(http.MethodGet, "/admin/api/updates", nil)
	revokedReq.Header.Set("Authorization", "Basic "+basicToken)
	revokedRec := httptest.NewRecorder()
	panel.ServeHTTP(revokedRec, revokedReq)
	if revokedRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized after revoking Application Password, got %d", revokedRec.Code)
	}
}
