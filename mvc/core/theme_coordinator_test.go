package core_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestThemeCoordinatorThreeTiersPinnedVsDynamicAndEmbedFS(t *testing.T) {
	ctx := context.Background()

	// Single-binary embed.FS simulation containing:
	// - Tier 1: MyFirstTheme.blade.html (single file with @theme docblock + <style @themeStyle>)
	// - Tier 2: StudioSidecar.blade.html + StudioSidecar.theme.json + StudioSidecar.css + StudioSidecar.customizer.css
	// - Tier 3: EnterprisePkg/ (layout.blade.html, theme.json, style.css with ./assets/mark.svg, components/callout.blade.html, assets/mark.svg)
	viewsFS := fstest.MapFS{
		"resources/views/layouts/themes/MyFirstTheme.blade.html": &fstest.MapFile{Data: []byte(`{{--
@theme
Title: My First Theme
Description: Zero-config single-file Blade theme
Palette: light
--}}
<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  @themeHead
  <style @themeStyle>
    @layer components {
      .tier1-banner { border-radius: var(--raw-radius-md); }
    }
  </style>
  <title>{{ $Title }}</title>
</head>
<body class="tier1-shell">
  @themeBodyOpen
  <nav aria-label="Primary">@themeMenu('primary')</nav>
  <div data-spa-outlet="main">@yield('content')</div>
  @liveScripts
</body>
</html>`)},

		"resources/views/layouts/themes/StudioSidecar.blade.html": &fstest.MapFile{Data: []byte(`<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  @themeHead
  <title>{{ $Title }}</title>
</head>
<body class="tier2-shell">
  @themeBodyOpen
  <div data-spa-outlet="main">@yield('content')</div>
  @liveScripts
</body>
</html>`)},
		"resources/views/layouts/themes/StudioSidecar.theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "studio-sidecar",
    "title": "Studio Sidecar",
    "palette_tone": "dark",
    "tokens": {
      "dark": {
        "--raw-bg": "#0b0f19",
        "--raw-text": "#f8fafc",
        "--raw-primary": "oklch(0.72 0.14 230)"
      }
    }
  }
}`)},
		"resources/views/layouts/themes/StudioSidecar.css": &fstest.MapFile{Data: []byte(`@layer components { .tier2-card { padding: 1.5rem; } }`)},
		"resources/views/layouts/themes/StudioSidecar.customizer.css": &fstest.MapFile{Data: []byte(`.tier2-exported-override { font-weight: 700; }`)},

		"resources/views/layouts/themes/EnterprisePkg/layout.blade.html": &fstest.MapFile{Data: []byte(`<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  @themeHead
  <title>{{ $Title }}</title>
</head>
<body class="tier3-shell">
  @themeBodyOpen
  <img src="{{ themeAsset('mark.svg') }}" alt="Brand Mark">
  <x-callout title="Enterprise"><div data-spa-outlet="main">@yield('content')</div></x-callout>
  @liveScripts
</body>
</html>`)},
		"resources/views/layouts/themes/EnterprisePkg/theme.json": &fstest.MapFile{Data: []byte(`{
  "version": 3,
  "$rawgo": {
    "schema": "rawgo-theme.v1",
    "id": "enterprise-pkg",
    "title": "Enterprise Package",
    "palette_tone": "light",
    "tokens": {
      "light": { "--raw-primary": "#0f766e", "--raw-bg": "#ffffff", "--raw-text": "#0f172a" }
    }
  }
}`)},
		"resources/views/layouts/themes/EnterprisePkg/style.css": &fstest.MapFile{Data: []byte(`@layer components { .tier3-mark { background-image: url('./assets/mark.svg'); } }`)},
		"resources/views/layouts/themes/EnterprisePkg/components/callout.blade.html": &fstest.MapFile{Data: []byte(`<section class="tier3-callout" data-title="{{ $title }}">{!! $slot !!}</section>`)},
		"resources/views/layouts/themes/EnterprisePkg/assets/mark.svg": &fstest.MapFile{Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/></svg>`)},

		"resources/views/pages/home.blade.html": &fstest.MapFile{Data: []byte(`@extends('layouts.theme')
@section('content')
<h1>Dynamic Home</h1>
@endsection`)},
		"resources/views/pages/pinned.blade.html": &fstest.MapFile{Data: []byte(`@extends('layouts.themes.MyFirstTheme')
@section('content')
<h1>Always MyFirstTheme</h1>
@endsection`)},
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "Core Theme App")
	cfg.Set("APP_ENV", "production")
	cfg.Set("APP_SECRET", "core-theme-coordinator-secret-2026")
	cfg.Set("DATA_DIR", t.TempDir())

	app, err := core.New(core.Options{
		Config:        cfg,
		ViewsFS:       viewsFS,
		ActiveThemeID: "MyFirstTheme",
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if got := len(app.Themes.DiscoveredThemes()); got != 3 {
		t.Fatalf("expected 3 discovered themes (Tier 1, Tier 2, Tier 3), got %d", got)
	}

	app.Router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		_ = app.RenderView(w, r, http.StatusOK, "pages/home", "Welcome", nil)
	})
	app.Router.Get("/pinned", func(w http.ResponseWriter, r *http.Request) {
		_ = app.RenderView(w, r, http.StatusOK, "pages/pinned", "Pinned", nil)
	})

	// 1. Active theme = MyFirstTheme (Tier 1)
	rec1 := httptest.NewRecorder()
	app.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/", nil))
	html1 := rec1.Body.String()
	if !strings.Contains(html1, `class="tier1-shell"`) || !strings.Contains(html1, `data-raw-theme-css`) {
		t.Fatalf("expected Tier 1 MyFirstTheme shell and data-raw-theme-css link, got:\n%s", html1)
	}
	if strings.Contains(html1, "<style") || strings.Contains(html1, " style=") {
		t.Fatalf("expected <style @themeStyle> stripped for strict CSP, got:\n%s", html1)
	}
	layoutID1 := rec1.Header().Get("X-RawGo-SPA-Layout")
	if !strings.HasPrefix(layoutID1, "my-first-theme@") {
		t.Fatalf("expected X-RawGo-SPA-Layout starting with my-first-theme@, got %q", layoutID1)
	}

	css1 := httptest.NewRecorder()
	app.ServeHTTP(css1, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if css1.Code != http.StatusOK || !strings.Contains(css1.Body.String(), ".tier1-banner") {
		t.Fatalf("expected Tier 1 extracted @themeStyle CSS in /assets/theme.css, code=%d body=%s", css1.Code, css1.Body.String())
	}

	// 2. Switch active theme to StudioSidecar (Tier 2) -> verify SDSPA layout mismatch returns full HTML + dark tone + customizer.css!
	if err := app.Themes.SetActiveTheme("", "StudioSidecar"); err != nil {
		t.Fatalf("SetActiveTheme(StudioSidecar): %v", err)
	}
	spaReq := httptest.NewRequest(http.MethodGet, "/", nil)
	spaReq.Header.Set("X-RawGo-SPA", "1")
	spaReq.Header.Set("X-RawGo-SPA-Layout", layoutID1) // stale layout ID from MyFirstTheme!
	spaRec := httptest.NewRecorder()
	app.ServeHTTP(spaRec, spaReq)
	if spaRec.Header().Get("X-RawGo-Fragment-Rendered") == "1" || !strings.Contains(spaRec.Body.String(), `class="tier2-shell"`) || !strings.Contains(spaRec.Body.String(), `data-raw-theme="dark"`) {
		t.Fatalf("expected full shell response on X-RawGo-SPA-Layout mismatch when theme switched, got headers=%v body=%s", spaRec.Header(), spaRec.Body.String())
	}
	css2 := httptest.NewRecorder()
	app.ServeHTTP(css2, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if !strings.Contains(css2.Body.String(), ".tier2-card") || !strings.Contains(css2.Body.String(), ".tier2-exported-override") || !strings.Contains(css2.Body.String(), "oklch(0.72 0.14 230)") {
		t.Fatalf("expected Tier 2 sidecar tokens, .css, and .customizer.css in /assets/theme.css:\n%s", css2.Body.String())
	}

	// Verify pinned route (/pinned) STILL renders MyFirstTheme and links theme=my-first-theme!
	pinRec := httptest.NewRecorder()
	app.ServeHTTP(pinRec, httptest.NewRequest(http.MethodGet, "/pinned", nil))
	if !strings.Contains(pinRec.Body.String(), `class="tier1-shell"`) || !strings.Contains(pinRec.Body.String(), "theme=my-first-theme") {
		t.Fatalf("expected /pinned route to keep MyFirstTheme shell and stylesheet:\n%s", pinRec.Body.String())
	}

	// 3. Switch active theme to EnterprisePkg (Tier 3) -> verify <x-callout>, rewritten ./assets/mark.svg URL, and /assets/_themes/enterprise-pkg/mark.svg!
	if err := app.Themes.SetActiveTheme("", "EnterprisePkg"); err != nil {
		t.Fatalf("SetActiveTheme(EnterprisePkg): %v", err)
	}
	rec3 := httptest.NewRecorder()
	app.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec3.Body.String(), `class="tier3-callout"`) || !strings.Contains(rec3.Body.String(), `/assets/_themes/enterprise-pkg/mark.svg`) {
		t.Fatalf("expected Tier 3 component and themeAsset URL:\n%s", rec3.Body.String())
	}
	css3 := httptest.NewRecorder()
	app.ServeHTTP(css3, httptest.NewRequest(http.MethodGet, "/assets/theme.css", nil))
	if !strings.Contains(css3.Body.String(), `/assets/_themes/enterprise-pkg/mark.svg`) {
		t.Fatalf("expected rewritten ./assets/mark.svg URL in Tier 3 CSS:\n%s", css3.Body.String())
	}
	svgRec := httptest.NewRecorder()
	app.ServeHTTP(svgRec, httptest.NewRequest(http.MethodGet, "/assets/_themes/enterprise-pkg/mark.svg", nil))
	if svgRec.Code != http.StatusOK || !strings.Contains(svgRec.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("expected 200 image/svg+xml on /assets/_themes/enterprise-pkg/mark.svg, got code=%d ct=%q", svgRec.Code, svgRec.Header().Get("Content-Type"))
	}
}
