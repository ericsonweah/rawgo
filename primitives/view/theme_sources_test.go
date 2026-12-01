package view_test

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ericsonweah/rawgo/primitives/view"
)

type storefrontProductProps struct {
	ProductName string
	SKU         string
	Featured    bool
}

func TestLayeredViewSourcesChildThemeMultiLevelExtendsSlotsAndTypedView(t *testing.T) {
	parentThemeFS := fstest.MapFS{
		"layouts/app.blade.html": &fstest.MapFile{
			Data: []byte(`<!DOCTYPE html><html lang="en"><head><title>{{ $Title }}</title>{!! themeStylesheet() !!}</head><body><header>@include('parts.header')</header><aside>@section('sidebar')<span class="parent-sidebar">Base Sidebar</span>@show</aside><main>@yield('hero')@yield('content')</main><footer>@include('parts.footer')</footer></body></html>`),
		},
		"parts/header.blade.html": &fstest.MapFile{
			Data: []byte(`<nav aria-label="Primary">Parent Brand</nav>`),
		},
		"parts/footer.blade.html": &fstest.MapFile{
			Data: []byte(`<small>Parent Footer</small>`),
		},
		"components/panel.blade.html": &fstest.MapFile{
			Data: []byte(`<section class="raw-panel">@if($hasBadge)<div class="badge">{{ $badge }}</div>@endif<div class="body">{{ $slot }}</div></section>`),
		},
	}

	childThemeFS := fstest.MapFS{
		"layouts/app.blade.html": &fstest.MapFile{
			Data: []byte(`@extends('parent::layouts.app')
@section('sidebar')@parent<span class="child-sidebar">Child Promo</span>@endsection
@section('content')<div class="child-shell">@yield('body')</div>@endsection`),
		},
		"parts/header.blade.html": &fstest.MapFile{
			Data: []byte(`<nav aria-label="Primary">Child Agency Brand</nav>`),
		},
	}

	appViewsFS := fstest.MapFS{
		"shop/product.blade.html": &fstest.MapFile{
			Data: []byte(`@extends('layouts.app')
@section('hero')<div class="hero-banner">Featured SKU: {{ $SKU }}</div>@endsection
@section('sidebar')@parent<span class="page-sidebar">SKU Filter</span>@endsection
@section('body')<x-panel><x-slot:badge>NEW</x-slot:badge><h1>{{ $ProductName }}</h1></x-panel>@endsection`),
		},
	}

	eng := view.NewEngine(nil, nil)
	eng.SetDevReload(false)

	// Post-construction AddFuncs (verifies extension boot-order support)
	eng.AddFuncs(template.FuncMap{
		"themeStylesheet": func() template.HTML {
			return `<link rel="stylesheet" href="/assets/theme.css?ver=abc123def456">`
		},
	})

	if err := eng.SetViewSources(
		view.ViewSource{Name: "child", FS: childThemeFS},
		view.ViewSource{Name: "parent", FS: parentThemeFS},
		view.ViewSource{Name: "app", FS: appViewsFS},
	); err != nil {
		t.Fatalf("SetViewSources failed: %v", err)
	}

	productView := view.Define[storefrontProductProps]("shop/product")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/shop/rg-pro", nil)
	if err := productView.Render(eng, rec, req, http.StatusOK, "RawGo Pro Edition", storefrontProductProps{
		ProductName: "RawGo Pro",
		SKU:         "RG-900",
		Featured:    true,
	}); err != nil {
		t.Fatalf("TypedView.Render failed: %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	html := rec.Body.String()
	expectedSubstrings := []string{
		`<title>RawGo Pro Edition</title>`,
		`<link rel="stylesheet" href="/assets/theme.css?ver=abc123def456">`,
		`Child Agency Brand`,      // Child theme overrides parts/header
		`Parent Footer`,           // Child theme inherits parts/footer from parent
		`Base Sidebar`,            // 3-level @parent composition: parent
		`Child Promo`,             // 3-level @parent composition: child layout
		`SKU Filter`,              // 3-level @parent composition: page
		`Featured SKU: RG-900`,    // Untouched @section('hero') carried across child layout to parent layout
		`<div class="child-shell"><section class="raw-panel"><div class="badge">NEW</div><div class="body"><h1>RawGo Pro</h1></div></section></div>`,
	}
	for _, want := range expectedSubstrings {
		if !strings.Contains(html, want) {
			t.Fatalf("expected rendered output to contain %q, got:\n%s", want, html)
		}
	}
	if strings.Contains(html, "Parent Brand") {
		t.Fatalf("expected child theme header to override parent header, got:\n%s", html)
	}
}

func TestBladeExtendsCycleAndNamespaceTraversalProtection(t *testing.T) {
	eng := view.NewEngine(nil, nil)
	eng.RegisterLayout("layouts.a", `@extends('layouts.b')@yield('content')`)
	eng.RegisterLayout("layouts.b", `@extends('layouts.a')@yield('content')`)

	if _, err := eng.RenderBladeString(`@extends('layouts.a')@section('content')Hi@endsection`, nil); err == nil {
		t.Fatal("expected cyclic @extends to return an error")
	}
	if err := view.ValidateLogicalViewName("parent::../etc/passwd"); err == nil {
		t.Fatal("expected path traversal inside namespaced view identifier to fail")
	}
}

func TestProgressiveLayoutAsThemeScalingPerTenantRenderOptionsAndOutletShellEligibility(t *testing.T) {
	rawSingleFileTheme := `{{--
@theme
name: My First Theme
version: 1.4.0
color_scheme: dark
--}}
<!DOCTYPE html>
<html lang="en" {!! $themeAttrs ?? '' !!}>
<head>
  <title>{{ $Title }}</title>
  <style @themeStyle>
    @scope (.my-first-hero) {
      :scope { border-inline-start: 4px solid var(--raw-primary); }
    }
    @starting-style {
      .my-first-hero { opacity: 0; }
    }
  </style>
  @liveScripts
</head>
<body>
  <header class="mft-header"><x-parent::badge label="PRO" /></header>
  <main @spaOutlet>{{ $slot ?? '' }}@yield('content')</main>
</body>
</html>`

	meta, extractedCSS, cleaned := view.ExtractBladeThemeMetadataAndStyles(rawSingleFileTheme)
	if meta["title"] != "My First Theme" || meta["version"] != "1.4.0" || meta["color_scheme"] != "dark" {
		t.Fatalf("unexpected @theme docblock metadata: %+v", meta)
	}
	if !strings.Contains(extractedCSS, "@scope (.my-first-hero)") || strings.Contains(cleaned, "@themeStyle") {
		t.Fatalf("expected <style @themeStyle> extracted into CSS and stripped from HTML:\ncss=%s\ncleaned=%s", extractedCSS, cleaned)
	}
	if slug := view.ThemeNameSlug("MyFirstTheme.blade.html"); slug != "my-first-theme" {
		t.Fatalf("ThemeNameSlug = %q, want my-first-theme", slug)
	}
	if title := view.ThemeHumanTitle("MyFirstTheme"); title != "My First Theme" {
		t.Fatalf("ThemeHumanTitle = %q, want My First Theme", title)
	}

	parentFS := fstest.MapFS{
		"components/badge.blade.html": &fstest.MapFile{
			Data: []byte(`<span class="p-badge">{{ $label }}</span>`),
		},
	}
	appFS := fstest.MapFS{
		"layouts/themes/MyFirstTheme.blade.html": &fstest.MapFile{Data: []byte(rawSingleFileTheme)},
		"layouts/themes/AgencyDirTheme/layout.blade.html": &fstest.MapFile{
			Data: []byte(`<!DOCTYPE html><html><head><title>{{ $Title }}</title>@liveScripts</head><body class="agency-dir"><main @spaOutlet>@yield('content')</main></body></html>`),
		},
		"pages/dynamic.blade.html": &fstest.MapFile{
			Data: []byte(`@extends('layouts.theme')@section('content')<article class="my-first-hero"><a href="{{ $UnsafeHref }}">Safe Link</a><p>{{ $Headline }}</p></article>@endsection`),
		},
		"pages/pinned.blade.html": &fstest.MapFile{
			Data: []byte(`@extends('layouts.themes.my-first-theme')@section('content')<section>Pinned Content</section>@endsection`),
		},
	}

	am := view.NewAssetManager("/assets")
	eng := view.NewEngine(am, nil)
	if err := eng.SetViewSources(
		view.ViewSource{Name: "app", FS: appFS},
		view.ViewSource{Name: "parent", FS: parentFS},
	); err != nil {
		t.Fatalf("SetViewSources: %v", err)
	}

	// 1. Page extending outer document shell (@extends('layouts.theme') / layouts/themes/* with @liveScripts + @spaOutlet)
	// MUST remain eligible for isomorphic browser hydration of its page content!
	art, err := eng.BuildBrowserViewArtifact("pages/pinned", map[string]any{"Headline": "Hello"})
	if err != nil {
		t.Fatalf("expected pages/pinned extending layouts.themes.my-first-theme to be browser-eligible: %v", err)
	}
	if art.LayoutTemplate != "" {
		t.Fatalf("expected outer server shell layout template to be omitted from browser artifact, got %q", art.LayoutTemplate)
	}

	// 2. Per-request RenderOptions dynamically switches layouts.theme per tenant without mutating global Engine state
	sources, err := view.PrepareViewSources(
		view.ViewSource{Name: "app", FS: appFS},
		view.ViewSource{Name: "parent", FS: parentFS},
	)
	if err != nil {
		t.Fatalf("PrepareViewSources: %v", err)
	}

	recTenantA := httptest.NewRecorder()
	reqTenantA := httptest.NewRequest(http.MethodGet, "/hello", nil)
	reqTenantA = reqTenantA.WithContext(view.WithRenderOptions(reqTenantA.Context(), view.RenderOptions{
		Sources:       sources,
		DynamicThemes: map[string]string{"layouts/theme": "layouts/themes/MyFirstTheme"},
		CSPNonce:      "nonce-tenant-a",
		SPALayoutID:   "my-first-theme@v1",
	}))
	if err := eng.Render(recTenantA, reqTenantA, http.StatusOK, "pages/dynamic", map[string]any{
		"Title":      "Tenant A",
		"Headline":   "Welcome A",
		"UnsafeHref": "javascript:alert(1)",
	}); err != nil {
		t.Fatalf("Render Tenant A: %v", err)
	}
	outA := recTenantA.Body.String()
	if !strings.Contains(outA, `mft-header`) || !strings.Contains(outA, `<span class="p-badge">PRO</span>`) {
		t.Fatalf("Tenant A missing MyFirstTheme shell or <x-parent::badge>: %s", outA)
	}
	if strings.Contains(outA, "@themeStyle") || strings.Contains(outA, "@scope") {
		t.Fatalf("expected <style @themeStyle> stripped from rendered HTML: %s", outA)
	}
	if strings.Contains(outA, "javascript:") || !strings.Contains(outA, `href="#"`) {
		t.Fatalf("expected javascript: URL in href interpolation neutralized to #, got: %s", outA)
	}
	if !strings.Contains(outA, `nonce="nonce-tenant-a"`) {
		t.Fatalf("expected CSP nonce injected onto @liveScripts tag, got: %s", outA)
	}
	if recTenantA.Header().Get("X-Rawgo-Spa-Layout") != "my-first-theme@v1" {
		t.Fatalf("expected X-RawGo-SPA-Layout header, got %q", recTenantA.Header().Get("X-Rawgo-Spa-Layout"))
	}

	// Tenant B simultaneously uses Tier 3 directory theme AgencyDirTheme/layout.blade.html
	recTenantB := httptest.NewRecorder()
	reqTenantB := httptest.NewRequest(http.MethodGet, "/hello", nil)
	if err := eng.RenderWithOptions(recTenantB, reqTenantB, http.StatusOK, "pages/dynamic", map[string]any{
		"Title":      "Tenant B",
		"Headline":   "Welcome B",
		"UnsafeHref": "https://rawgo.dev/docs",
	}, view.RenderOptions{
		Sources:       sources,
		DynamicThemes: map[string]string{"layouts/theme": "layouts/themes/agency-dir-theme"},
		SPALayoutID:   "agency-dir-theme@v2",
	}); err != nil {
		t.Fatalf("Render Tenant B: %v", err)
	}
	outB := recTenantB.Body.String()
	if !strings.Contains(outB, `class="agency-dir"`) || !strings.Contains(outB, `href="https://rawgo.dev/docs"`) {
		t.Fatalf("Tenant B unexpected output: %s", outB)
	}
}
