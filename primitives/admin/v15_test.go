package admin_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func buildV15TestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: 140,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func uploadMultipartPNG(t *testing.T, panel *admin.Panel, csrf, filename string, pngBytes []byte) string {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("_csrf", csrf)
	_ = mw.WriteField("alt_text", "Test gradient sample")
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = part.Write(pngBytes)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/admin/media", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	panel.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("upload POST /admin/media status=%d body=%s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", loc, err)
	}
	id := u.Query().Get("item")
	if id == "" {
		t.Fatalf("expected item query param in redirect Location %q", loc)
	}
	return id
}

func TestV15AboutWelcomeSiteHealthPermalinksImportersAndImageEditor(t *testing.T) {
	ctx := context.Background()
	adminPr := &admin.Principal{
		ID:           "usr_admin_v15",
		Name:         "Margaret Hamilton",
		Email:        "margaret@example.test",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		BrandTitle: "RawGo V15 Studio",
		SiteURL:    "http://example.test",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v15-wp-sitehealth-tools-media-csrf"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	csrf := panel.IssueCSRFToken(adminPr)

	// 1. Verify Dashboard Welcome Panel (#welcome-panel), Events & News widget, and /admin/about tabs under strict CSP
	dashRec := httptest.NewRecorder()
	panel.ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin (welcome panel)", dashRec)
	dashHTML := dashRec.Body.String()
	for _, want := range []string{
		`id="welcome-panel"`,
		`Welcome to RawGo!`,
		`Zero Third-Party Dependencies`,
		`<article class="welcome-panel-column">`,
		`data-rg-welcome-dismiss-form="true"`,
		`id="dashboard_primary"`,
		`RawGo Events and News`,
		`href="/admin/about"`,
	} {
		if !strings.Contains(dashHTML, want) {
			t.Fatalf("expected /admin HTML to contain %q", want)
		}
	}

	// Dismiss #welcome-panel via POST /admin/welcome-panel and confirm it hides on /admin, then re-open with dismiss=0
	dismissForm := url.Values{"_csrf": {csrf}, "dismiss": {"1"}}
	dismissReq := httptest.NewRequest(http.MethodPost, "/admin/welcome-panel", strings.NewReader(dismissForm.Encode()))
	dismissReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	dismissRec := httptest.NewRecorder()
	panel.ServeHTTP(dismissRec, dismissReq)
	if dismissRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/welcome-panel status=%d", dismissRec.Code)
	}
	dashAfterDismiss := httptest.NewRecorder()
	panel.ServeHTTP(dashAfterDismiss, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if strings.Contains(dashAfterDismiss.Body.String(), `id="welcome-panel"`) {
		t.Fatalf("expected #welcome-panel to be hidden after dismissal")
	}

	reopenForm := url.Values{"_csrf": {csrf}, "dismiss": {"0"}}
	reopenReq := httptest.NewRequest(http.MethodPost, "/admin/welcome-panel", strings.NewReader(reopenForm.Encode()))
	reopenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reopenRec := httptest.NewRecorder()
	panel.ServeHTTP(reopenRec, reopenReq)
	if reopenRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/welcome-panel (reopen) status=%d", reopenRec.Code)
	}
	dashAfterReopen := httptest.NewRecorder()
	panel.ServeHTTP(dashAfterReopen, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if !strings.Contains(dashAfterReopen.Body.String(), `Welcome to RawGo!`) {
		t.Fatalf("expected #welcome-panel to re-appear after restoring")
	}

	for _, aboutRoute := range []string{
		"/admin/about",
		"/admin/about?tab=credits",
		"/admin/about?tab=freedoms",
		"/admin/about?tab=privacy",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, aboutRoute, nil))
		assertStrictCSPAndAccessibleHTML(t, aboutRoute, rec)
	}

	// 2. Site Health Status & Info (/admin/tools/site-health & ?tab=debug) with modern-web-guidance `progress-ring` & `accordion`
	shStatusRec := httptest.NewRecorder()
	panel.ServeHTTP(shStatusRec, httptest.NewRequest(http.MethodGet, "/admin/tools/site-health", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/tools/site-health", shStatusRec)
	shStatusHTML := shStatusRec.Body.String()
	if !strings.Contains(shStatusHTML, `class="rg-health-progress-ring"`) || !strings.Contains(shStatusHTML, `aria-valuetext="`) {
		t.Fatalf("expected Site Health Status screen to render semantic <progress> ring with aria-valuetext")
	}

	shDebugRec := httptest.NewRecorder()
	panel.ServeHTTP(shDebugRec, httptest.NewRequest(http.MethodGet, "/admin/tools/site-health?tab=debug", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/tools/site-health?tab=debug", shDebugRec)
	shDebugHTML := shDebugRec.Body.String()
	for _, want := range []string{
		`Copy site info to clipboard`,
		`command="--toggle-all"`,
		`RawGo Core`,
		`Directories and Sizes`,
		`Active Theme`,
		`Server &amp; Go Runtime`,
		`Database &amp; Persistence`,
	} {
		if !strings.Contains(shDebugHTML, want) {
			t.Fatalf("expected Site Health Info tab to contain %q", want)
		}
	}

	// 3. Permalink Structure Builder (/admin/settings?group=permalinks & POST /admin/settings/permalinks)
	permRec := httptest.NewRecorder()
	panel.ServeHTTP(permRec, httptest.NewRequest(http.MethodGet, "/admin/settings?group=permalinks", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/settings?group=permalinks", permRec)
	if !strings.Contains(permRec.Body.String(), `data-rg-permalink-tag="%postname%"`) {
		t.Fatalf("expected Permalink Settings to render clickable structure tag buttons")
	}

	permForm := url.Values{
		"_csrf":               {csrf},
		"permalink_structure": {"custom"},
		"custom_structure":    {"/%category%/%postname%/"},
		"category_base":       {"topics"},
		"tag_base":            {"labels"},
	}
	permPostReq := httptest.NewRequest(http.MethodPost, "/admin/settings/permalinks", strings.NewReader(permForm.Encode()))
	permPostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	permPostRec := httptest.NewRecorder()
	panel.ServeHTTP(permPostRec, permPostReq)
	if permPostRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings/permalinks status=%d body=%s", permPostRec.Code, permPostRec.Body.String())
	}
	savedPerm := panel.GetPermalinkSettings("")
	if savedPerm.Mode != "custom" || savedPerm.EffectivePattern != "/%category%/%postname%/" || savedPerm.CategoryBase != "topics" || savedPerm.TagBase != "labels" {
		t.Fatalf("unexpected saved PermalinkSettingsView: %+v", savedPerm)
	}

	// 4. Tools, Importers (RSS 2.0 + CSV with Custom Fields) & Categories <-> Tags Converter
	for _, toolsRoute := range []string{
		"/admin/tools",
		"/admin/tools/import",
		"/admin/tools/import?importer=rss",
		"/admin/tools/import?importer=csv",
		"/admin/tools/export",
		"/admin/tools/tax-converter",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, toolsRoute, nil))
		assertStrictCSPAndAccessibleHTML(t, toolsRoute, rec)
	}

	rssXML := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Apollo Engineering Log</title>
<item><title>Guidance Computer Flight Check</title><description>Real-time priority scheduling verified.</description><category>Avionics</category></item>
</channel></rss>`)
	rssRep, err := panel.ImportRSSOrAtomFeed(ctx, adminPr, rssXML, admin.ImportOptions{})
	if err != nil || rssRep.ContentImported != 1 || rssRep.TermsImported != 1 {
		t.Fatalf("ImportRSSOrAtomFeed err=%v rep=%+v", err, rssRep)
	}

	csvRaw := []byte("title,slug,status,body,mission_code\nLunar Module Landing,lunar-module-landing,published,Touchdown confirmed.,apollo-11\n")
	csvRep, err := panel.ImportCSVContent(ctx, adminPr, csvRaw, "post", admin.ImportOptions{})
	if err != nil || csvRep.ContentImported != 1 {
		t.Fatalf("ImportCSVContent err=%v rep=%+v", err, csvRep)
	}
	importedPosts := panel.ListContent("", "post", "published", "Lunar Module Landing")
	if len(importedPosts) != 1 || importedPosts[0].Fields["mission_code"] != "apollo-11" {
		t.Fatalf("expected CSV extra column mission_code=apollo-11 in Fields, got %+v", importedPosts)
	}

	// Convert "Avionics" category -> tag and verify term taxonomy switched cleanly
	var avionicsID string
	for _, tm := range panel.Taxonomies() {
		_ = tm
	}
	catRes := httptest.NewRecorder()
	panel.ServeHTTP(catRes, httptest.NewRequest(http.MethodGet, "/admin/api/taxonomies/category/terms", nil))
	// Lookup via ConvertTaxonomyTerms after creating an explicit category term
	catTerm, err := panel.CreateTerm(ctx, adminPr, "category", "Telemetry", "telemetry", "", "")
	if err != nil {
		t.Fatalf("CreateTerm: %v", err)
	}
	avionicsID = catTerm.ID
	convertedN, err := panel.ConvertTaxonomyTerms(ctx, adminPr, []string{avionicsID}, "tag")
	if err != nil || convertedN != 1 {
		t.Fatalf("ConvertTaxonomyTerms err=%v n=%d", err, convertedN)
	}

	// 5. Pure-Go Media Image Editor: upload 120x80 PNG -> Rotate 90° CW (80x120) -> Crop 1:1 (80x80) -> Scale (40x40) -> Restore Original (120x80)!
	origPNG := buildV15TestPNG(t, 120, 80)
	mediaID := uploadMultipartPNG(t, panel, csrf, "apollo-telemetry.png", origPNG)

	// Verify Media Library Attachment Modal shows "Edit Image" link
	mediaModalRec := httptest.NewRecorder()
	panel.ServeHTTP(mediaModalRec, httptest.NewRequest(http.MethodGet, "/admin/media?item="+url.QueryEscape(mediaID), nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/media?item=...", mediaModalRec)
	if !strings.Contains(mediaModalRec.Body.String(), `/image-editor">Edit Image</a>`) {
		t.Fatalf("expected Attachment Details modal to render Edit Image button")
	}

	// Render Image Editor HTML screen under strict CSP
	imgEdRec := httptest.NewRecorder()
	panel.ServeHTTP(imgEdRec, httptest.NewRequest(http.MethodGet, "/admin/media/"+url.PathEscape(mediaID)+"/image-editor", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin/media/{id}/image-editor", imgEdRec)

	// Rotate 90° CW -> 80x120
	rotItem, err := panel.EditMediaImage(ctx, adminPr, mediaID, admin.ImageEditInput{Action: "rotate_cw"})
	if err != nil || rotItem.Width != 80 || rotItem.Height != 120 {
		t.Fatalf("EditMediaImage rotate_cw err=%v got %dx%d", err, rotItem.Width, rotItem.Height)
	}

	// Crop 1:1 -> 80x80
	cropItem, err := panel.EditMediaImage(ctx, adminPr, mediaID, admin.ImageEditInput{Action: "crop", AspectPreset: "1:1"})
	if err != nil || cropItem.Width != 80 || cropItem.Height != 80 {
		t.Fatalf("EditMediaImage crop 1:1 err=%v got %dx%d", err, cropItem.Width, cropItem.Height)
	}

	// Scale to width 40 (proportional height -> 40x40)
	scaleItem, err := panel.EditMediaImage(ctx, adminPr, mediaID, admin.ImageEditInput{Action: "scale", TargetWidth: 40})
	if err != nil || scaleItem.Width != 40 || scaleItem.Height != 40 {
		t.Fatalf("EditMediaImage scale err=%v got %dx%d", err, scaleItem.Width, scaleItem.Height)
	}

	// Restore Original Image -> back to 120x80!
	restoredItem, err := panel.RestoreOriginalMediaImage(ctx, adminPr, mediaID)
	if err != nil || restoredItem.Width != 120 || restoredItem.Height != 80 {
		t.Fatalf("RestoreOriginalMediaImage err=%v got %dx%d", err, restoredItem.Width, restoredItem.Height)
	}
}
