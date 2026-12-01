package admin_test

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV23CustomizerCSSRevisionsPostFormatsShortcodesAndMultisiteNetworkAdmin(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	superPr := &admin.Principal{
		ID:           "u_super",
		Name:         "Network Architect",
		Email:        "architect@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	siteAdminPr := &admin.Principal{
		ID:           "u_site_admin",
		Name:         "Site Editor",
		Email:        "editor@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: false,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "RawGo Flagship",
		SiteURL:    "https://network.rawgo.dev",
		DataDir:    dataDir,
		CSRFSecret: []byte("v23-network-customizer-secret-32"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Role") == "site_admin" {
				return siteAdminPr, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// Register a sample plugin so we can verify Multisite Network Activation propagation across sub-sites!
	if err := panel.RegisterPlugin(admin.PluginSpec{
		PluginManifest: admin.PluginManifest{
			Slug:         "network-security-headers",
			Name:         "Network Security Banner",
			Version:      "1.4.0",
			Description:  "Injects zero-trust banner across network sites.",
			PublicBanner: "Protected by RawGo Multisite Edge",
		},
	}); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}

	// Upload two 1x1 PNG images to use in Customizer Header/Background Media & `[gallery]`/`[caption]` shortcodes!
	onePxPNG := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	csrf := panel.IssueCSRFToken(superPr)
	uploadMedia := func(filename, caption string) admin.MediaItem {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("alt_text", filename+" alt")
		_ = mw.WriteField("caption", caption)
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
		hdr.Set("Content-Type", "image/png")
		pw, cErr := mw.CreatePart(hdr)
		if cErr != nil {
			t.Fatalf("CreatePart: %v", cErr)
		}
		_, _ = pw.Write(onePxPNG)
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/admin/api/media", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-CSRF-Token", csrf)
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("POST /admin/api/media expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		res, qErr := panel.QueryMedia(ctx, superPr, admin.MediaQuery{Search: filename})
		if qErr != nil || len(res.Items) == 0 {
			t.Fatalf("QueryMedia(%q) failed: err=%v len=%d", filename, qErr, len(res.Items))
		}
		return res.Items[0]
	}
	heroImg := uploadMedia("masthead-hero.png", "Masthead Hero Caption")
	galleryImg := uploadMedia("diagram-ssa.png", "SSA Graph Diagram")

	// =========================================================================
	// 1. Customizer Live Theme Controls & Dedicated Additional CSS Revisions
	// =========================================================================
	custGetRec := httptest.NewRecorder()
	panel.ServeHTTP(custGetRec, httptest.NewRequest(http.MethodGet, "/admin/customize", nil))
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/customize", custGetRec)
	custHTML := custGetRec.Body.String()
	for _, needle := range []string{
		`role="group" aria-label="Customizer sections"`,
		`name="rg-customizer-panel"`,
		`Colors &amp; Dark Mode`,
		`data-rg-color-sync="cust-clr-primary_color"`,
		`Typography &amp; Layout`,
		`name="font_family_body"`,
		`Header &amp; Background Media`,
		`name="header_image_media_id"`,
		`name="background_image_media_id"`,
	} {
		if !strings.Contains(custHTML, needle) {
			t.Fatalf("GET /admin/customize missing %q", needle)
		}
	}

	activeThemeID := panel.ActiveTheme().ID

	// Publish Customizer v1 with Typography, Dark Palette, Header/Background Media & CSS Revision #1
	custForm1 := url.Values{
		"_csrf":                     {csrf},
		"_intent":                   {"publish"},
		"theme_id":                  {activeThemeID},
		"site_title":                {"RawGo Flagship"},
		"tagline":                   {"Zero-Dependency Full-Stack"},
		"display_header_text":       {"true"},
		"primary_color":             {"#1d4ed8"},
		"dark_primary_color":        {"#38bdf8"},
		"color_scheme_mode":         {"light dark"},
		"font_family_body":          {"'Inter', system-ui, sans-serif"},
		"base_font_size":            {"1.05rem"},
		"content_size":              {"50rem"},
		"radius_md":                 {"8px"},
		"header_image_media_id":     {heroImg.ID},
		"header_banner_height":      {"hero"},
		"header_overlay_text":       {"Zero-Dep Kernel Architecture"},
		"background_image_media_id": {galleryImg.ID},
		"background_size":           {"cover"},
		"additional_css":            {".v23-css-first { letter-spacing: 0.03em; }"},
	}
	custPost1 := httptest.NewRequest(http.MethodPost, "/admin/customize", strings.NewReader(custForm1.Encode()))
	custPost1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	custRec1 := httptest.NewRecorder()
	panel.ServeHTTP(custRec1, custPost1)
	if custRec1.Code != http.StatusSeeOther || strings.Contains(custRec1.Header().Get("Location"), "err=") {
		t.Fatalf("Customizer publish #1 failed: %d %q", custRec1.Code, custRec1.Header().Get("Location"))
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{SiteURL: "https://network.rawgo.dev"})

	// Verify public stylesheet includes Typography variables + `.v23-css-first`, and homepage renders Header & Background Media!
	cssRec1 := httptest.NewRecorder()
	pubSite.ServeHTTP(cssRec1, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	cssBody1 := cssRec1.Body.String()
	for _, needle := range []string{
		`1.05rem`,
		`50rem`,
		`.v23-css-first`,
	} {
		if !strings.Contains(cssBody1, needle) {
			t.Fatalf("/assets/theme.css missing %q:\n%s", needle, cssBody1)
		}
	}

	homeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(homeRec, httptest.NewRequest(http.MethodGet, "/", nil))
	assertPublicStrictCSP(t, "GET / with custom header & bg media", homeRec)
	for _, needle := range []string{
		`class="wp-custom-header wp-custom-header-hero"`,
		`Zero-Dep Kernel Architecture`,
		`class="wp-custom-bg-media is-cover"`,
	} {
		if !strings.Contains(homeRec.Body.String(), needle) {
			t.Fatalf("public homepage missing Customizer media %q", needle)
		}
	}

	// Publish Customizer v2 changing BOTH `primary_color` (#0f766e) AND `additional_css` (`.v23-css-second`)
	custForm2 := custForm1
	custForm2.Set("primary_color", "#0f766e")
	custForm2.Set("additional_css", ".v23-css-second { border-width: 2px; }")
	custPost2 := httptest.NewRequest(http.MethodPost, "/admin/customize", strings.NewReader(custForm2.Encode()))
	custPost2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	custRec2 := httptest.NewRecorder()
	panel.ServeHTTP(custRec2, custPost2)
	if custRec2.Code != http.StatusSeeOther {
		t.Fatalf("Customizer publish #2 failed: %d", custRec2.Code)
	}

	cssRevs := panel.ListAdditionalCSSRevisions("", activeThemeID)
	if len(cssRevs) < 2 {
		t.Fatalf("expected >= 2 AdditionalCSSRevisions, got %d", len(cssRevs))
	}
	firstCSSRevID := cssRevs[len(cssRevs)-1].RevisionID

	// Roll back ONLY Additional CSS to Revision #1 -> `.v23-css-first` restored while `primary_color == "#0f766e"` stays intact!
	rbForm := url.Values{
		"_csrf":           {csrf},
		"_intent":         {"rollback_css_revision"},
		"theme_id":        {activeThemeID},
		"css_revision_id": {firstCSSRevID},
	}
	rbReq := httptest.NewRequest(http.MethodPost, "/admin/customize", strings.NewReader(rbForm.Encode()))
	rbReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rbRec := httptest.NewRecorder()
	panel.ServeHTTP(rbRec, rbReq)
	if rbRec.Code != http.StatusSeeOther || !strings.Contains(rbRec.Header().Get("Location"), "Restored+Additional+CSS") {
		t.Fatalf("Additional CSS rollback failed: %d %q", rbRec.Code, rbRec.Header().Get("Location"))
	}
	afterCSSRollback := panel.GetCustomizerState("", activeThemeID, false)
	if !strings.Contains(afterCSSRollback.AdditionalCSS, ".v23-css-first") || afterCSSRollback.PrimaryColor != "#0f766e" {
		t.Fatalf("expected surgical CSS rollback (.v23-css-first + primary=#0f766e), got css=%q primary=%q",
			afterCSSRollback.AdditionalCSS, afterCSSRollback.PrimaryColor)
	}

	// =========================================================================
	// 2. Post Formats (`#formatdiv`) & Core Shortcodes (`[gallery]`, `[caption]`, `[audio]`, `[video]`)
	// =========================================================================
	editorRec := httptest.NewRecorder()
	panel.ServeHTTP(editorRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/new?editor=classic", nil))
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/cms/post/new?editor=classic", editorRec)
	for _, needle := range []string{
		`id="formatdiv"`,
		`id="post-format-0"`,
		`id="post-format-aside"`,
		`id="post-format-gallery"`,
		`id="post-format-quote"`,
		`id="post-format-video"`,
		`id="post-format-audio"`,
		`id="post-format-chat"`,
	} {
		if !strings.Contains(editorRec.Body.String(), needle) {
			t.Fatalf("Classic Post Editor missing Format metabox control %q", needle)
		}
	}

	gbEditorRec := httptest.NewRecorder()
	panel.ServeHTTP(gbEditorRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post/new", nil))
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/cms/post/new (block editor)", gbEditorRec)
	if !strings.Contains(gbEditorRec.Body.String(), `id="gb-post-format"`) {
		t.Fatalf("Block Post Editor missing Document Inspector Format selector #gb-post-format")
	}

	postForm := url.Values{
		"_csrf":       {csrf},
		"_intent":     {"publish"},
		"title":       {"Multimedia Compiler Field Showcase"},
		"slug":        {"multimedia-compiler-showcase"},
		"post_format": {"gallery"},
		"blocks_json": {`[` +
			`{"type":"paragraph","text":"[gallery ids=\"` + heroImg.ID + `,` + galleryImg.ID + `\" columns=\"2\" link=\"file\"]"},` +
			`{"type":"paragraph","text":"[caption id=\"fig-ssa\" align=\"aligncenter\" src=\"` + galleryImg.URL + `\" caption=\"SSA Dominance Frontier\"]"},` +
			`{"type":"paragraph","text":"[audio mp3=\"/media/compiler-episode.mp3\" preload=\"metadata\"]"},` +
			`{"type":"paragraph","text":"[video mp4=\"/media/trace-walkthrough.mp4\" poster=\"` + heroImg.URL + `\" width=\"720\" height=\"405\"]"}` +
			`]`},
	}
	savePostReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post", strings.NewReader(postForm.Encode()))
	savePostReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	savePostRec := httptest.NewRecorder()
	panel.ServeHTTP(savePostRec, savePostReq)
	if savePostRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/cms/post failed: %d %s", savePostRec.Code, savePostRec.Body.String())
	}

	// Verify public index card has `format-gallery` class + `Gallery` format badge
	idxAfterRec := httptest.NewRecorder()
	pubSite.ServeHTTP(idxAfterRec, httptest.NewRequest(http.MethodGet, "/", nil))
	idxAfterHTML := idxAfterRec.Body.String()
	if !strings.Contains(idxAfterHTML, `format-gallery`) || !strings.Contains(idxAfterHTML, `<span class="wp-post-format-badge">Gallery</span>`) {
		t.Fatalf("public blog index missing post format class/badge")
	}

	// Verify single post expands `[gallery]`, `[caption]`, `[audio]`, and `[video]` under strict CSP!
	singlePostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(singlePostRec, httptest.NewRequest(http.MethodGet, "/posts/multimedia-compiler-showcase", nil))
	assertPublicStrictCSP(t, "GET /posts/multimedia-compiler-showcase", singlePostRec)
	singlePostHTML := singlePostRec.Body.String()
	for _, needle := range []string{
		`class="wp-block-constrained format-gallery"`,
		`<span class="wp-post-format-badge">Gallery</span>`,
		`<div class="gallery wp-shortcode-gallery gallery-columns-2">`,
		`<figcaption class="wp-caption-text gallery-caption">Masthead Hero Caption</figcaption>`,
		`<figure id="fig-ssa" class="wp-caption aligncenter">`,
		`<figcaption class="wp-caption-text">SSA Dominance Frontier</figcaption>`,
		`<audio controls preload="metadata"><source src="/media/compiler-episode.mp3" type="audio/mpeg"></audio>`,
		`<video controls width="720" height="405" preload="metadata"`,
		`<source src="/media/trace-walkthrough.mp4" type="video/mp4">`,
	} {
		if !strings.Contains(singlePostHTML, needle) {
			t.Fatalf("single post shortcode/format output missing %q:\n%s", needle, singlePostHTML)
		}
	}

	// =========================================================================
	// 3. Multisite Network Admin (`wp-admin/network/`)
	// =========================================================================
	// Non-Super-Admin is denied access to `/admin/network` with 403 Forbidden!
	forbidNetReq := httptest.NewRequest(http.MethodGet, "/admin/network", nil)
	forbidNetReq.Header.Set("X-Role", "site_admin")
	forbidNetRec := httptest.NewRecorder()
	panel.ServeHTTP(forbidNetRec, forbidNetReq)
	if forbidNetRec.Code != http.StatusForbidden {
		t.Fatalf("expected non-Super-Admin GET /admin/network to return 403, got %d", forbidNetRec.Code)
	}

	// Provision a sub-site `engineering` via `POST /admin/network/site-new`
	siteNewForm := url.Values{
		"_csrf":            {csrf},
		"slug":             {"engineering"},
		"title":            {"Engineering Sub-Site"},
		"language":         {"en_US"},
		"admin_email":      {"eng-lead@rawgo.dev"},
		"storage_quota_mb": {"1"},
	}
	siteNewReq := httptest.NewRequest(http.MethodPost, "/admin/network/site-new", strings.NewReader(siteNewForm.Encode()))
	siteNewReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	siteNewRec := httptest.NewRecorder()
	panel.ServeHTTP(siteNewRec, siteNewReq)
	if siteNewRec.Code != http.StatusSeeOther || !strings.Contains(siteNewRec.Header().Get("Location"), "/admin/network/sites") {
		t.Fatalf("POST /admin/network/site-new failed: %d %q", siteNewRec.Code, siteNewRec.Header().Get("Location"))
	}

	// Verify all 6 Network Admin screens render strict-CSP HTML AND `#wp-admin-bar-my-sites` is present!
	for _, netRoute := range []string{
		"/admin/network",
		"/admin/network/sites",
		"/admin/network/site-new",
		"/admin/network/site-info?id=engineering",
		"/admin/network/users",
		"/admin/network/themes",
		"/admin/network/plugins",
		"/admin/network/settings",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, netRoute, nil))
		assertStrictCSPAndAccessibleHTML(t, "GET "+netRoute, rec)
		if !strings.Contains(rec.Body.String(), `id="wp-admin-bar-my-sites"`) {
			t.Fatalf("%s missing #wp-admin-bar-my-sites toolbar menu", netRoute)
		}
	}

	// Sub-site `engineering` has its seeded "Hello Network!" post isolated from root site!
	engPosts := panel.ListContent("engineering", "post", "", "")
	if len(engPosts) != 1 || engPosts[0].Slug != "hello-network" {
		t.Fatalf("expected seeded Hello Network! post in sub-site engineering, got %+v", engPosts)
	}

	// Network-Activate `network-security-headers` plugin via `POST /admin/network/plugins` -> active on `engineering`!
	if panel.IsPluginActive("engineering", "network-security-headers") {
		t.Fatalf("expected plugin to be inactive on engineering before Network Activate")
	}
	netPlgForm := url.Values{
		"_csrf":       {csrf},
		"plugin_slug": {"network-security-headers"},
		"activate":    {"true"},
	}
	netPlgReq := httptest.NewRequest(http.MethodPost, "/admin/network/plugins", strings.NewReader(netPlgForm.Encode()))
	netPlgReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	netPlgRec := httptest.NewRecorder()
	panel.ServeHTTP(netPlgRec, netPlgReq)
	if netPlgRec.Code != http.StatusSeeOther || !panel.IsPluginActive("engineering", "network-security-headers") {
		t.Fatalf("expected Network Activate to activate plugin across sub-site engineering")
	}

	// Network-Disable a non-active theme via `POST /admin/network/themes` -> hidden from sub-site `ListInstalledThemes("engineering")`!
	allRootThemes := panel.ListInstalledThemes("")
	if len(allRootThemes) >= 2 {
		disabledCandidate := allRootThemes[len(allRootThemes)-1].ID
		netThForm := url.Values{
			"_csrf":    {csrf},
			"theme_id": {disabledCandidate},
			"enable":   {"false"},
		}
		netThReq := httptest.NewRequest(http.MethodPost, "/admin/network/themes", strings.NewReader(netThForm.Encode()))
		netThReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		netThRec := httptest.NewRecorder()
		panel.ServeHTTP(netThRec, netThReq)
		if netThRec.Code != http.StatusSeeOther {
			t.Fatalf("POST /admin/network/themes failed: %d", netThRec.Code)
		}
		for _, th := range panel.ListInstalledThemes("engineering") {
			if th.ID == disabledCandidate && th.ID != panel.ActiveThemeForTenant("engineering").ID {
				t.Fatalf("expected Network-Disabled theme %q to be excluded from sub-site engineering", disabledCandidate)
			}
		}
	}

	// Enforce Network Upload Settings (`max_upload_file_size_kb=1`, i.e., 1024 bytes) & Per-Site Quota!
	netSettingsForm := url.Values{
		"_csrf":                     {csrf},
		"network_name":              {"RawGo Cloud Network"},
		"network_admin_email":       {"architect@rawgo.dev"},
		"registration_mode":         {"blog"},
		"enable_upload_space_check": {"true"},
		"blog_upload_space_mb":      {"1"},
		"max_upload_file_size_kb":   {"1"},
		"upload_file_types":         {"png jpg webp svg"},
		"welcome_email":             {"Welcome!"},
		"first_post_content":        {"First post!"},
	}
	netSetReq := httptest.NewRequest(http.MethodPost, "/admin/network/settings", strings.NewReader(netSettingsForm.Encode()))
	netSetReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	netSetRec := httptest.NewRecorder()
	panel.ServeHTTP(netSetRec, netSetReq)
	if netSetRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/network/settings failed: %d", netSetRec.Code)
	}
	if err := panel.CheckSiteUploadQuota(ctx, "engineering", 2048); !errors.Is(err, admin.ErrPayloadTooLarge) {
		t.Fatalf("expected 2048 B upload to exceed network max_upload_file_size_kb=1, got %v", err)
	}
	if err := panel.CheckSiteUploadQuota(ctx, "engineering", int64(len(onePxPNG))); err != nil {
		t.Fatalf("expected 68 B PNG upload to pass sub-site quota check, got %v", err)
	}

	// Super Admin Site Switcher (`GET /admin?switch_site=engineering`) sets `rg_network_site=engineering` cookie!
	swRec := httptest.NewRecorder()
	panel.ServeHTTP(swRec, httptest.NewRequest(http.MethodGet, "/admin?switch_site=engineering", nil))
	if swRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on ?switch_site=engineering, got %d", swRec.Code)
	}
	var siteCookie *http.Cookie
	for _, ck := range swRec.Result().Cookies() {
		if ck.Name == "rg_network_site" && ck.Value == "engineering" {
			siteCookie = ck
		}
	}
	if siteCookie == nil {
		t.Fatalf("expected rg_network_site=engineering cookie on site switch")
	}
	engDashReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil)
	engDashReq.AddCookie(siteCookie)
	engDashRec := httptest.NewRecorder()
	panel.ServeHTTP(engDashRec, engDashReq)
	assertStrictCSPAndAccessibleHTML(t, "GET /admin/cms/post (switched to engineering)", engDashRec)
	if !strings.Contains(engDashRec.Body.String(), "Hello Network!") || strings.Contains(engDashRec.Body.String(), "Multimedia Compiler Field Showcase") {
		t.Fatalf("expected switched Super Admin Posts list to show only sub-site engineering posts")
	}
}
