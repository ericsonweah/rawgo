package admin

import (
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing/fstest"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawassets "github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/view"
)

const canonicalUnifiedThemeLayoutBlade = `<!DOCTYPE html>
<html lang="en" data-rg-theme="{{ themeTone($__root__) }}" data-raw-theme="{{ themeTone($__root__) }}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  {!! themeColorSchemeMeta($__root__) !!}
  <title>@if($Title){{ $Title }} — @endif{{ cmsSiteTitle($__root__) }}</title>
  <meta name="description" content="{{ cmsSiteTagline($__root__) }}">
  {!! themeStylesheetTag($__root__) !!}
  @stack('styles')
  @yield('head')
</head>
<body class="wp-block-theme-body">
  <a class="skip-link screen-reader-text rg-skip-link" href="#wp--skip-link--target">Skip to content</a>
  {!! cmsAdminBar($__root__) !!}
  <div class="wp-site-blocks">
    {!! cmsHeaderHTML($__root__) !!}
    {!! cmsWidgetArea("header-banner", $__root__) !!}
    @if(cmsHasSidebar($__root__))
    <div class="rg-public-content-grid">
      <main id="wp--skip-link--target" class="wp-block-main">
        @yield('content')
      </main>
      <aside class="rg-public-primary-sidebar" aria-label="Primary Sidebar">
        {!! cmsWidgetArea("primary-sidebar", $__root__) !!}
      </aside>
    </div>
    @else
    <main id="wp--skip-link--target" class="wp-block-main">
      @yield('content')
    </main>
    @endif
    {!! cmsFooterHTML($__root__) !!}
  </div>
  @stack('scripts')
  @yield('scripts')
</body>
</html>
`

const canonicalThemeShellComponentBlade = `<!DOCTYPE html>
<html lang="en" data-rg-theme="{{ themeTone($__root__) }}" data-raw-theme="{{ themeTone($__root__) }}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  {!! themeColorSchemeMeta($__root__) !!}
  <title>@if($title){{ $title }} — @endif{{ cmsSiteTitle($__root__) }}</title>
  <meta name="description" content="{{ cmsSiteTagline($__root__) }}">
  {!! themeStylesheetTag($__root__) !!}
  @stack('styles')
</head>
<body class="wp-block-theme-body">
  <a class="skip-link screen-reader-text rg-skip-link" href="#wp--skip-link--target">Skip to content</a>
  {!! cmsAdminBar($__root__) !!}
  <div class="wp-site-blocks">
    {!! cmsHeaderHTML($__root__) !!}
    {!! cmsWidgetArea("header-banner", $__root__) !!}
    @if(cmsHasSidebar($__root__))
    <div class="rg-public-content-grid">
      <main id="wp--skip-link--target" class="wp-block-main">
        {!! $slot !!}
      </main>
      <aside class="rg-public-primary-sidebar" aria-label="Primary Sidebar">
        {!! cmsWidgetArea("primary-sidebar", $__root__) !!}
      </aside>
    </div>
    @else
    <main id="wp--skip-link--target" class="wp-block-main">
      {!! $slot !!}
    </main>
    @endif
    {!! cmsFooterHTML($__root__) !!}
  </div>
  @stack('scripts')
</body>
</html>
`

const canonicalCMSEntryBlade = `@extends('layouts.theme')
@section('content')
@if($CMSHasSidebar)
<div class="rg-public-content-grid">
  <div class="rg-cms-entry-body">{!! $CMSMainContentHTML !!}</div>
  <aside class="rg-public-primary-sidebar" aria-label="Primary Sidebar">{!! $CMSSidebarHTML !!}</aside>
</div>
@else
{!! $CMSMainContentHTML !!}
@endif
@endsection
`

// ThemePageData carries request-scoped MVC view data together with the resolved tenant/draft
// theme snapshot, CSRF token, and Principal so custom Go MVC routes share 100% identical
// Live Customizer draft previews, multi-tenant themes, menus, widgets, and #wpadminbar with CMS pages.
type ThemePageData struct {
	Title              string
	CSRFToken          string
	CurrentPath        string
	User               any
	Flashes            any
	Errors             map[string][]string
	Old                map[string]string
	Data               any
	TenantID           string
	ThemeID            string
	IsDraftPreview     bool
	PreviewSig         string
	ColorSchemeForce   string
	LogoutURL          string
	AdminPrincipal     *rawadmin.Principal
	Snapshot           *rawadmin.AdminThemeSnapshot
	CMSHeadExtrasHTML  template.HTML
	CMSAdminBarHTML    template.HTML
	CMSMainContentHTML template.HTML
	CMSSidebarHTML     template.HTML
	CMSHasSidebar      bool
}

// UnifiedThemeBridge synchronizes an Admin Panel's 5-layer theme cascade, virtual stylesheets,
// auto-discovered resources/views/layouts/themes/* packages, template/part ViewSources, and
// template helper functions with an MVC ViewEngine, ThemeCoordinator & AssetServer.
type UnifiedThemeBridge struct {
	Panel                *rawadmin.Panel
	Views                *view.Engine
	Coordinator          *core.ThemeCoordinator
	VirtualAssets        *rawassets.DynamicSource
	LegacyAssets         *view.AssetManager
	AppViewsDir          string
	AppViewsFS           fs.FS
	DevReload            bool
	StylesheetHref       string
	AdminStylesheetHref  string
	DefaultLogoutURL     string
	ResolvePrincipalFunc func(*http.Request) (*rawadmin.Principal, error)
	CSRFTokenFunc        func(*http.Request) (fieldName, token string)

	rt *themeBridgeRuntimeState
}

type themeBridgeRuntimeState struct {
	cacheMu       sync.Mutex
	renderOptsMap atomic.Pointer[map[string]view.RenderOptions]
}

// NewUnifiedThemeBridge wires Panel's OnThemeChanged observer onto Views, ThemeCoordinator,
// and VirtualAssets, auto-registers discovered Layout-as-Theme files into Admin Appearance,
// and performs the initial atomic snapshot synchronization.
func NewUnifiedThemeBridge(cfg UnifiedThemeBridge) *UnifiedThemeBridge {
	if strings.TrimSpace(cfg.StylesheetHref) == "" {
		cfg.StylesheetHref = "/assets/theme.css"
	}
	if strings.TrimSpace(cfg.AdminStylesheetHref) == "" {
		cfg.AdminStylesheetHref = "/assets/admin-theme.css"
	}
	b := &cfg
	b.rt = &themeBridgeRuntimeState{}
	empty := make(map[string]view.RenderOptions)
	b.rt.renderOptsMap.Store(&empty)

	if b.Views != nil {
		b.Views.AddFuncs(b.TemplateFuncs())
	}
	b.SyncDiscoveredThemes()
	if b.Coordinator != nil {
		b.Coordinator.SetAdminBridge(b)
	}
	b.SyncTenant("")
	if b.Panel != nil {
		b.Panel.OnThemeChanged(func(tenantID, _ string) {
			b.invalidateRenderOptsCache()
			if b.Coordinator != nil {
				b.Coordinator.InvalidateSnapshots()
			}
			b.SyncTenant(tenantID)
		})
	}
	return b
}

func (b *UnifiedThemeBridge) invalidateRenderOptsCache() {
	if b == nil || b.rt == nil {
		return
	}
	empty := make(map[string]view.RenderOptions)
	b.rt.renderOptsMap.Store(&empty)
}

// SyncDiscoveredThemes registers all themes discovered by core.ThemeCoordinator
// (from resources/views/layouts/themes/* on disk or embed.FS) onto Panel so they appear
// automatically in Admin -> Appearance -> Themes, Live Customizer, and Site Editor.
func (b *UnifiedThemeBridge) SyncDiscoveredThemes() {
	if b == nil || b.Panel == nil || b.Coordinator == nil {
		return
	}
	discovered, err := b.Coordinator.DiscoverAndSync()
	if err != nil {
		discovered = b.Coordinator.DiscoveredThemes()
	}
	for _, dt := range discovered {
		if dt.ThemeFS != nil {
			_, _ = b.Panel.MountThemeFS(dt.ID, dt.ThemeFS)
		}
	}
}

// SyncTenant refreshes VirtualAssets ("theme.css" / "themes/<tenant>/theme.css" / "_themes/<slug>/*" / "admin-theme.css"),
// LegacyAssets, and layered ViewSources when a theme, Customizer changeset, Global Styles, or FSE part changes.
func (b *UnifiedThemeBridge) SyncTenant(tenantID string) {
	if b == nil || b.Panel == nil {
		return
	}
	b.invalidateRenderOptsCache()
	tid := strings.TrimSpace(tenantID)
	snap := b.Panel.ResolveTenantThemeSnapshot(tid, "", false)
	adminSnap := b.Panel.ResolveAdminBackofficeSnapshot(tid)

	if b.VirtualAssets != nil {
		updates := make(map[string][]byte, 8)
		if tid == "" {
			updates["theme.css"] = snap.CSSBytes
			updates["admin-theme.css"] = adminSnap.CSSBytes
		} else {
			updates["themes/"+rawadmin.Slugify(tid)+"/theme.css"] = snap.CSSBytes
			updates["themes/"+rawadmin.Slugify(tid)+"/admin-theme.css"] = adminSnap.CSSBytes
			if _, ok := b.VirtualAssets.Get("theme.css"); !ok {
				defaultSnap := b.Panel.ResolveTenantThemeSnapshot("", "", false)
				updates["theme.css"] = defaultSnap.CSSBytes
			}
		}
		if snap.ThemeID != "" {
			for rel, rawBytes := range snap.ResolvedAssets {
				clean := strings.TrimPrefix(path.Clean(rel), "/")
				if clean != "" && clean != "." && !strings.HasPrefix(clean, "..") {
					updates["_themes/"+snap.ThemeID+"/"+clean] = rawBytes
				}
			}
		}
		for _, th := range b.Panel.ListInstalledThemes(tid) {
			for rel, rawBytes := range th.BinaryAssets {
				clean := strings.TrimPrefix(path.Clean(rel), "/")
				if clean != "" && clean != "." && !strings.HasPrefix(clean, "..") {
					updates["_themes/"+th.ID+"/"+clean] = rawBytes
				}
			}
		}
		_ = b.VirtualAssets.SetBatch(updates)
	}
	if b.LegacyAssets != nil && tid == "" {
		b.LegacyAssets.Register("theme.css", "text/css; charset=utf-8", snap.CSSBytes)
		b.LegacyAssets.Register("admin-theme.css", "text/css; charset=utf-8", adminSnap.CSSBytes)
	}
	if b.Views != nil && tid == "" {
		_ = b.Views.SetViewSources(b.BuildViewSources("")...)
	}
}

// BuildViewSources constructs the default published fs.FS ViewSource stack for tenantID:
// fse (persisted Site Editor overrides) -> child -> parent -> app (embedded & disk views) -> theme (canonical shell).
func (b *UnifiedThemeBridge) BuildViewSources(tenantID string) []view.ViewSource {
	return b.buildViewSourcesForSnapshot(tenantID, "", false)
}

func (b *UnifiedThemeBridge) buildViewSourcesForSnapshot(tenantID, reqTheme string, includeDraft bool) []view.ViewSource {
	var sources []view.ViewSource
	tid := strings.TrimSpace(tenantID)

	if b != nil && b.Panel != nil {
		snap := b.Panel.ResolveTenantThemeSnapshot(tid, reqTheme, includeDraft)

		// Layer 1 (highest template priority): persisted FSE & programmatic overrides
		fseMap := make(fstest.MapFS)
		for k, v := range snap.ResolvedTemplates {
			clean := strings.TrimPrefix(k, "/")
			if clean != "" {
				fseMap["templates/"+clean] = &fstest.MapFile{Data: []byte(v)}
				if clean == "layout.blade.html" || clean == "index.blade.html" {
					fseMap[clean] = &fstest.MapFile{Data: []byte(v)}
				}
			}
		}
		for k, v := range snap.ResolvedParts {
			clean := strings.TrimPrefix(k, "/")
			if clean != "" {
				fseMap["parts/"+clean] = &fstest.MapFile{Data: []byte(v)}
			}
		}
		for k, v := range snap.ResolvedComponents {
			clean := strings.TrimPrefix(k, "/")
			if clean != "" {
				fseMap["components/"+clean] = &fstest.MapFile{Data: []byte(v)}
			}
		}
		if len(fseMap) > 0 {
			sources = append(sources, view.ViewSource{Name: "fse", FS: fseMap})
		}

		// Layers 2..3: Child -> Parent theme filesystems (reversed InheritanceChain: leaf first, root parent last)
		installed := b.Panel.ListInstalledThemes(tid)
		byID := make(map[string]rawadmin.ThemeSpec, len(installed)+8)
		for _, cat := range rawadmin.CatalogThemes() {
			byID[cat.ID] = cat
		}
		for _, th := range installed {
			byID[th.ID] = th
		}
		chain := snap.InheritanceChain
		for i := len(chain) - 1; i >= 0; i-- {
			th, ok := byID[chain[i]]
			if !ok {
				continue
			}
			layerName := "child"
			if len(chain) == 1 {
				layerName = "active"
			} else if i == 0 {
				layerName = "parent"
			} else if i < len(chain)-1 {
				layerName = fmt.Sprintf("ancestor-%d", i)
			}
			if len(th.Files) > 0 {
				mfs := make(fstest.MapFS, len(th.Files))
				for fk, fv := range th.Files {
					clean := strings.TrimPrefix(fk, "/")
					if clean != "" {
						mfs[clean] = &fstest.MapFile{Data: []byte(fv)}
					}
				}
				sources = append(sources, view.ViewSource{Name: layerName, FS: mfs})
			}
			if th.ThemeFS != nil {
				sources = append(sources, view.ViewSource{Name: layerName, FS: th.ThemeFS})
			}
		}
	}

	// Layer 4: Application views (cleaned Layout-as-Theme files, embedded ViewsFS, and disk AppViewsDir)
	if b != nil && b.Coordinator != nil {
		if cleanedFS := b.Coordinator.CleanedAppThemesFS(); cleanedFS != nil {
			sources = append(sources, view.ViewSource{Name: "app", FS: cleanedFS})
		}
		if vfs := b.Coordinator.ViewsFS(); vfs != nil {
			sources = append(sources, view.ViewSource{Name: "app", FS: vfs})
		}
	} else if b != nil && b.AppViewsFS != nil {
		sources = append(sources, view.ViewSource{Name: "app", FS: b.AppViewsFS})
	}
	if b != nil {
		if dir := strings.TrimSpace(b.AppViewsDir); dir != "" {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				sources = append(sources, view.ViewSource{
					Name: "app",
					FS:   os.DirFS(dir),
				})
			}
		}
	}

	// Layer 5: Canonical unified fallback layout ("theme/layout", "layouts/theme", <x-theme-shell>, and cms/entry)
	canonicalFS := fstest.MapFS{
		"templates/theme/layout.blade.html": &fstest.MapFile{Data: []byte(canonicalUnifiedThemeLayoutBlade)},
		"layouts/theme.blade.html":          &fstest.MapFile{Data: []byte(canonicalUnifiedThemeLayoutBlade)},
		"components/theme-shell.blade.html": &fstest.MapFile{Data: []byte(canonicalThemeShellComponentBlade)},
		"cms/entry.blade.html":              &fstest.MapFile{Data: []byte(canonicalCMSEntryBlade)},
	}
	sources = append(sources, view.ViewSource{Name: "theme", FS: canonicalFS})
	return sources
}

func (b *UnifiedThemeBridge) dynamicLayoutTargetForSnapshot(snap *rawadmin.AdminThemeSnapshot) (target string, hasCustomBladeShell bool) {
	if snap == nil {
		return "theme::layouts/theme", false
	}
	if b != nil && b.Coordinator != nil {
		if dt, ok := b.Coordinator.ThemeByID(snap.ThemeID); ok && dt.LayoutView != "" {
			return dt.LayoutView, true
		}
	}
	if strings.TrimSpace(snap.ResolvedTemplates["layout.blade.html"]) != "" {
		return "fse::layout", true
	}
	if strings.TrimSpace(snap.ResolvedTemplates["index.blade.html"]) != "" {
		return "fse::index", true
	}
	return "theme::layouts/theme", false
}

func (b *UnifiedThemeBridge) resolveRequestPreviewState(r *http.Request) (tid, reqTheme, pvSig, forceScheme string, isDraft bool, adminPr *rawadmin.Principal) {
	if r == nil {
		return "", "", "", "", false, nil
	}
	if t, ok := store.TenantFromContext(r.Context()); ok {
		tid = strings.TrimSpace(t)
	}
	if b != nil && b.ResolvePrincipalFunc != nil {
		if pr, err := b.ResolvePrincipalFunc(r); err == nil && pr != nil {
			adminPr = pr
			if tid == "" {
				tid = strings.TrimSpace(pr.TenantID)
			}
		}
	} else if pr, ok := rawadmin.PrincipalFromContext(r.Context()); ok && pr != nil {
		adminPr = pr
		if tid == "" {
			tid = strings.TrimSpace(pr.TenantID)
		}
	}
	if r.URL != nil {
		q := r.URL.Query()
		if tid == "" {
			tid = strings.TrimSpace(q.Get("tenant"))
		}
		if cs := strings.TrimSpace(q.Get("color_scheme")); cs == "light" || cs == "dark" {
			forceScheme = cs
		}
		pvSig = strings.TrimSpace(q.Get("pv_sig"))
		if q.Get("customize_preview") == "1" || q.Get("theme_preview") != "" || pvSig != "" {
			cand := q.Get("theme_preview")
			if cand == "" {
				cand = q.Get("theme")
			}
			reqTheme = rawadmin.ThemeSlugify(cand)
			isDraft = q.Get("draft") == "1"
		}
	}
	if (isDraft || reqTheme != "") && b != nil && b.Panel != nil {
		allowed := b.Panel.PrincipalHasCapability(adminPr, "customize") ||
			b.Panel.PrincipalHasCapability(adminPr, "edit_theme_options")
		if !allowed && pvSig != "" {
			checkTheme := reqTheme
			if checkTheme == "" {
				checkTheme = b.Panel.ActiveThemeForTenant(tid).ID
			}
			allowed = b.Panel.VerifyCustomizerPreviewToken(tid, checkTheme, pvSig)
		}
		if !allowed {
			isDraft = false
			reqTheme = ""
			pvSig = ""
		}
	}
	return tid, reqTheme, pvSig, forceScheme, isDraft, adminPr
}

// ResolveRequestRenderOptions implements core.AdminThemeProvider, returning lock-free cached
// view.RenderOptions for the request's tenant, active/pinned theme, and authorized Customizer draft.
func (b *UnifiedThemeBridge) ResolveRequestRenderOptions(r *http.Request, pinnedTheme string) (view.RenderOptions, bool) {
	if b == nil || b.Panel == nil {
		return view.RenderOptions{}, false
	}
	if b.DevReload && b.Coordinator != nil {
		b.SyncDiscoveredThemes()
	}
	tid, reqTheme, _, _, isDraft, _ := b.resolveRequestPreviewState(r)
	if pinned := rawadmin.ThemeSlugify(pinnedTheme); pinned != "" {
		if reqTheme != pinned {
			isDraft = false
		}
		reqTheme = pinned
	}
	snap := b.Panel.ResolveTenantThemeSnapshot(tid, reqTheme, isDraft)
	if snap == nil {
		return view.RenderOptions{}, false
	}
	return b.renderOptionsForSnapshot(tid, reqTheme, isDraft, snap), true
}

func (b *UnifiedThemeBridge) renderOptionsForSnapshot(tid, reqTheme string, isDraft bool, snap *rawadmin.AdminThemeSnapshot) view.RenderOptions {
	cacheKey := tid + "|" + snap.ThemeID + "|" + snap.VersionHash
	if isDraft {
		cacheKey += "|draft"
	}
	if !b.DevReload && !isDraft && b.rt != nil {
		if cur := b.rt.renderOptsMap.Load(); cur != nil {
			if cached, ok := (*cur)[cacheKey]; ok {
				return cached
			}
		}
	}

	rawSources := b.buildViewSourcesForSnapshot(tid, snap.ThemeID, isDraft)
	prepared, err := view.PrepareViewSources(rawSources...)
	if err != nil {
		prepared = rawSources
	}
	dynTarget, _ := b.dynamicLayoutTargetForSnapshot(snap)
	ro := view.RenderOptions{
		Sources: prepared,
		DynamicThemes: map[string]string{
			"layouts/theme": dynTarget,
			"theme/layout":  dynTarget,
		},
		SPALayoutID: snap.ThemeID + "@" + snap.VersionHash,
	}

	if !b.DevReload && !isDraft && b.rt != nil {
		b.rt.cacheMu.Lock()
		old := b.rt.renderOptsMap.Load()
		var prevLen int
		if old != nil {
			prevLen = len(*old)
		}
		next := make(map[string]view.RenderOptions, prevLen+2)
		if old != nil {
			for k, v := range *old {
				next[k] = v
			}
		}
		next[cacheKey] = ro
		b.rt.renderOptsMap.Store(&next)
		b.rt.cacheMu.Unlock()
	}
	return ro
}

// ResolveThemeStylesheetURL implements core.AdminThemeProvider for @themeHead, @themeStyles, and @themeAttrs.
func (b *UnifiedThemeBridge) ResolveThemeStylesheetURL(r *http.Request, explicitTheme string) (href, tone, colorSchemeMeta string) {
	href = "/assets/theme.css"
	if b != nil && strings.TrimSpace(b.StylesheetHref) != "" {
		href = strings.TrimSpace(b.StylesheetHref)
	}
	if b == nil || b.Panel == nil {
		return href, "light", `<meta name="color-scheme" content="light dark">`
	}
	tid, reqTheme, pvSig, forceScheme, isDraft, _ := b.resolveRequestPreviewState(r)
	explicitSlug := rawadmin.ThemeSlugify(explicitTheme)
	if explicitSlug != "" {
		// If a layout explicitly names its own slug (e.g. static @extends('layouts.themes.MyFirstTheme')),
		// keep draft=1 ONLY if the preview targets that same theme; otherwise resolve that pinned theme cleanly!
		activeID := reqTheme
		if activeID == "" {
			activeID = b.Panel.ActiveThemeForTenant(tid).ID
		}
		if explicitSlug != activeID {
			isDraft = false
			pvSig = ""
		}
		reqTheme = explicitSlug
	}
	snap := b.Panel.ResolveTenantThemeSnapshot(tid, reqTheme, isDraft)
	if snap == nil {
		return href, "light", `<meta name="color-scheme" content="light dark">`
	}

	sep := "?"
	if strings.Contains(href, "?") {
		sep = "&"
	}
	if tid != "" {
		href += sep + "tenant=" + url.QueryEscape(tid)
		sep = "&"
	}
	if snap.ThemeID != "" {
		href += sep + "theme=" + url.QueryEscape(snap.ThemeID)
		sep = "&"
	}
	if isDraft {
		href += sep + "draft=1"
		sep = "&"
		sig := pvSig
		if sig == "" {
			sig = b.Panel.SignCustomizerPreviewToken(tid, snap.ThemeID)
		}
		if sig != "" {
			href += sep + "pv_sig=" + url.QueryEscape(sig)
			sep = "&"
		}
	}
	if snap.VersionHash != "" {
		href += sep + "ver=" + url.QueryEscape(snap.VersionHash)
	}

	tone = "light"
	for _, th := range b.Panel.ListInstalledThemes(tid) {
		if th.ID == snap.ThemeID && th.PaletteTone != "" {
			tone = th.PaletteTone
			break
		}
	}
	if forceScheme == "light" || forceScheme == "dark" {
		tone = forceScheme
	}
	mode := "light dark"
	if snap.ResolvedStyles.ColorSchemeMode != "" {
		mode = snap.ResolvedStyles.ColorSchemeMode
	}
	if forceScheme == "light" || forceScheme == "dark" {
		mode = forceScheme
	}
	colorSchemeMeta = `<meta name="color-scheme" content="` + html.EscapeString(mode) + `">`
	return href, tone, colorSchemeMeta
}

// RenderMenuHTML implements core.AdminThemeProvider for @themeMenu.
func (b *UnifiedThemeBridge) RenderMenuHTML(r *http.Request, location string) string {
	if b == nil || b.Panel == nil {
		return ""
	}
	tid, _, _, _, _, _ := b.resolveRequestPreviewState(r)
	curPath := ""
	if r != nil && r.URL != nil {
		curPath = r.URL.Path
	}
	menu, ok := b.Panel.ResolveMenuForLocation(tid, location)
	if (!ok || len(menu.Items) == 0) && location == "primary" {
		menu, _ = b.Panel.GetMenu(tid, "primary_header")
	}
	return renderMenuItemsHTML(menu.Items, curPath)
}

// RenderWidgetAreaHTML implements core.AdminThemeProvider for @themeWidgets.
func (b *UnifiedThemeBridge) RenderWidgetAreaHTML(r *http.Request, areaID string) string {
	if b == nil || b.Panel == nil {
		return ""
	}
	tid, _, _, _, _, _ := b.resolveRequestPreviewState(r)
	pathHref := func(sub string) string {
		if sub == "" || sub == "/" {
			return "/"
		}
		if !strings.HasPrefix(sub, "/") {
			return "/" + sub
		}
		return sub
	}
	return b.Panel.RenderPublicWidgetAreaHTML(tid, areaID, pathHref)
}

// RenderAdminBarHTML implements core.AdminThemeProvider for @themeBodyOpen.
func (b *UnifiedThemeBridge) RenderAdminBarHTML(r *http.Request) string {
	if b == nil || b.Panel == nil || r == nil {
		return ""
	}
	tid, _, _, _, _, pr := b.resolveRequestPreviewState(r)
	if pr == nil {
		return ""
	}
	prefs := b.Panel.GetScreenPreferences(pr)
	if prefs.ShowToolbarOnSite != nil && !*prefs.ShowToolbarOnSite {
		return ""
	}
	var csrfTok string
	if b.CSRFTokenFunc != nil {
		_, csrfTok = b.CSRFTokenFunc(r)
	} else {
		csrfTok = security.MaskedCSRFTokenFromContext(r.Context())
	}
	siteTitle, _ := b.siteIdentity(tid)
	return rawadmin.RenderFrontendAdminBarHTML(b.Panel, rawadmin.FrontendAdminBarOptions{
		SiteTitle:       siteTitle,
		AdminPrefix:     b.Panel.Prefix(),
		Principal:       pr,
		LogoutURL:       b.DefaultLogoutURL,
		LogoutCSRFToken: csrfTok,
		LogoutCSRFName:  "_csrf",
	})
}

// LookupThemeOption implements core.AdminThemeProvider for themeOption(key, default).
func (b *UnifiedThemeBridge) LookupThemeOption(r *http.Request, key, fallback string) string {
	if b == nil || b.Panel == nil {
		return fallback
	}
	tid, reqTheme, _, _, isDraft, _ := b.resolveRequestPreviewState(r)
	snap := b.Panel.ResolveTenantThemeSnapshot(tid, reqTheme, isDraft)
	siteTitle, tagline := b.siteIdentity(tid)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "site_title", "blogname":
		if siteTitle != "" {
			return siteTitle
		}
	case "site_tagline", "tagline", "blogdescription":
		if tagline != "" {
			return tagline
		}
	case "footer_credit":
		if snap != nil && snap.ResolvedStyles.FooterCreditText != "" {
			return snap.ResolvedStyles.FooterCreditText
		}
	}
	if snap != nil && strings.HasPrefix(key, "--raw-") {
		if v := snap.ResolvedStyles.CustomTokens[key]; v != "" {
			return v
		}
	}
	return fallback
}

// BuildThemePageData constructs request-aware ThemePageData supporting tenant resolution,
// authenticated #wpadminbar, BREACH-masked CSRF tokens, and safe Live Customizer draft previews.
func (b *UnifiedThemeBridge) BuildThemePageData(r *http.Request, title string, data any) ThemePageData {
	var pd view.PageData
	pd.Title = title
	pd.Data = data

	tid, reqTheme, pvSig, forceScheme, isDraft, adminPr := b.resolveRequestPreviewState(r)
	if r != nil {
		if r.URL != nil {
			pd.CurrentPath = r.URL.Path
		}
		if b != nil && b.CSRFTokenFunc != nil {
			_, pd.CSRFToken = b.CSRFTokenFunc(r)
		} else {
			pd.CSRFToken = security.MaskedCSRFTokenFromContext(r.Context())
		}
		if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil {
			pd.User = sp
		} else if adminPr != nil {
			pd.User = adminPr
		}
		if pinned, ok := core.PinnedThemeFromContext(r.Context()); ok {
			if reqTheme != pinned {
				isDraft = false
				pvSig = ""
			}
			reqTheme = pinned
		}
	}

	var snap *rawadmin.AdminThemeSnapshot
	if b != nil && b.Panel != nil {
		snap = b.Panel.ResolveTenantThemeSnapshot(tid, reqTheme, isDraft)
	}
	logoutURL := ""
	if b != nil {
		logoutURL = b.DefaultLogoutURL
	}
	return ThemePageData{
		Title:            pd.Title,
		CSRFToken:        pd.CSRFToken,
		CurrentPath:      pd.CurrentPath,
		User:             pd.User,
		Flashes:          pd.Flashes,
		Errors:           pd.Errors,
		Old:              pd.Old,
		Data:             pd.Data,
		TenantID:         tid,
		ThemeID:          reqTheme,
		IsDraftPreview:   isDraft,
		PreviewSig:       pvSig,
		ColorSchemeForce: forceScheme,
		LogoutURL:        logoutURL,
		AdminPrincipal:   adminPr,
		Snapshot:         snap,
	}
}

// ServeStylesheetHTTP serves /assets/theme.css from the Panel's lock-free atomic snapshot,
// resolving tenant context and guarding ?draft=1 Customizer preview stylesheets via Principal capability or HMAC pv_sig.
func (b *UnifiedThemeBridge) ServeStylesheetHTTP(w http.ResponseWriter, r *http.Request) {
	if b == nil || b.Panel == nil {
		http.NotFound(w, r)
		return
	}
	if b.DevReload && b.Coordinator != nil {
		b.SyncDiscoveredThemes()
	}
	var tid string
	if r != nil {
		if t, ok := store.TenantFromContext(r.Context()); ok {
			tid = strings.TrimSpace(t)
		}
		if tid == "" && r.URL != nil {
			tid = strings.TrimSpace(r.URL.Query().Get("tenant"))
		}
	}
	reqTheme := ""
	includeDraft := false
	if r != nil && r.URL != nil {
		q := r.URL.Query()
		reqTheme = rawadmin.ThemeSlugify(q.Get("theme"))
		if q.Get("draft") == "1" {
			var pr *rawadmin.Principal
			if b.ResolvePrincipalFunc != nil {
				pr, _ = b.ResolvePrincipalFunc(r)
			}
			if pr == nil {
				pr, _ = rawadmin.PrincipalFromContext(r.Context())
			}
			checkTheme := reqTheme
			if checkTheme == "" {
				checkTheme = b.Panel.ActiveThemeForTenant(tid).ID
			}
			if b.Panel.PrincipalHasCapability(pr, "customize") ||
				b.Panel.PrincipalHasCapability(pr, "edit_theme_options") ||
				b.Panel.VerifyCustomizerPreviewToken(tid, checkTheme, q.Get("pv_sig")) {
				includeDraft = true
			}
		}
	}
	b.Panel.ServePublicThemeStylesheetHTTP(w, r, tid, reqTheme, includeDraft)
}

// PublicSiteHandler returns Panel.PublicSiteHandler pre-wired with unified /assets/theme.css,
// Blade Layout-as-Theme TemplateRenderer delegation, and MVC's BREACH-masked CSRF token generator.
func (b *UnifiedThemeBridge) PublicSiteHandler(opts rawadmin.PublicSiteOptions) http.Handler {
	if b == nil || b.Panel == nil {
		return http.NotFoundHandler()
	}
	if strings.TrimSpace(opts.ThemeStylesheetHref) == "" {
		opts.ThemeStylesheetHref = b.StylesheetHref
	}
	if opts.CSRFTokenFunc == nil {
		if b.CSRFTokenFunc != nil {
			opts.CSRFTokenFunc = b.CSRFTokenFunc
		} else {
			opts.CSRFTokenFunc = func(r *http.Request) (string, string) {
				if r == nil {
					return "_csrf", ""
				}
				return "_csrf", security.MaskedCSRFTokenFromContext(r.Context())
			}
		}
	}
	if opts.LogoutURL == "" && b.DefaultLogoutURL != "" {
		opts.LogoutURL = b.DefaultLogoutURL
	}
	if opts.TemplateRenderer == nil && b.Views != nil {
		opts.TemplateRenderer = b.renderCMSWithActiveBladeTheme
	}
	return b.Panel.PublicSiteHandler(opts)
}

func (b *UnifiedThemeBridge) renderCMSWithActiveBladeTheme(w http.ResponseWriter, r *http.Request, tctx rawadmin.PublicTemplateRenderContext) (bool, error) {
	if b == nil || b.Views == nil || tctx.Snapshot == nil {
		return false, nil
	}
	if b.DevReload && b.Coordinator != nil {
		b.SyncDiscoveredThemes()
	}
	_, hasBladeShell := b.dynamicLayoutTargetForSnapshot(tctx.Snapshot)
	if !hasBladeShell {
		// Active theme is a pure FSE Block Theme (parts/header.html + templates/*.html without .blade.html layout);
		// let PublicSiteHandler render its native FSE block shell directly.
		return false, nil
	}

	ro := b.renderOptionsForSnapshot(tctx.TenantID, tctx.Snapshot.ThemeID, tctx.IsDraft, tctx.Snapshot)
	if r != nil {
		if ro.CSPNonce == "" {
			ro.CSPNonce = security.CSPNonceFromContext(r.Context())
		}
		if b.Coordinator != nil {
			if rOpts, hasCtxOpts := view.RenderOptionsFromContext(r.Context()); hasCtxOpts {
				ro.ExtraFuncs = rOpts.ExtraFuncs
				ro.ExtraDirectives = rOpts.ExtraDirectives
			}
		}
	}

	tpd := b.BuildThemePageData(r, tctx.PageTitle, nil)
	tpd.TenantID = tctx.TenantID
	tpd.ThemeID = tctx.Snapshot.ThemeID
	tpd.IsDraftPreview = tctx.IsDraft
	tpd.Snapshot = tctx.Snapshot
	tpd.CMSHeadExtrasHTML = template.HTML(tctx.ExtraHeadHTML)
	tpd.CMSAdminBarHTML = template.HTML(tctx.AdminBarHTML)
	tpd.CMSMainContentHTML = template.HTML(tctx.PluginBannerHTML + tctx.MainHTML)
	tpd.CMSSidebarHTML = template.HTML(tctx.PrimarySidebarHTML)
	tpd.CMSHasSidebar = strings.TrimSpace(tctx.PrimarySidebarHTML) != ""

	viewName := "cms/entry"
	if tctx.TemplateSlug != "" && strings.TrimSpace(tctx.Snapshot.ResolvedTemplates[tctx.TemplateSlug+".blade.html"]) != "" {
		viewName = "fse::templates/" + tctx.TemplateSlug
	}
	status := tctx.Status
	if status <= 0 {
		status = http.StatusOK
	}
	if tctx.IsDraft {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if err := b.Views.RenderWithOptions(w, r, status, viewName, tpd, ro); err != nil {
		return false, err
	}
	return true, nil
}

type resolvedTemplateCtx struct {
	tid       string
	path      string
	csrfToken string
	logoutURL string
	forceCS   string
	isDraft   bool
	pvSig     string
	pr        *rawadmin.Principal
	snap      *rawadmin.AdminThemeSnapshot
}

func (b *UnifiedThemeBridge) extractTemplateCtx(args []any) resolvedTemplateCtx {
	var rc resolvedTemplateCtx
	if b != nil {
		rc.logoutURL = b.DefaultLogoutURL
	}
	if len(args) > 0 && args[0] != nil {
		switch v := args[0].(type) {
		case ThemePageData:
			rc.tid = v.TenantID
			rc.path = v.CurrentPath
			rc.csrfToken = v.CSRFToken
			if v.LogoutURL != "" {
				rc.logoutURL = v.LogoutURL
			}
			rc.forceCS = v.ColorSchemeForce
			rc.isDraft = v.IsDraftPreview
			rc.pvSig = v.PreviewSig
			rc.pr = coerceAdminPrincipal(v.AdminPrincipal, v.User)
			rc.snap = v.Snapshot
		case *ThemePageData:
			if v != nil {
				rc.tid = v.TenantID
				rc.path = v.CurrentPath
				rc.csrfToken = v.CSRFToken
				if v.LogoutURL != "" {
					rc.logoutURL = v.LogoutURL
				}
				rc.forceCS = v.ColorSchemeForce
				rc.isDraft = v.IsDraftPreview
				rc.pvSig = v.PreviewSig
				rc.pr = coerceAdminPrincipal(v.AdminPrincipal, v.User)
				rc.snap = v.Snapshot
			}
		case view.PageData:
			rc.path = v.CurrentPath
			rc.csrfToken = v.CSRFToken
			rc.pr = coerceAdminPrincipal(nil, v.User)
			if rc.pr != nil {
				rc.tid = rc.pr.TenantID
			}
		case *view.PageData:
			if v != nil {
				rc.path = v.CurrentPath
				rc.csrfToken = v.CSRFToken
				rc.pr = coerceAdminPrincipal(nil, v.User)
				if rc.pr != nil {
					rc.tid = rc.pr.TenantID
				}
			}
		case map[string]any:
			if p, ok := v["CurrentPath"].(string); ok {
				rc.path = p
			} else if p, ok := v["current_path"].(string); ok {
				rc.path = p
			}
			if tok, ok := v["CSRFToken"].(string); ok {
				rc.csrfToken = tok
			}
			if t, ok := v["TenantID"].(string); ok {
				rc.tid = t
			}
			if u, ok := v["User"]; ok {
				rc.pr = coerceAdminPrincipal(nil, u)
			}
		case *rawadmin.Principal:
			rc.pr = v
			if v != nil {
				rc.tid = v.TenantID
			}
		case *security.Principal:
			rc.pr = coerceAdminPrincipal(nil, v)
			if rc.pr != nil {
				rc.tid = rc.pr.TenantID
			}
		}
	}
	if rc.snap == nil && b != nil && b.Panel != nil {
		rc.snap = b.Panel.ResolveTenantThemeSnapshot(rc.tid, "", rc.isDraft)
	}
	return rc
}

func coerceAdminPrincipal(explicit *rawadmin.Principal, fallback any) *rawadmin.Principal {
	if explicit != nil && strings.TrimSpace(explicit.ID) != "" {
		return explicit
	}
	switch u := fallback.(type) {
	case *rawadmin.Principal:
		if u != nil && strings.TrimSpace(u.ID) != "" {
			return u
		}
	case rawadmin.Principal:
		if strings.TrimSpace(u.ID) != "" {
			cp := u
			return &cp
		}
	case *security.Principal:
		if u != nil && strings.TrimSpace(u.ID) != "" {
			var tid, name string
			var perms []string
			if u.Attributes != nil {
				tid = u.Attributes["tenant_id"]
				name = u.Attributes["name"]
				if u.Attributes["permissions"] != "" {
					perms = strings.Fields(u.Attributes["permissions"])
				}
			}
			if name == "" {
				name = u.ID
			}
			isSuper := slices.Contains(u.Roles, "admin") || slices.Contains(u.Roles, "super_admin") || slices.Contains(u.Roles, "administrator")
			return &rawadmin.Principal{
				ID:           u.ID,
				Name:         name,
				TenantID:     tid,
				Roles:        slices.Clone(u.Roles),
				Permissions:  perms,
				IsSuperAdmin: isSuper,
				Attributes:   u.Attributes,
			}
		}
	}
	return nil
}

func (b *UnifiedThemeBridge) siteIdentity(tid string) (title, tagline string) {
	title = "RawGo Site"
	tagline = "Powered by RawGo Zero-Dependency Full-Stack"
	if b == nil || b.Panel == nil {
		return title, tagline
	}
	wl := b.Panel.GetWhiteLabelConfig(tid)
	if wl.BrandTitle != "" {
		title = wl.BrandTitle
	}
	settings := b.Panel.GetSettingsValues(tid)
	if gen := settings["general"]; gen != nil {
		if t := strings.TrimSpace(fmt.Sprint(gen["site_title"])); t != "" && t != "<nil>" {
			title = t
		}
		if tg := strings.TrimSpace(fmt.Sprint(gen["tagline"])); tg != "" && tg != "<nil>" {
			tagline = tg
		}
	}
	return title, tagline
}

func renderMenuItemsHTML(items []rawadmin.MenuItem, currentPath string) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<ul>")
	for _, it := range items {
		href := strings.TrimSpace(it.URL)
		if href == "" {
			href = "#"
		}
		var liAttr, aAttr strings.Builder
		if cls := strings.TrimSpace(it.CSSClasses); cls != "" {
			fmt.Fprintf(&liAttr, ` class="%s"`, html.EscapeString(cls))
		}
		if currentPath != "" && href == currentPath {
			aAttr.WriteString(` aria-current="page"`)
		}
		if it.Target == "_blank" {
			aAttr.WriteString(` target="_blank" rel="noopener noreferrer"`)
		}
		if t := strings.TrimSpace(it.TitleAttr); t != "" {
			fmt.Fprintf(&aAttr, ` title="%s"`, html.EscapeString(t))
		}
		fmt.Fprintf(&b, `<li%s><a href="%s"%s>%s</a>`, liAttr.String(), html.EscapeString(href), aAttr.String(), html.EscapeString(it.Label))
		if len(it.Children) > 0 {
			b.WriteString(renderMenuItemsHTML(it.Children, currentPath))
		}
		b.WriteString("</li>")
	}
	b.WriteString("</ul>")
	return b.String()
}

// TemplateFuncs returns safe html/template & primitives/view helper functions uniting
// MVC templates with the active Admin theme, tokens, menus, widgets, #wpadminbar, and custom fields.
func (b *UnifiedThemeBridge) TemplateFuncs() template.FuncMap {
	pathHref := func(sub string) string {
		if sub == "" || sub == "/" {
			return "/"
		}
		if !strings.HasPrefix(sub, "/") {
			return "/" + sub
		}
		return sub
	}

	stylesheetURLFn := func(args ...any) string {
		rc := b.extractTemplateCtx(args)
		href := "/assets/theme.css"
		if b != nil && strings.TrimSpace(b.StylesheetHref) != "" {
			href = strings.TrimSpace(b.StylesheetHref)
		}
		if rc.snap == nil {
			return href
		}
		sep := "?"
		if strings.Contains(href, "?") {
			sep = "&"
		}
		if rc.tid != "" {
			href += sep + "tenant=" + url.QueryEscape(rc.tid)
			sep = "&"
		}
		if rc.snap.ThemeID != "" {
			href += sep + "theme=" + url.QueryEscape(rc.snap.ThemeID)
			sep = "&"
		}
		if rc.isDraft {
			href += sep + "draft=1"
			sep = "&"
			sig := rc.pvSig
			if sig == "" && b != nil && b.Panel != nil {
				sig = b.Panel.SignCustomizerPreviewToken(rc.tid, rc.snap.ThemeID)
			}
			if sig != "" {
				href += sep + "pv_sig=" + url.QueryEscape(sig)
				sep = "&"
			}
		}
		if rc.snap.VersionHash != "" {
			href += sep + "ver=" + url.QueryEscape(rc.snap.VersionHash)
		}
		return href
	}

	pageTitleFn := func(ctxArg any) string {
		switch v := ctxArg.(type) {
		case ThemePageData:
			return v.Title
		case *ThemePageData:
			if v != nil {
				return v.Title
			}
		case view.PageData:
			return v.Title
		case *view.PageData:
			if v != nil {
				return v.Title
			}
		case map[string]any:
			if s, ok := v["Title"].(string); ok {
				return s
			}
			if s, ok := v["title"].(string); ok {
				return s
			}
		}
		return ""
	}

	return template.FuncMap{
		"pageTitle":          pageTitleFn,
		"themeStylesheetURL": stylesheetURLFn,
		"themeStylesheetTag": func(args ...any) template.HTML {
			href := stylesheetURLFn(args...)
			return template.HTML(`<link id="rg-theme-stylesheet" data-raw-theme-css rel="stylesheet" href="` + html.EscapeString(href) + `">`)
		},
		"themeTone": func(args ...any) string {
			rc := b.extractTemplateCtx(args)
			if rc.forceCS == "light" || rc.forceCS == "dark" {
				return rc.forceCS
			}
			if rc.snap != nil && b != nil && b.Panel != nil {
				th := b.Panel.ActiveThemeForTenant(rc.tid)
				if th.PaletteTone != "" {
					return th.PaletteTone
				}
			}
			return "light"
		},
		"themeColorSchemeMeta": func(args ...any) template.HTML {
			rc := b.extractTemplateCtx(args)
			mode := "light dark"
			if rc.snap != nil && rc.snap.ResolvedStyles.ColorSchemeMode != "" {
				mode = rc.snap.ResolvedStyles.ColorSchemeMode
			}
			if rc.forceCS == "light" || rc.forceCS == "dark" {
				mode = rc.forceCS
			}
			return template.HTML(`<meta name="color-scheme" content="` + html.EscapeString(mode) + `">`)
		},
		"themeToken": func(tokenName string, args ...any) string {
			rc := b.extractTemplateCtx(args)
			if rc.snap == nil {
				return ""
			}
			st := rc.snap.ResolvedStyles
			switch strings.TrimSpace(tokenName) {
			case "--raw-bg":
				return st.BackgroundColor
			case "--raw-surface":
				return st.SurfaceColor
			case "--raw-text":
				return st.TextColor
			case "--raw-muted":
				return st.MutedColor
			case "--raw-primary":
				return st.PrimaryColor
			case "--raw-primary-hover":
				return st.PrimaryHoverColor
			case "--raw-border":
				return st.BorderColor
			default:
				if st.CustomTokens != nil {
					return st.CustomTokens[strings.TrimSpace(tokenName)]
				}
				return ""
			}
		},
		"cmsSiteTitle": func(args ...any) string {
			rc := b.extractTemplateCtx(args)
			t, _ := b.siteIdentity(rc.tid)
			return t
		},
		"cmsSiteTagline": func(args ...any) string {
			rc := b.extractTemplateCtx(args)
			_, tg := b.siteIdentity(rc.tid)
			return tg
		},
		"cmsMenuHTML": func(location string, args ...any) template.HTML {
			if b == nil || b.Panel == nil {
				return ""
			}
			rc := b.extractTemplateCtx(args)
			menu, ok := b.Panel.ResolveMenuForLocation(rc.tid, location)
			if (!ok || len(menu.Items) == 0) && location == "primary" {
				menu, _ = b.Panel.GetMenu(rc.tid, "primary_header")
			}
			return template.HTML(renderMenuItemsHTML(menu.Items, rc.path))
		},
		"cmsWidgetArea": func(first any, rest ...any) template.HTML {
			if b == nil || b.Panel == nil {
				return ""
			}
			var areaID string
			var ctxArgs []any
			if s, ok := first.(string); ok {
				areaID = s
				ctxArgs = rest
			} else {
				ctxArgs = []any{first}
				if len(rest) > 0 {
					if s, ok := rest[0].(string); ok {
						areaID = s
					}
				}
			}
			rc := b.extractTemplateCtx(ctxArgs)
			return template.HTML(b.Panel.RenderPublicWidgetAreaHTML(rc.tid, areaID, pathHref))
		},
		"cmsHasSidebar": func(args ...any) bool {
			if b == nil || b.Panel == nil {
				return false
			}
			rc := b.extractTemplateCtx(args)
			return strings.TrimSpace(b.Panel.RenderPublicWidgetAreaHTML(rc.tid, "primary-sidebar", pathHref)) != ""
		},
		"cmsAdminBar": func(args ...any) template.HTML {
			if b == nil || b.Panel == nil {
				return ""
			}
			rc := b.extractTemplateCtx(args)
			if rc.pr == nil {
				return ""
			}
			prefs := b.Panel.GetScreenPreferences(rc.pr)
			if prefs.ShowToolbarOnSite != nil && !*prefs.ShowToolbarOnSite {
				return ""
			}
			siteTitle, _ := b.siteIdentity(rc.tid)
			return template.HTML(rawadmin.RenderFrontendAdminBarHTML(b.Panel, rawadmin.FrontendAdminBarOptions{
				SiteTitle:       siteTitle,
				AdminPrefix:     b.Panel.Prefix(),
				Principal:       rc.pr,
				LogoutURL:       rc.logoutURL,
				LogoutCSRFToken: rc.csrfToken,
				LogoutCSRFName:  "_csrf",
			}))
		},
		"cmsHeaderHTML": func(args ...any) template.HTML {
			if b == nil || b.Panel == nil {
				return ""
			}
			rc := b.extractTemplateCtx(args)
			siteTitle, tagline := b.siteIdentity(rc.tid)
			menu, _ := b.Panel.ResolveMenuForLocation(rc.tid, "primary")
			if len(menu.Items) == 0 {
				menu, _ = b.Panel.GetMenu(rc.tid, "primary_header")
			}
			navHTML := renderMenuItemsHTML(menu.Items, rc.path)
			if navHTML == "" {
				curAttr := ""
				if rc.path == "/" {
					curAttr = ` aria-current="page"`
				}
				navHTML = `<ul><li><a href="/"` + curAttr + `>Home</a></li></ul>`
			}
			if rc.snap != nil {
				if customHdr := rawadmin.ExecuteThemeTemplateSlots(rc.snap.ResolvedParts["header.html"], map[string]string{
					"site_title":   html.EscapeString(siteTitle),
					"site_tagline": html.EscapeString(tagline),
					"home_url":     "/",
					"nav_primary":  navHTML,
				}); customHdr != "" {
					return template.HTML(customHdr)
				}
			}
			var hdr strings.Builder
			hdr.WriteString(`<header class="wp-block-template-header"><div class="wp-block-header-inner"><div>`)
			fmt.Fprintf(&hdr, `<p class="wp-block-site-title"><a href="/">%s</a></p>`, html.EscapeString(siteTitle))
			showTagline := true
			if rc.snap != nil {
				showTagline = rc.snap.ResolvedStyles.HeaderTaglineVisible
			}
			if showTagline && tagline != "" {
				fmt.Fprintf(&hdr, `<p class="wp-block-site-tagline">%s</p>`, html.EscapeString(tagline))
			}
			hdr.WriteString(`</div><nav class="wp-block-navigation" aria-label="Primary">`)
			hdr.WriteString(navHTML)
			hdr.WriteString(`</nav></div></header>`)
			return template.HTML(hdr.String())
		},
		"cmsFooterHTML": func(args ...any) template.HTML {
			if b == nil || b.Panel == nil {
				return ""
			}
			rc := b.extractTemplateCtx(args)
			f1 := b.Panel.RenderPublicWidgetAreaHTML(rc.tid, "footer-1", pathHref)
			f2 := b.Panel.RenderPublicWidgetAreaHTML(rc.tid, "footer-2", pathHref)
			f3 := b.Panel.RenderPublicWidgetAreaHTML(rc.tid, "footer-3", pathHref)
			var ftrWidgets string
			if f1 != "" || f2 != "" || f3 != "" {
				ftrWidgets = `<div class="wp-block-footer-widgets">` + f1 + f2 + f3 + `</div>`
			}
			footerMenu, _ := b.Panel.ResolveMenuForLocation(rc.tid, "footer")
			var ftrNav string
			if len(footerMenu.Items) > 0 {
				ftrNav = `<nav class="wp-block-footer-navigation" aria-label="Footer">` + renderMenuItemsHTML(footerMenu.Items, rc.path) + `</nav>`
			}
			credit := "Powered by RawGo Publishing."
			if rc.snap != nil && rc.snap.ResolvedStyles.FooterCreditText != "" {
				credit = rc.snap.ResolvedStyles.FooterCreditText
			}
			if rc.snap != nil {
				if customFtr := rawadmin.ExecuteThemeTemplateSlots(rc.snap.ResolvedParts["footer.html"], map[string]string{
					"footer_widgets": ftrWidgets,
					"nav_footer":     ftrNav,
					"footer_credit":  html.EscapeString(credit),
				}); customFtr != "" {
					return template.HTML(customFtr)
				}
			}
			var ftr strings.Builder
			ftr.WriteString(`<footer class="wp-block-template-footer">`)
			ftr.WriteString(ftrWidgets)
			ftr.WriteString(ftrNav)
			ftr.WriteString(`<div class="wp-block-footer-inner">`)
			fmt.Fprintf(&ftr, `<span>%s</span>`, html.EscapeString(credit))
			fmt.Fprintf(&ftr, `<span><a href="/feed.xml">RSS</a> &middot; <a href="/sitemap.xml">Sitemap</a> &middot; <a href="%s">Admin</a></span>`, html.EscapeString(b.Panel.Prefix()))
			ftr.WriteString(`</div></footer>`)
			return template.HTML(ftr.String())
		},
		"cmsField": func(item rawadmin.ContentItem, fieldName string) any {
			if item.Fields == nil {
				return ""
			}
			return item.Fields[fieldName]
		},
		"cmsOption": func(pageSlug, fieldName string) any {
			if b == nil || b.Panel == nil {
				return ""
			}
			vals := b.Panel.GetOptionsValues("", pageSlug)
			return vals[fieldName]
		},
		"bookingRRULE": func(rrule string, exDates ...string) string {
			return rawadmin.DescribeBookingRRULE(rrule, exDates)
		},
	}
}

// ThemePageData builds request-aware ThemePageData on Pack for custom Go MVC controllers.
func (p *Pack) ThemePageData(r *http.Request, title string, data any) ThemePageData {
	if p != nil && p.ThemeBridge != nil {
		return p.ThemeBridge.BuildThemePageData(r, title, data)
	}
	var out ThemePageData
	if p != nil && p.app != nil {
		pd := p.app.PageData(r, title, data)
		out.Title = pd.Title
		out.CSRFToken = pd.CSRFToken
		out.CurrentPath = pd.CurrentPath
		out.User = pd.User
		out.Data = pd.Data
	} else {
		out.Title = title
		out.Data = data
	}
	return out
}

// RenderThemeView renders a named template in app.Views using request-aware ThemePageData
// (sharing active theme CSS, header/footer template parts, menus, widgets, #wpadminbar, and Customizer draft preview).
func (p *Pack) RenderThemeView(w http.ResponseWriter, r *http.Request, status int, page, title string, data any) error {
	if p == nil || p.app == nil || p.app.Views == nil {
		return fmt.Errorf("admin: Pack is not attached to core.App")
	}
	tpd := p.ThemePageData(r, title, data)
	if tpd.IsDraftPreview {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	return p.app.Views.Render(w, r, status, page, tpd)
}

// RenderTypedThemeView renders a generic view.TypedView[T] wrapped in request-aware ThemePageData.
func RenderTypedThemeView[T any](p *Pack, w http.ResponseWriter, r *http.Request, status int, tv view.TypedView[T], title string, props T) error {
	if p == nil {
		return fmt.Errorf("admin: nil Pack")
	}
	return p.RenderThemeView(w, r, status, tv.Name, title, props)
}

// MountPublicSite mounts the unified Block-Theme PublicSiteHandler onto app.Router under prefix (defaults to "/").
func (p *Pack) MountPublicSite(prefix string, opts ...rawadmin.PublicSiteOptions) {
	if p == nil || p.app == nil || p.app.Router == nil {
		return
	}
	var pubOpts rawadmin.PublicSiteOptions
	if len(opts) > 0 {
		pubOpts = opts[0]
	}
	mountPrefix := strings.TrimSpace(prefix)
	if mountPrefix == "" {
		mountPrefix = "/"
	}
	if pubOpts.BasePath == "" && mountPrefix != "/" {
		pubOpts.BasePath = mountPrefix
	}
	p.app.Router.Mount(mountPrefix, p.PublicSiteHandler(pubOpts))
}

// MountThemeFS mounts an embed.FS or disk directory theme onto Pack.Panel and refreshes unified MVC ViewSources.
func (p *Pack) MountThemeFS(id string, fsys fs.FS) (rawadmin.ThemeSpec, error) {
	if p == nil || p.Panel == nil {
		return rawadmin.ThemeSpec{}, fmt.Errorf("admin: Panel is not attached")
	}
	spec, err := p.Panel.MountThemeFS(id, fsys)
	if err != nil {
		return rawadmin.ThemeSpec{}, err
	}
	if p.ThemeBridge != nil {
		p.ThemeBridge.SyncTenant("")
	}
	return spec, nil
}

// SetAppThemeOverrides updates Layer 4 programmatic overrides on Pack.Panel and refreshes unified MVC ViewSources/CSS.
func (p *Pack) SetAppThemeOverrides(ov rawadmin.ThemeAppOverrides) error {
	if p == nil || p.Panel == nil {
		return fmt.Errorf("admin: Panel is not attached")
	}
	return p.Panel.SetAppThemeOverrides(ov)
}
