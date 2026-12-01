package admin_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func buildTestZipArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%s): %v", name, err)
		}
		if _, err := fw.Write([]byte(body)); err != nil {
			t.Fatalf("zip.Write(%s): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestV13WordPressAppearanceAndPluginsParityAndStrictCSP(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	adminPr := &admin.Principal{
		ID:           "usr_admin_v13",
		Name:         "Ada Operator",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		BrandTitle: "RawGo WordPress Parity",
		SiteURL:    "http://example.test",
		DataDir:    dataDir,
		CSRFSecret: []byte("v13-wp-appearance-plugins-csrf-secret"),
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return adminPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	// Seed a post and page so previews, menus, and public site render real content.
	post, err := panel.SaveContent(ctx, adminPr, "post", "", admin.ContentInput{
		Title:  "Shortcode & Widget Dispatch",
		Slug:   "shortcode-dispatch",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Copyright [year] [site_badge]"}},
	})
	if err != nil {
		t.Fatalf("SaveContent post: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "post", post.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Publish post: %v", err)
	}

	// 1. Verify exact #adminmenu ordering: Appearance -> Plugins -> Users -> Tools -> Settings
	dashRec := httptest.NewRecorder()
	panel.ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	assertStrictCSPAndAccessibleHTML(t, "/admin", dashRec)
	dashHTML := dashRec.Body.String()

	idxAppearance := strings.Index(dashHTML, `id="menu-appearance"`)
	idxPlugins := strings.Index(dashHTML, `id="menu-plugins"`)
	idxUsers := strings.Index(dashHTML, `id="menu-users"`)
	idxTools := strings.Index(dashHTML, `id="menu-tools"`)
	idxSettings := strings.Index(dashHTML, `id="menu-settings"`)
	if !(idxAppearance > 0 && idxAppearance < idxPlugins && idxPlugins < idxUsers && idxUsers < idxTools && idxTools < idxSettings) {
		t.Fatalf("unexpected #adminmenu order: appearance=%d plugins=%d users=%d tools=%d settings=%d",
			idxAppearance, idxPlugins, idxUsers, idxTools, idxSettings)
	}
	for _, sub := range []string{
		`href="/admin/themes"><span>Themes</span>`,
		`href="/admin/site-editor"><span>Editor</span>`,
		`href="/admin/customize"><span>Customize</span>`,
		`href="/admin/widgets"><span>Widgets</span>`,
		`href="/admin/menus"><span>Menus</span>`,
		`href="/admin/patterns"><span>Patterns</span>`,
		`href="/admin/theme-editor"><span>Theme File Editor</span>`,
		`href="/admin/plugins"><span>Installed Plugins</span>`,
		`href="/admin/plugins/install"><span>Add New Plugin</span>`,
		`href="/admin/plugin-editor"><span>Plugin File Editor</span>`,
	} {
		if !strings.Contains(dashHTML, sub) {
			t.Fatalf("#adminmenu missing expected Native WordPress submenu %q", sub)
		}
	}

	// 2. Audit every V13 Appearance & Plugins screen for strict CSP, zero inline styles/handlers, and accessible <dialog closedby="any">
	v13Routes := []string{
		"/admin/themes",
		"/admin/themes/install",
		"/admin/themes/install?upload=1",
		"/admin/site-editor",
		"/admin/site-editor?template=stylebook",
		"/admin/customize",
		"/admin/widgets",
		"/admin/menus",
		"/admin/menus?action=locations",
		"/admin/menus?menu=new",
		"/admin/patterns",
		"/admin/theme-editor",
		"/admin/plugins",
		"/admin/plugins?plugin_status=active",
		"/admin/plugins?plugin_status=inactive",
		"/admin/plugins?plugin_status=mustuse",
		"/admin/plugins?plugin_status=dropins",
		"/admin/plugins/install",
		"/admin/plugins/install?upload=1",
		"/admin/plugins/settings/rawpress-seo",
		"/admin/plugin-editor",
	}
	for _, route := range v13Routes {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		assertStrictCSPAndAccessibleHTML(t, route, rec)
	}

	// Verify 1:1 Native WordPress DOM landmarks on /admin/themes, /admin/menus, and /admin/plugins
	menusRec := httptest.NewRecorder()
	panel.ServeHTTP(menusRec, httptest.NewRequest(http.MethodGet, "/admin/menus", nil))
	for _, want := range []string{
		`class="button-controls wp-clearfix"`,
		`<span class="list-controls"><button type="button" class="button-link select-all" data-rg-select-all-menu="true">Select All</button></span> <span class="add-to-menu">`,
	} {
		if !strings.Contains(menusRec.Body.String(), want) {
			t.Fatalf("/admin/menus missing separated Select All / Add to Menu controls %s", want)
		}
	}
	cssRec := httptest.NewRecorder()
	panel.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/admin/assets/admin.css", nil))
	for _, wantCSS := range []string{
		`#menu-settings-column .button-controls`,
		`#menu-settings-column .button-controls .add-to-menu`,
		`margin-inline-start: auto;`,
	} {
		if !strings.Contains(cssRec.Body.String(), wantCSS) {
			t.Fatalf("admin.css missing Menus button-controls alignment rule %q", wantCSS)
		}
	}

	thRec := httptest.NewRecorder()
	panel.ServeHTTP(thRec, httptest.NewRequest(http.MethodGet, "/admin/themes", nil))
	for _, want := range []string{
		`class="theme-browser rendered"`,
		`class="theme active"`,
		`<span>Active:</span>`,
		`class="more-details"`,
		`class="theme add-new-theme"`,
		`class="rg-wp-theme-modal"`,
	} {
		if !strings.Contains(thRec.Body.String(), want) {
			t.Fatalf("/admin/themes missing Native WordPress anatomy %s", want)
		}
	}

	plgRec := httptest.NewRecorder()
	panel.ServeHTTP(plgRec, httptest.NewRequest(http.MethodGet, "/admin/plugins", nil))
	for _, want := range []string{
		`wp-list-table widefat plugins`,
		`<tr class="active"`,
		`<tr class="inactive"`,
		`class="plugin-update-tr`,
		`View details`,
		`Enable auto-updates`,
	} {
		if !strings.Contains(plgRec.Body.String(), want) {
			t.Fatalf("/admin/plugins missing Native WordPress anatomy %s", want)
		}
	}

	// 3. Themes Lifecycle: Catalog install, .zip Upload Theme, Activation, Auto-Update, Active Delete Guard
	catTheme, err := panel.InstallCatalogTheme(ctx, adminPr, "twentytwentyfive-clean")
	if err != nil || catTheme.ID != "twentytwentyfive-clean" {
		t.Fatalf("InstallCatalogTheme: err=%v th=%+v", err, catTheme)
	}

	zipBytes := buildTestZipArchive(t, map[string]string{
		"aurora-press/style.css": "/*\nTheme Name: Aurora Press\nAuthor: Indie Foundry\nVersion: 1.4.0\nDescription: Uploaded custom block theme.\nTags: blog, custom-colors\n*/\n.aurora-hero { padding: 2rem; }\n",
		"aurora-press/theme.json": `{"version":3,"settings":{"layout":{"contentSize":"710px"}}}`,
	})
	upTheme, err := panel.InstallUploadedThemeBundle(ctx, adminPr, "aurora-press.zip", zipBytes)
	if err != nil || upTheme.ID != "aurora-press" || upTheme.Version != "1.4.0" {
		t.Fatalf("InstallUploadedThemeBundle: err=%v th=%+v", err, upTheme)
	}
	if gs := panel.GetThemeGlobalStyles("", "aurora-press"); gs.ContentSize != "710px" {
		t.Fatalf("expected uploaded theme.json contentSize=710px, got %q", gs.ContentSize)
	}
	if _, err := panel.ActivateThemeForTenant(ctx, adminPr, "aurora-press"); err != nil {
		t.Fatalf("ActivateThemeForTenant: %v", err)
	}
	if err := panel.DeleteInstalledTheme(ctx, adminPr, "aurora-press"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected deleting active theme to return ErrConflict, got %v", err)
	}
	if err := panel.DeleteInstalledTheme(ctx, adminPr, "twentytwentyfive-clean"); err != nil {
		t.Fatalf("DeleteInstalledTheme inactive: %v", err)
	}

	// 4. Live Customizer Draft vs Publish + Strict-CSP Additional CSS Guard
	if _, err := panel.SaveCustomizerChangeset(ctx, adminPr, admin.CustomizerChangeset{
		ThemeID:       "aurora-press",
		AdditionalCSS: "@import url('https://evil.example/exfil.css');",
	}, true); err == nil {
		t.Fatal("expected @import/url() in AdditionalCSS to be rejected")
	}
	if _, err := panel.SaveCustomizerChangeset(ctx, adminPr, admin.CustomizerChangeset{
		ThemeID:           "aurora-press",
		SiteTitle:         "Draft Title Only",
		DisplayHeaderText: true,
		AdditionalCSS:     ".draft-only-rule { letter-spacing: 0.04em; }",
	}, false); err != nil {
		t.Fatalf("SaveCustomizerChangeset draft: %v", err)
	}
	if liveCSS := panel.CompileTenantThemeCSS("", "aurora-press", false); strings.Contains(liveCSS, ".draft-only-rule") {
		t.Fatal("draft AdditionalCSS leaked into published theme.css")
	}
	if _, err := panel.SaveCustomizerChangeset(ctx, adminPr, admin.CustomizerChangeset{
		ThemeID:           "aurora-press",
		SiteTitle:         "Aurora Journal",
		Tagline:           "Zero-Dependency Publishing",
		DisplayHeaderText: true,
		AdditionalCSS:     ".published-customizer-rule { border-radius: 4px; }",
	}, true); err != nil {
		t.Fatalf("SaveCustomizerChangeset publish: %v", err)
	}

	// 5. Menus (Nested Hierarchy + Manage Locations + AutoAddPages) & Widgets (Active + Inactive)
	if _, err := panel.SaveNavigationMenuFull(ctx, adminPr, admin.NavigationMenu{
		Location:     "primary",
		Slug:         "primary",
		Title:        "Main Masthead",
		AutoAddPages: true,
		Locations:    []string{"primary"},
		Items: []admin.MenuItem{
			{ID: "m_home", Label: "Home", URL: "/", Depth: 0},
			{ID: "m_sub", Label: "Dispatches", URL: "/posts/shortcode-dispatch", Depth: 1},
		},
	}); err != nil {
		t.Fatalf("SaveNavigationMenuFull: %v", err)
	}
	aboutPage, err := panel.SaveContent(ctx, adminPr, "page", "", admin.ContentInput{
		Title:  "About Aurora",
		Slug:   "about-aurora",
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "About our editorial desk."}},
	})
	if err != nil {
		t.Fatalf("SaveContent page: %v", err)
	}
	if _, err := panel.TransitionContent(ctx, adminPr, "page", aboutPage.ID, admin.StatusPublished, nil); err != nil {
		t.Fatalf("Publish page: %v", err)
	}
	resolvedMenu, ok := panel.ResolveMenuForLocation("", "primary")
	if !ok || len(resolvedMenu.Items) != 2 || len(resolvedMenu.Items[0].Children) != 1 || resolvedMenu.Items[1].Label != "About Aurora" {
		t.Fatalf("expected nested child + AutoAddPages page in primary menu, got %+v", resolvedMenu)
	}

	wdg, err := panel.AddWidgetInstance(ctx, adminPr, "footer-3", "text", "Colophon Note", "Printed in pure Go.", 5, "")
	if err != nil {
		t.Fatalf("AddWidgetInstance: %v", err)
	}
	if err := panel.MoveWidgetInstance(ctx, adminPr, wdg.ID, "inactive", 0); err != nil {
		t.Fatalf("MoveWidgetInstance to inactive: %v", err)
	}
	if err := panel.MoveWidgetInstance(ctx, adminPr, wdg.ID, "footer-3", 0); err != nil {
		t.Fatalf("Restore widget from inactive: %v", err)
	}

	// 6. Plugins Lifecycle: Hello RawGo proverb, WP 6.5+ RequiresPlugins dependencies, Upload Plugin .zip, Public Site hooks
	if _, err := panel.ActivatePlugin(ctx, adminPr, "hello-rawgo"); err != nil {
		t.Fatalf("ActivatePlugin hello-rawgo: %v", err)
	}
	dashWithProverb := httptest.NewRecorder()
	panel.ServeHTTP(dashWithProverb, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if !strings.Contains(dashWithProverb.Body.String(), `class="rg-hello-rawgo-proverb"`) {
		t.Fatal("expected Hello RawGo proverb notice on /admin when active")
	}
	if _, err := panel.DeactivatePlugin(ctx, adminPr, "hello-rawgo"); err != nil {
		t.Fatalf("DeactivatePlugin hello-rawgo: %v", err)
	}
	recentList, recentCounts := panel.ListPlugins("", "recently_activated", "")
	if recentCounts.RecentlyActive != 1 || len(recentList) != 1 || recentList[0].Slug != "hello-rawgo" {
		t.Fatalf("expected hello-rawgo in Recently Active list, got counts=%+v list=%+v", recentCounts, recentList)
	}

	// Install catalog plugin with RequiresPlugins: ["editorial-shortcodes"]
	if _, err := panel.InstallCatalogPlugin(ctx, adminPr, "newsletter-cta-pack"); err != nil {
		t.Fatalf("InstallCatalogPlugin newsletter-cta-pack: %v", err)
	}
	if _, err := panel.ActivatePlugin(ctx, adminPr, "newsletter-cta-pack"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected ActivatePlugin with inactive dependency to return ErrConflict, got %v", err)
	}
	if _, err := panel.ActivatePlugin(ctx, adminPr, "editorial-shortcodes"); err != nil {
		t.Fatalf("ActivatePlugin editorial-shortcodes: %v", err)
	}
	if _, err := panel.ActivatePlugin(ctx, adminPr, "newsletter-cta-pack"); err != nil {
		t.Fatalf("ActivatePlugin newsletter-cta-pack after dependency active: %v", err)
	}
	if _, err := panel.DeactivatePlugin(ctx, adminPr, "editorial-shortcodes"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected DeactivatePlugin on required dependency to return ErrConflict, got %v", err)
	}

	// Upload custom .zip plugin via multipart POST /admin/plugins/install
	csrf := panel.IssueCSRFToken(adminPr)
	pluginZip := buildTestZipArchive(t, map[string]string{
		"custom-banner/plugin.json": `{"slug":"custom-banner","name":"Custom Top Banner","version":"1.0.2","author":"Ops Team","description":"Uploaded zip plugin","menu_title":"Top Banner","public_banner":"Live from uploaded plugin!"}`,
		"custom-banner/README.md":   "# Custom Top Banner\n",
	})
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("_csrf", csrf)
	_ = mw.WriteField("_intent", "upload_plugin")
	fw, _ := mw.CreateFormFile("pluginzip", "custom-banner.zip")
	_, _ = fw.Write(pluginZip)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/plugins/install", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	panel.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/plugins/install upload expected 303, got %d: %s", upRec.Code, upRec.Body.String())
	}
	if _, err := panel.ActivatePlugin(ctx, adminPr, "custom-banner"); err != nil {
		t.Fatalf("ActivatePlugin custom-banner: %v", err)
	}
	if err := panel.DeletePlugin(ctx, adminPr, "custom-banner"); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected DeletePlugin on active plugin to return ErrConflict, got %v", err)
	}

	// Verify PublicSiteHandler reflects: Customizer SiteTitle + Additional CSS, Footer Widget, Nested Menu + AutoAddPage, SEO <meta>, Banner, and Shortcode expansion!
	pubHandler := panel.PublicSiteHandler(admin.PublicSiteOptions{})
	pubCSSRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(pubCSSRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if !strings.Contains(pubCSSRec.Body.String(), ".published-customizer-rule") || !strings.Contains(pubCSSRec.Body.String(), ".rg-plugin-site-badge") {
		t.Fatalf("expected /assets/theme.css to include published Customizer CSS and active plugin CSS, got:\n%s", pubCSSRec.Body.String())
	}

	pubPostRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(pubPostRec, httptest.NewRequest(http.MethodGet, "/posts/shortcode-dispatch", nil))
	pubHTML := pubPostRec.Body.String()
	for _, want := range []string{
		`Aurora Journal`,
		`property="og:site_name"`,
		`Live from uploaded plugin!`,
		`Verified Zero-Dependency Publication`,
		`Printed in pure Go.`,
		`About Aurora`,
	} {
		if !strings.Contains(pubHTML, want) {
			t.Fatalf("public post HTML missing expected Appearance/Plugin output %q", want)
		}
	}

	// 7. Verify state persistence across cold Panel restart
	reloaded, err := admin.New(admin.Config{
		DataDir:              dataDir,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("reload admin.New: %v", err)
	}
	if got := reloaded.ActiveThemeForTenant("").ID; got != "aurora-press" {
		t.Fatalf("expected reloaded active theme aurora-press, got %q", got)
	}
	if !reloaded.IsPluginActive("", "custom-banner") || !reloaded.IsPluginActive("", "newsletter-cta-pack") {
		t.Fatal("expected activated plugins to persist across restart")
	}
}
