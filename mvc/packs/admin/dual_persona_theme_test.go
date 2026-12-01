package admin_test

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	adminpack "github.com/ericsonweah/rawgo/mvc/packs/admin"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/css"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/view"
)

type shopCatalogProps struct {
	Heading  string
	Featured string
	Price    string
}

func TestDualPersonaUnifiedMVCAndCMSThemingWorkflow(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "Nordic Commerce & Editorial")
	cfg.Set("APP_SECRET", "dual-persona-mvc-admin-secret-key-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	// 1. Developer Persona: Define Parent + Child fs.FS themes (simulating embed.FS)
	parentFS := fstest.MapFS{
		"theme.json": &fstest.MapFile{Data: []byte(`{
  "$schema": "https://schemas.wp.org/trunk/theme.json",
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "nordic-base",
    "title": "Nordic Base",
    "version": "1.0.0",
    "palette_tone": "light",
    "tokens": {
      "shared": {
        "--raw-font-sans": "Inter, system-ui, sans-serif",
        "--raw-radius-md": "0.5rem"
      },
      "light": {
        "--raw-bg": "#ffffff",
        "--raw-surface": "#f8fafc",
        "--raw-text": "#0f172a",
        "--raw-muted": "#475569",
        "--raw-primary": "#0369a1",
        "--raw-primary-hover": "#075985",
        "--raw-border": "#cbd5e1"
      },
      "dark": {
        "--raw-bg": "#0b0f19",
        "--raw-surface": "#111827",
        "--raw-text": "#f8fafc",
        "--raw-muted": "#cbd5e1",
        "--raw-primary": "#38bdf8",
        "--raw-primary-hover": "#7dd3fc",
        "--raw-border": "#64748b"
      }
    }
  }
}`)},
		"style.css": &fstest.MapFile{Data: []byte("@layer components { .nordic-parent-shell { border-radius: var(--raw-radius-md); } }\n")},
		"parts/header.html": &fstest.MapFile{Data: []byte(`<header class="wp-block-template-header" data-origin="nordic-parent-header"><div class="wp-block-header-inner"><a href="{{home_url}}">{{site_title}}</a><nav aria-label="Primary">{{nav_primary}}</nav></div></header>`)},
		"parts/footer.html": &fstest.MapFile{Data: []byte(`<footer class="wp-block-template-footer" data-origin="nordic-parent-footer">{{footer_widgets}}<div class="wp-block-footer-inner"><span>{{footer_credit}}</span></div></footer>`)},
	}

	childFS := fstest.MapFS{
		"theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "nordic-boutique",
    "title": "Nordic Boutique Child",
    "version": "1.2.0",
    "parent": "nordic-base",
    "palette_tone": "light",
    "tokens": {
      "light": {
        "--raw-primary": "#0f766e",
        "--raw-primary-hover": "#115e59"
      }
    }
  }
}`)},
		"style.css": &fstest.MapFile{Data: []byte("@layer components { .boutique-hero-badge { color: var(--raw-primary); } }\n")},
		// Child overrides header.html while inheriting parts/footer.html from nordic-base!
		"parts/header.html": &fstest.MapFile{Data: []byte(`<header class="wp-block-template-header" data-origin="nordic-child-header"><div class="wp-block-header-inner"><strong>{{site_title}}</strong><span>{{site_tagline}}</span><nav aria-label="Primary">{{nav_primary}}</nav></div></header>`)},
		"components/callout.blade.html": &fstest.MapFile{Data: []byte(`<section class="boutique-callout"><h2>{{ $heading }}</h2><div class="boutique-callout-body">{!! $slot !!}</div></section>`)},
	}

	pack := adminpack.New(adminpack.Options{
		BrandTitle:    "Nordic Commerce & Editorial",
		Prefix:        "/admin",
		ThemeFS:       mapFSMountHelper{"nordic-base": parentFS, "nordic-boutique": childFS}.toFSMap(),
		ActiveThemeID: "nordic-boutique",
		AppThemeOverrides: rawadmin.ThemeAppOverrides{
			SharedTokens: map[string]string{
				"--raw-brand-pill": "9999px",
			},
			AdditionalCSS: ".mvc-app-override-chip { border-radius: var(--raw-brand-pill); }",
		},
		WhiteLabel: rawadmin.AdminWhiteLabelConfig{
			BrandTitle:        "Nordic Agency OS",
			LogoMonogram:      "NA",
			PrimaryColor:      "#0f766e",
			PrimaryHoverColor: "#115e59",
			ChromeBg:          "#0f172a",
			FooterLeftText:    "Operated by Nordic Digital Agency",
			HideRawGoBranding: true,
		},
		MountPublicSite:     true,
		PublicSitePrefix:    "/",
		PublicSiteLogoutURL: "/logout",
	})

	principals := map[string]*security.Principal{
		"u_editor": {
			ID:    "u_editor",
			Roles: []string{"administrator"},
			Attributes: map[string]string{
				"name": "Freja SiteOwner",
			},
		},
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			return principals[userID], nil
		},
	})
	if err != nil {
		t.Fatalf("core.New failed: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start failed: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// Developer registers a strongly-typed MVC view extending the unified 'theme/layout' shell
	// and using the child theme's <x-callout> slot component!
	if err := app.Views.RegisterPage("shop/catalog", `@extends('theme/layout')
@section('content')
<article class="shop-mvc-route">
  <x-callout :heading="$Data.Heading">
    <p class="shop-featured-item">{{ $Data.Featured }} — {{ $Data.Price }}</p>
  </x-callout>
  <form method="post" action="/shop/cart" class="shop-cart-form">
    <input type="hidden" name="_csrf" value="{{ $CSRFToken }}">
    <button type="submit" class="wp-site-btn">Add to Bag</button>
  </form>
</article>
@endsection`); err != nil {
		t.Fatalf("RegisterPage failed: %v", err)
	}
	shopView := view.Define[shopCatalogProps]("shop/catalog")

	app.Router.Get("/shop", func(w http.ResponseWriter, r *http.Request) {
		if err := adminpack.RenderTypedThemeView(pack, w, r, http.StatusOK, shopView, "Shop Catalog", shopCatalogProps{
			Heading:  "Winter Wool Collection",
			Featured: "Fjord Merino Coat",
			Price:    "$340",
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})

	// Seed CMS Menu, Sidebar Widget, and Published Post via Admin Panel
	adminPr := &rawadmin.Principal{ID: "u_editor", Name: "Freja SiteOwner", Roles: []string{"administrator"}, IsSuperAdmin: true}
	_, err = pack.Panel.SaveMenu(ctx, adminPr, "primary", "Main Navigation", []rawadmin.MenuItem{
		{ID: "m1", Label: "Home", URL: "/"},
		{ID: "m2", Label: "Boutique Shop", URL: "/shop"},
	})
	if err != nil {
		t.Fatalf("SaveMenu failed: %v", err)
	}
	_, err = pack.Panel.AddWidgetInstance(ctx, adminPr, "primary-sidebar", "text", "Free Nordic Shipping", "Orders over $150 ship carbon-neutral.", 0, "")
	if err != nil {
		t.Fatalf("AddWidgetInstance failed: %v", err)
	}

	post, err := pack.Panel.SaveContent(ctx, adminPr, "post", "", rawadmin.ContentInput{
		Title:         "Launch Announcement",
		Slug:          "launch-announcement",
		Status:        rawadmin.StatusPublished,
		CommentStatus: "open",
		Blocks: []rawadmin.ContentBlock{
			{Type: "paragraph", Text: "Welcome to our unified RawGo storefront and editorial journal."},
		},
	})
	if err != nil || post.ID == "" {
		t.Fatalf("SaveContent post failed: %v", err)
	}

	// 2. Verify Unified Rendering across Custom MVC Route (/shop) AND CMS Route (/posts/launch-announcement)
	shopRec := httptest.NewRecorder()
	app.ServeHTTP(shopRec, httptest.NewRequest(http.MethodGet, "/shop", nil))
	if shopRec.Code != http.StatusOK {
		t.Fatalf("GET /shop status=%d body=%s", shopRec.Code, shopRec.Body.String())
	}
	shopHTML := shopRec.Body.String()

	cmsRec := httptest.NewRecorder()
	app.ServeHTTP(cmsRec, httptest.NewRequest(http.MethodGet, "/posts/launch-announcement", nil))
	if cmsRec.Code != http.StatusOK {
		t.Fatalf("GET /posts/launch-announcement status=%d body=%s", cmsRec.Code, cmsRec.Body.String())
	}
	cmsHTML := cmsRec.Body.String()

	// Both surfaces MUST share child header, parent footer, primary menu, sidebar widget, and zero inline style=
	for label, doc := range map[string]string{"MVC /shop": shopHTML, "CMS /posts/launch-announcement": cmsHTML} {
		for _, want := range []string{
			`data-origin="nordic-child-header"`,
			`data-origin="nordic-parent-footer"`,
			`href="/shop"`,
			`Boutique Shop`,
			`Free Nordic Shipping`,
			`/assets/theme.css?theme=nordic-boutique&amp;ver=`,
			`<meta name="color-scheme"`,
		} {
			if !strings.Contains(doc, want) {
				t.Fatalf("%s missing unified theme fragment %q:\n%s", label, want, doc)
			}
		}
		if strings.Contains(doc, " style=") {
			t.Fatalf("%s violated strict CSP (found inline style= attribute)", label)
		}
	}
	if !strings.Contains(shopHTML, "Fjord Merino Coat — $340") || !strings.Contains(shopHTML, `class="boutique-callout"`) {
		t.Fatalf("MVC /shop missing typed props or child theme <x-callout> slot component:\n%s", shopHTML)
	}

	// 3. Verify Authenticated #wpadminbar on /shop AND Unified CSRF Form Submission on CMS Comment Endpoint!
	editorBearer, err := app.TokenSigner.Sign("u_editor", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	authShopReq := httptest.NewRequest(http.MethodGet, "/shop", nil)
	authShopReq.Header.Set("Authorization", "Bearer "+editorBearer)
	authShopRec := httptest.NewRecorder()
	app.ServeHTTP(authShopRec, authShopReq)
	if !strings.Contains(authShopRec.Body.String(), `id="wpadminbar"`) {
		t.Fatalf("expected #wpadminbar on MVC /shop for authenticated editor")
	}

	// Extract CSRF cookie + hidden _csrf input from CMS post page and POST a comment through core CSRF middleware!
	var csrfCookie *http.Cookie
	for _, c := range cmsRec.Result().Cookies() {
		if c.Name == "rawgo_csrf" {
			csrfCookie = c
		}
	}
	if csrfCookie == nil {
		t.Fatalf("expected rawgo_csrf cookie on GET /posts/launch-announcement")
	}
	csrfFieldVal := extractHiddenInputValue(cmsHTML, "_csrf")
	if csrfFieldVal == "" {
		t.Fatalf("expected BREACH-masked _csrf hidden field in CMS comment form")
	}
	form := url.Values{
		"_csrf":        {csrfFieldVal},
		"author_name":  {"Astrid Reader"},
		"author_email": {"astrid@example.com"},
		"body":         {"Seamless MVC and CMS integration!"},
	}
	cmtReq := httptest.NewRequest(http.MethodPost, "/posts/launch-announcement/comments", strings.NewReader(form.Encode()))
	cmtReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cmtReq.AddCookie(csrfCookie)
	cmtRec := httptest.NewRecorder()
	app.ServeHTTP(cmtRec, cmtReq)
	if cmtRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /posts/launch-announcement/comments through MVC CSRF middleware failed (%d): %s", cmtRec.Code, cmtRec.Body.String())
	}

	// 4. Verify /assets/theme.css serves 5-layer cascade (200 OK + ETag + 304 Not Modified, NOT 404!)
	cssRec1 := httptest.NewRecorder()
	app.ServeHTTP(cssRec1, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if cssRec1.Code != http.StatusOK {
		t.Fatalf("GET /assets/theme.css status=%d", cssRec1.Code)
	}
	cssBody1 := cssRec1.Body.String()
	for _, wantCSS := range []string{
		"@layer reset, tokens, base, themes, layout, components, utilities, overrides;",
		"--raw-primary-light: #0f766e;",      // Layer 3 Child overrides Layer 2 Parent (#0369a1)
		"--raw-font-sans: Inter, system-ui",  // Inherited from Layer 2 Parent!
		"--raw-brand-pill: 9999px;",          // Layer 4 App Override!
		".nordic-parent-shell",               // Layer 2 Parent style.css
		".boutique-hero-badge",               // Layer 3 Child style.css
		".mvc-app-override-chip",             // Layer 4 App AdditionalCSS
	} {
		if !strings.Contains(cssBody1, wantCSS) {
			t.Fatalf("/assets/theme.css missing %q:\n%s", wantCSS, cssBody1)
		}
	}
	etag1 := cssRec1.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil)
	req304.Header.Set("If-None-Match", etag1)
	rec304 := httptest.NewRecorder()
	app.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified on /assets/theme.css, got %d", rec304.Code)
	}

	// 5. Non-Technical Persona: Save Customizer DRAFT -> verify live /shop & /assets/theme.css are untouched while authorized preview sees draft!
	_, err = pack.Panel.SaveCustomizerChangeset(ctx, adminPr, rawadmin.CustomizerChangeset{
		ThemeID:          "nordic-boutique",
		PrimaryColor:     "#7c2d12",
		FooterCreditText: "Draft Holiday Campaign Footer",
		AdditionalCSS:    ".draft-holiday-ribbon { border-width: 2px; }",
	}, false) // publish = false (DRAFT!)
	if err != nil {
		t.Fatalf("SaveCustomizerChangeset (draft) failed: %v", err)
	}

	liveCSSDuringDraft := httptest.NewRecorder()
	app.ServeHTTP(liveCSSDuringDraft, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if strings.Contains(liveCSSDuringDraft.Body.String(), "#7c2d12") || strings.Contains(liveCSSDuringDraft.Body.String(), ".draft-holiday-ribbon") {
		t.Fatalf("unpublished Customizer draft leaked into live /assets/theme.css!")
	}

	// Authorized Customizer preview on BOTH /assets/theme.css?draft=1 and MVC /shop?customize_preview=1&draft=1!
	draftCSSReq := httptest.NewRequest(http.MethodGet, "/assets/theme.css?theme=nordic-boutique&draft=1", nil)
	draftCSSReq.Header.Set("Authorization", "Bearer "+editorBearer)
	draftCSSRec := httptest.NewRecorder()
	app.ServeHTTP(draftCSSRec, draftCSSReq)
	if !strings.Contains(draftCSSRec.Body.String(), "#7c2d12") || !strings.Contains(draftCSSRec.Body.String(), ".draft-holiday-ribbon") {
		t.Fatalf("authorized Customizer draft CSS preview missing draft changes:\n%s", draftCSSRec.Body.String())
	}
	if !strings.Contains(draftCSSRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected private, no-store on draft CSS preview, got %q", draftCSSRec.Header().Get("Cache-Control"))
	}

	draftShopReq := httptest.NewRequest(http.MethodGet, "/shop?customize_preview=1&draft=1&theme=nordic-boutique", nil)
	draftShopReq.Header.Set("Authorization", "Bearer "+editorBearer)
	draftShopRec := httptest.NewRecorder()
	app.ServeHTTP(draftShopRec, draftShopReq)
	if !strings.Contains(draftShopRec.Body.String(), "Draft Holiday Campaign Footer") || !strings.Contains(draftShopRec.Body.String(), "draft=1") {
		t.Fatalf("expected MVC /shop Customizer preview to reflect draft footer & draft=1 stylesheet:\n%s", draftShopRec.Body.String())
	}

	// 6. Non-Technical Persona: PUBLISH Customizer -> verify instant atomic invalidation across BOTH /shop and CMS /!
	_, err = pack.Panel.SaveCustomizerChangeset(ctx, adminPr, rawadmin.CustomizerChangeset{
		ThemeID:          "nordic-boutique",
		PrimaryColor:     "#7c2d12",
		FooterCreditText: "Published Winter Edition 2026",
		AdditionalCSS:    ".published-winter-ribbon { border-width: 2px; }",
	}, true)
	if err != nil {
		t.Fatalf("SaveCustomizerChangeset (publish) failed: %v", err)
	}

	pubCSSRec := httptest.NewRecorder()
	app.ServeHTTP(pubCSSRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if pubCSSRec.Header().Get("ETag") == etag1 || !strings.Contains(pubCSSRec.Body.String(), "#7c2d12") || !strings.Contains(pubCSSRec.Body.String(), ".published-winter-ribbon") {
		t.Fatalf("expected instant atomic update on /assets/theme.css after Customizer publish")
	}
	pubShopRec := httptest.NewRecorder()
	app.ServeHTTP(pubShopRec, httptest.NewRequest(http.MethodGet, "/shop", nil))
	pubHomeRec := httptest.NewRecorder()
	app.ServeHTTP(pubHomeRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(pubShopRec.Body.String(), "Published Winter Edition 2026") || !strings.Contains(pubHomeRec.Body.String(), "Published Winter Edition 2026") {
		t.Fatalf("expected published Customizer footer on both /shop and /")
	}

	// 7. Export customized theme back to Git directory via core Operation & verify round-trip with primitives/css!
	exportGitDir := filepath.Join(t.TempDir(), "nordic-boutique-git")
	_, err = app.ExecuteOperation(ctx, "admin.theme.export_zip", map[string]any{
		"theme_id":   "nordic-boutique",
		"output_dir": exportGitDir,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(admin.theme.export_zip) failed: %v", err)
	}
	loadedPkg, err := css.LoadThemeDir(exportGitDir)
	if err != nil {
		t.Fatalf("css.LoadThemeDir on exported Git directory failed: %v", err)
	}
	if loadedPkg.Manifest.RawGo.Parent != "nordic-base" || loadedPkg.Manifest.RawGo.Tokens.Light["--raw-primary"] != "#7c2d12" {
		t.Fatalf("exported theme.json did not preserve parent or published primary token: %+v", loadedPkg.Manifest)
	}
	if _, err := os.Stat(filepath.Join(exportGitDir, "parts", "header.html")); err != nil {
		t.Fatalf("expected exported parts/header.html: %v", err)
	}

	// 8. Verify Admin Back-Office White-Labeling on /admin
	adminDashReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	adminDashReq.Header.Set("Authorization", "Bearer "+editorBearer)
	adminDashRec := httptest.NewRecorder()
	app.ServeHTTP(adminDashRec, adminDashReq)
	if adminDashRec.Code != http.StatusOK {
		t.Fatalf("GET /admin status=%d", adminDashRec.Code)
	}
	adminHTML := adminDashRec.Body.String()
	if !strings.Contains(adminHTML, "Nordic Agency OS") || !strings.Contains(adminHTML, "Operated by Nordic Digital Agency") || !strings.Contains(adminHTML, "/admin/assets/admin-theme.css") {
		t.Fatalf("expected white-labeled Admin UI on /admin:\n%s", adminHTML)
	}
	if strings.Contains(adminHTML, " style=") {
		t.Fatalf("/admin violated strict CSP (inline style= attribute)")
	}
}

func TestLayoutAsThemeAutoDiscoveryPinnedRoutesCMSUnificationAndSQLitePersistence(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	// Developer authors TWO Blade themes in embedded ViewsFS ("resources/views/layouts/themes/"):
	// 1. Tier 1 Single-File Theme: MyFirstTheme.blade.html (with @theme docblock + <style @themeStyle> + @themeHead/@themeMenu/@themeBodyOpen)
	// 2. Tier 2 Sidecar Theme: EditorialDark.blade.html + EditorialDark.theme.json
	embeddedViews := fstest.MapFS{
		"resources/views/layouts/themes/MyFirstTheme.blade.html": &fstest.MapFile{Data: []byte(`{{--
@theme
Title: My First Blade Theme
Description: Zero-ceremony single-file Blade theme
Palette: light
--}}
<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  @themeHead
  <style @themeStyle>
    @layer components {
      .my-first-shell { border-inline-start: 4px solid var(--raw-primary); }
    }
  </style>
  <title>{{ $Title }}</title>
</head>
<body class="my-first-shell">
  @themeBodyOpen
  <header class="my-first-hdr"><nav aria-label="Primary">@themeMenu('primary')</nav></header>
  <main id="wp--skip-link--target">@yield('content')</main>
  <aside class="my-first-widgets">@themeWidgets('primary-sidebar')</aside>
</body>
</html>`)},
		"resources/views/layouts/themes/EditorialDark.blade.html": &fstest.MapFile{Data: []byte(`<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  @themeHead
  <title>{{ $Title }}</title>
</head>
<body class="editorial-dark-shell">
  @themeBodyOpen
  <header class="editorial-dark-hdr"><nav aria-label="Primary">@themeMenu('primary')</nav></header>
  <main id="wp--skip-link--target">@yield('content')</main>
</body>
</html>`)},
		"resources/views/layouts/themes/EditorialDark.theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "editorial-dark",
    "title": "Editorial Dark",
    "palette_tone": "dark",
    "tokens": {
      "dark": {
        "--raw-bg": "#090d16",
        "--raw-text": "#f8fafc",
        "--raw-primary": "#38bdf8"
      }
    }
  }
}`)},
		// Dynamic route page follows active theme (@extends('layouts.theme'))
		"resources/views/pages/dashboard.blade.html": &fstest.MapFile{Data: []byte(`@extends('layouts.theme')
@section('content')
<section class="mvc-dynamic-page"><h1>{{ $Title }}</h1></section>
@endsection`)},
		// Pinned route page always uses MyFirstTheme (@extends('layouts.themes.MyFirstTheme'))
		"resources/views/pages/landing.blade.html": &fstest.MapFile{Data: []byte(`@extends('layouts.themes.MyFirstTheme')
@section('content')
<section class="mvc-pinned-landing"><h1>Pinned Campaign</h1></section>
@endsection`)},
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "Unified Blade Studio")
	cfg.Set("APP_SECRET", "layout-as-theme-unified-secret-2026")
	cfg.Set("DATA_DIR", dataDir)

	pack := adminpack.New(adminpack.Options{
		BrandTitle:      "Unified Blade Studio",
		Prefix:          "/admin",
		ActiveThemeID:   "MyFirstTheme",
		MountPublicSite: true,
	})

	app, err := core.New(core.Options{
		Config:     cfg,
		ViewsFS:    embeddedViews,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}

	app.Router.Get("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		_ = pack.RenderThemeView(w, r, http.StatusOK, "pages/dashboard", "Member Dashboard", nil)
	})
	app.Router.Get("/landing", func(w http.ResponseWriter, r *http.Request) {
		_ = pack.RenderThemeView(w, r, http.StatusOK, "pages/landing", "Campaign Landing", nil)
	})

	adminPr := &rawadmin.Principal{ID: "u_owner", Name: "Owner", Roles: []string{"administrator"}, IsSuperAdmin: true}
	_, _ = pack.Panel.SaveMenu(ctx, adminPr, "primary", "Top Nav", []rawadmin.MenuItem{
		{ID: "nav1", Label: "Dashboard", URL: "/dashboard"},
	})
	_, _ = pack.Panel.SaveContent(ctx, adminPr, "post", "", rawadmin.ContentInput{
		Title:  "Blade CMS Story",
		Slug:   "blade-cms-story",
		Status: rawadmin.StatusPublished,
		Blocks: []rawadmin.ContentBlock{{Type: "paragraph", Text: "CMS rendered inside MyFirstTheme.blade.html!"}},
	})

	// 1. Verify BOTH MyFirstTheme and EditorialDark were auto-discovered into Admin -> Appearance -> Themes!
	installed := pack.Panel.ListInstalledThemes("")
	foundFirst, foundDark := false, false
	for _, th := range installed {
		if th.ID == "my-first-theme" && th.Title == "My First Blade Theme" {
			foundFirst = true
		}
		if th.ID == "editorial-dark" && th.Title == "Editorial Dark" {
			foundDark = true
		}
	}
	if !foundFirst || !foundDark {
		t.Fatalf("expected auto-discovered Blade themes in Admin Panel, got foundFirst=%v foundDark=%v", foundFirst, foundDark)
	}

	// 2. Verify BOTH custom MVC /dashboard AND Admin CMS /posts/blade-cms-story render through MyFirstTheme.blade.html (with <style @themeStyle> stripped to /assets/theme.css)!
	dashRec1 := httptest.NewRecorder()
	app.ServeHTTP(dashRec1, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	cmsRec1 := httptest.NewRecorder()
	app.ServeHTTP(cmsRec1, httptest.NewRequest(http.MethodGet, "/posts/blade-cms-story", nil))
	for label, htmlDoc := range map[string]string{"MVC /dashboard": dashRec1.Body.String(), "CMS /posts/blade-cms-story": cmsRec1.Body.String()} {
		if !strings.Contains(htmlDoc, `class="my-first-shell"`) || !strings.Contains(htmlDoc, `href="/dashboard"`) {
			t.Fatalf("%s did not render inside MyFirstTheme.blade.html:\n%s", label, htmlDoc)
		}
		if strings.Contains(htmlDoc, "<style") || strings.Contains(htmlDoc, " style=") {
			t.Fatalf("%s emitted inline <style> or style= violating strict CSP:\n%s", label, htmlDoc)
		}
	}
	cssRec := httptest.NewRecorder()
	app.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css?theme=my-first-theme", nil))
	if !strings.Contains(cssRec.Body.String(), ".my-first-shell") {
		t.Fatalf("expected extracted <style @themeStyle> rule in /assets/theme.css:\n%s", cssRec.Body.String())
	}

	// 3. Non-Technical Admin switches active theme to "editorial-dark"!
	// Dynamic /dashboard AND CMS /posts/blade-cms-story switch immediately to EditorialDark,
	// WHILE pinned /landing (@extends('layouts.themes.MyFirstTheme')) stays on MyFirstTheme + its own my-first-theme stylesheet!
	if _, err := pack.Panel.ActivateThemeForTenant(ctx, adminPr, "editorial-dark"); err != nil {
		t.Fatalf("ActivateThemeForTenant(editorial-dark): %v", err)
	}
	dashRec2 := httptest.NewRecorder()
	app.ServeHTTP(dashRec2, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	cmsRec2 := httptest.NewRecorder()
	app.ServeHTTP(cmsRec2, httptest.NewRequest(http.MethodGet, "/posts/blade-cms-story", nil))
	landingRec := httptest.NewRecorder()
	app.ServeHTTP(landingRec, httptest.NewRequest(http.MethodGet, "/landing", nil))

	if !strings.Contains(dashRec2.Body.String(), `class="editorial-dark-shell"`) || !strings.Contains(cmsRec2.Body.String(), `class="editorial-dark-shell"`) {
		t.Fatalf("expected dynamic MVC and CMS routes to adopt newly activated editorial-dark theme:\ndash=%s\ncms=%s", dashRec2.Body.String(), cmsRec2.Body.String())
	}
	if !strings.Contains(landingRec.Body.String(), `class="my-first-shell"`) || !strings.Contains(landingRec.Body.String(), `theme=my-first-theme`) {
		t.Fatalf("expected pinned /landing route to retain MyFirstTheme shell and stylesheet:\n%s", landingRec.Body.String())
	}

	// 4. Verify SQLite persistence across full restart (AppearanceRevisions + AdminWhiteLabel)!
	_, _ = pack.Panel.SaveCustomizerChangeset(ctx, adminPr, rawadmin.CustomizerChangeset{
		ThemeID:       "editorial-dark",
		PrimaryColor:  "#60a5fa",
		AdditionalCSS: ".persisted-sqlite-marker { font-weight: 700; }",
	}, true)
	_, _ = pack.Panel.SaveWhiteLabelConfig(ctx, adminPr, rawadmin.AdminWhiteLabelConfig{
		BrandTitle:       "Persisted Sovereign Studio",
		DefaultThemeMode: "dark",
		PrimaryColor:     "#0ea5e9",
	})
	if err := app.Shutdown(ctx); err != nil {
		t.Fatalf("app.Shutdown: %v", err)
	}

	// Reboot a fresh Pack + Core App against the same SQLite DataDir!
	pack2 := adminpack.New(adminpack.Options{Prefix: "/admin", MountPublicSite: true})
	app2, err := core.New(core.Options{Config: cfg, ViewsFS: embeddedViews, Extensions: []core.Extension{pack2}})
	if err != nil {
		t.Fatalf("reboot core.New: %v", err)
	}
	defer func() { _ = app2.Shutdown(ctx) }()
	if revs := pack2.Panel.ListThemeRevisions("", "editorial-dark"); len(revs) == 0 {
		t.Fatal("expected AppearanceRevisions persisted in SQLite across restart")
	}
	if wl := pack2.Panel.GetWhiteLabelConfig(""); wl.BrandTitle != "Persisted Sovereign Studio" || wl.DefaultThemeMode != "dark" {
		t.Fatalf("expected AdminWhiteLabel persisted in SQLite across restart, got %+v", wl)
	}
}

type mapFSMountHelper map[string]fstest.MapFS

func (m mapFSMountHelper) toFSMap() map[string]fs.FS {
	out := make(map[string]fs.FS, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func extractHiddenInputValue(doc, inputName string) string {
	needle := `name="` + inputName + `" value="`
	idx := strings.Index(doc, needle)
	if idx < 0 {
		return ""
	}
	rest := doc[idx+len(needle):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func BenchmarkUnifiedMVCThemeStylesheetAndTypedRoute(b *testing.B) {
	cfg := config.New()
	cfg.Set("APP_NAME", "BenchThemeApp")
	cfg.Set("APP_SECRET", "bench-dual-persona-secret-key-2026")
	cfg.Set("DATA_DIR", b.TempDir())

	pack := adminpack.New(adminpack.Options{
		BrandTitle: "BenchThemeApp",
		Prefix:     "/admin",
	})
	app, err := core.New(core.Options{
		Config:     cfg,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		b.Fatal(err)
	}
	_ = app.Views.RegisterPage("bench/shop", `@extends('theme/layout')
@section('content')<h1>{{ $Data.Heading }}</h1>@endsection`)
	tv := view.Define[shopCatalogProps]("bench/shop")
	app.Router.Get("/shop", func(w http.ResponseWriter, r *http.Request) {
		_ = adminpack.RenderTypedThemeView(pack, w, r, http.StatusOK, tv, "Shop", shopCatalogProps{Heading: "Bench"})
	})

	warmRec := httptest.NewRecorder()
	app.ServeHTTP(warmRec, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	etag := warmRec.Header().Get("ETag")

	b.Run("ThemeCSS_Conditional304", func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil)
		req.Header.Set("If-None-Match", etag)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotModified {
				b.Fatalf("expected 304, got %d", rec.Code)
			}
		}
	})

	b.Run("UnifiedMVCTypedRouteSSR", func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/shop", nil)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			app.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("expected 200, got %d", rec.Code)
			}
		}
	})
}
