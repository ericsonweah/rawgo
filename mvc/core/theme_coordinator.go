package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing/fstest"

	rawassets "github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/css"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/view"
)

const canonicalStandaloneThemeLayoutBlade = `<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>@if($Title){{ $Title }} — @endif{{ themeOption("site_title", "RawGo Application") }}</title>
  @themeHead
  @yield('head')
</head>
<body class="raw-theme-body wp-block-theme-body">
  @themeBodyOpen
  <div class="wp-site-blocks">
    <header class="wp-block-template-header">
      <div class="wp-block-header-inner">
        <div>
          <p class="wp-block-site-title"><a href="/">{{ themeOption("site_title", "RawGo Application") }}</a></p>
        </div>
        <nav class="wp-block-navigation" aria-label="Primary">@themeMenu('primary')</nav>
      </div>
    </header>
    <main id="wp--skip-link--target" class="wp-block-main">
      @yield('content')
    </main>
    <footer class="wp-block-template-footer">
      <div class="wp-block-footer-inner">
        <span>{{ themeOption("footer_credit", "Powered by RawGo.") }}</span>
      </div>
    </footer>
  </div>
  @stack('scripts')
  @yield('scripts')
</body>
</html>
`

const canonicalStandaloneThemeShellBlade = `<!DOCTYPE html>
<html lang="en" @themeAttrs>
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>@if($title){{ $title }} — @endif{{ themeOption("site_title", "RawGo Application") }}</title>
  @themeHead
</head>
<body class="raw-theme-body wp-block-theme-body">
  @themeBodyOpen
  <div class="wp-site-blocks">
    <main id="wp--skip-link--target" class="wp-block-main">
      {!! $slot !!}
    </main>
  </div>
</body>
</html>
`

type pinnedThemeCtxKey struct{}

// WithPinnedTheme returns a request context that pins theme resolution to themeNameOrSlug
// regardless of the tenant's active theme.
func WithPinnedTheme(ctx context.Context, themeNameOrSlug string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, pinnedThemeCtxKey{}, view.ThemeNameSlug(themeNameOrSlug))
}

// PinnedThemeFromContext returns the route-pinned theme slug when present.
func PinnedThemeFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	v, ok := ctx.Value(pinnedThemeCtxKey{}).(string)
	return v, ok && v != ""
}

// AdminThemeProvider allows mvc/packs/admin (or any Admin integration) to plug into
// core.ThemeCoordinator without introducing a dependency from mvc/core onto primitives/admin.
type AdminThemeProvider interface {
	ServeStylesheetHTTP(w http.ResponseWriter, r *http.Request)
	ResolveRequestRenderOptions(r *http.Request, pinnedTheme string) (view.RenderOptions, bool)
	RenderMenuHTML(r *http.Request, location string) string
	RenderWidgetAreaHTML(r *http.Request, areaID string) string
	RenderAdminBarHTML(r *http.Request) string
	LookupThemeOption(r *http.Request, key, fallback string) string
	ResolveThemeStylesheetURL(r *http.Request, explicitTheme string) (href, tone, colorSchemeMeta string)
}

// DiscoveredTheme describes a theme discovered from resources/views/layouts/themes/
// (Tier 1 single file, Tier 2 sidecar, or Tier 3 package directory) or themes/<slug>/.
type DiscoveredTheme struct {
	ID                 string
	RawName            string
	Title              string
	Tier               string // "single-file", "sidecar", or "package"
	LayoutView         string // e.g. "layouts/themes/MyFirstTheme" or "layouts/themes/MyFirstTheme/layout"
	ParentID           string
	PaletteTone        string
	CleanedLayoutBlade string
	ExtractedCSS       string
	CustomizerCSS      string
	Package            *css.ThemePackage
	ThemeFS            fs.FS
}

// CoreThemeSnapshot is an immutable, lock-free compiled snapshot for standalone MVC theming.
type CoreThemeSnapshot struct {
	TenantID      string
	ThemeID       string
	PaletteTone   string
	ColorScheme   string
	VersionHash   string
	ETag          string
	CSSBytes      []byte
	GzipBytes     []byte
	RenderOptions view.RenderOptions
}

// ThemeCoordinatorConfig configures core.ThemeCoordinator.
type ThemeCoordinatorConfig struct {
	AppName       string
	ViewsDir      string
	ViewsFS       fs.FS
	ThemesDir     string
	ThemesFS      fs.FS
	ActiveThemeID string
	DevReload     bool
	Views         *view.Engine
	VirtualAssets *rawassets.DynamicSource
	LegacyAssets  *view.AssetManager
}

// ThemeCoordinator orchestrates 3-tier Layout-as-Theme discovery (resources/views/layouts/themes/*),
// per-tenant active theme state, route-pinned theme resolution, virtual /assets/theme.css &
// /assets/_themes/<slug>/* publishing, and per-request view.RenderOptions snapshots.
type ThemeCoordinator struct {
	cfg ThemeCoordinatorConfig

	mu             sync.RWMutex
	discovered     map[string]DiscoveredTheme
	discoveredList []DiscoveredTheme
	cleanedAppFS   fstest.MapFS
	tenantActive   map[string]string
	defaultActive  string
	registry       *css.ThemeRegistry
	adminProvider  AdminThemeProvider

	snapshots atomic.Pointer[map[string]*CoreThemeSnapshot]
}

// NewThemeCoordinator constructs a ThemeCoordinator, registers universal Blade theme directives
// and helper functions on Views, discovers layout themes, and publishes initial virtual assets.
func NewThemeCoordinator(cfg ThemeCoordinatorConfig) (*ThemeCoordinator, error) {
	tc := &ThemeCoordinator{
		cfg:           cfg,
		discovered:    make(map[string]DiscoveredTheme),
		cleanedAppFS:  make(fstest.MapFS),
		tenantActive:  make(map[string]string),
		defaultActive: view.ThemeNameSlug(cfg.ActiveThemeID),
		registry:      css.NewThemeRegistry(css.ProfileFull),
	}
	tc.registry.SetAssetURLPrefix("/assets/_themes")
	initMap := make(map[string]*CoreThemeSnapshot)
	tc.snapshots.Store(&initMap)

	if tc.cfg.Views != nil {
		tc.registerViewDirectivesAndFuncs(tc.cfg.Views)
	}
	if _, err := tc.DiscoverAndSync(); err != nil {
		return nil, err
	}
	return tc, nil
}

// SetAdminBridge attaches or detaches an AdminThemeProvider (such as mvc/packs/admin.UnifiedThemeBridge).
func (tc *ThemeCoordinator) SetAdminBridge(provider AdminThemeProvider) {
	if tc == nil {
		return
	}
	tc.mu.Lock()
	tc.adminProvider = provider
	tc.mu.Unlock()
	tc.InvalidateSnapshots()
}

// InvalidateSnapshots clears cached immutable snapshots so the next request rebuilds atomically.
func (tc *ThemeCoordinator) InvalidateSnapshots() {
	if tc == nil {
		return
	}
	empty := make(map[string]*CoreThemeSnapshot)
	tc.snapshots.Store(&empty)
}

// DiscoveredThemes returns all discovered developer themes sorted by slug.
func (tc *ThemeCoordinator) DiscoveredThemes() []DiscoveredTheme {
	if tc == nil {
		return nil
	}
	tc.mu.RLock()
	defer tc.mu.RUnlock()
	out := make([]DiscoveredTheme, len(tc.discoveredList))
	copy(out, tc.discoveredList)
	return out
}

// ThemeByID looks up a discovered theme by PascalCase name or kebab-case slug.
func (tc *ThemeCoordinator) ThemeByID(nameOrSlug string) (DiscoveredTheme, bool) {
	if tc == nil {
		return DiscoveredTheme{}, false
	}
	slug := view.ThemeNameSlug(nameOrSlug)
	tc.mu.RLock()
	defer tc.mu.RUnlock()
	dt, ok := tc.discovered[slug]
	return dt, ok
}

// CleanedAppThemesFS returns an in-memory fs.FS containing cleaned (CSP-safe, @themeStyle-stripped,
// theme-slug-annotated) layouts/themes/* templates so @extends('layouts.themes.MyFirstTheme') resolves
// cleanly in both standalone MVC and Admin-bridged modes.
func (tc *ThemeCoordinator) CleanedAppThemesFS() fs.FS {
	if tc == nil {
		return nil
	}
	tc.mu.RLock()
	defer tc.mu.RUnlock()
	if len(tc.cleanedAppFS) == 0 {
		return nil
	}
	cp := make(fstest.MapFS, len(tc.cleanedAppFS))
	for k, v := range tc.cleanedAppFS {
		cp[k] = v
	}
	return cp
}

// ViewsFS returns the configured embedded ViewsFS (unwrapped to the views root if needed).
func (tc *ThemeCoordinator) ViewsFS() fs.FS {
	if tc == nil || tc.cfg.ViewsFS == nil {
		return nil
	}
	return unwrapViewsRootFS(tc.cfg.ViewsFS)
}

// SetActiveTheme sets the active theme slug for tenantID ("" for default/global tenant) in standalone MVC mode.
func (tc *ThemeCoordinator) SetActiveTheme(tenantID, nameOrSlug string) error {
	if tc == nil {
		return errors.New("core: nil ThemeCoordinator")
	}
	slug := view.ThemeNameSlug(nameOrSlug)
	if slug == "" {
		return errors.New("core: theme identifier must not be empty")
	}
	tid := strings.TrimSpace(tenantID)
	tc.mu.Lock()
	if _, exists := tc.discovered[slug]; !exists {
		tc.mu.Unlock()
		return fmt.Errorf("core: unknown theme %q", nameOrSlug)
	}
	if err := tc.registry.SetActiveTheme(tid, slug); err != nil {
		tc.mu.Unlock()
		return err
	}
	if tid == "" {
		tc.defaultActive = slug
	} else {
		tc.tenantActive[tid] = slug
	}
	tc.mu.Unlock()

	tc.InvalidateSnapshots()
	tc.publishStandaloneAssets()
	return nil
}

// ActiveThemeID returns the active theme slug for tenantID.
func (tc *ThemeCoordinator) ActiveThemeID(tenantID string) string {
	if tc == nil {
		return ""
	}
	tid := strings.TrimSpace(tenantID)
	tc.mu.RLock()
	defer tc.mu.RUnlock()
	if tid != "" {
		if s := tc.tenantActive[tid]; s != "" {
			return s
		}
	}
	if tc.defaultActive != "" {
		return tc.defaultActive
	}
	if len(tc.discoveredList) > 0 {
		return tc.discoveredList[0].ID
	}
	return "default"
}

// PinTheme returns route middleware that pins a specific theme (by PascalCase name or kebab slug)
// on matching routes while allowing other routes to follow the site's active theme.
func (tc *ThemeCoordinator) PinTheme(themeNameOrSlug string) func(http.Handler) http.Handler {
	slug := view.ThemeNameSlug(themeNameOrSlug)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithPinnedTheme(r.Context(), slug)))
		})
	}
}

// DiscoverAndSync scans ViewsFS, ViewsDir, ThemesFS, and ThemesDir for Tier 1/2/3 themes,
// updates the standalone css.ThemeRegistry and virtual assets, and invalidates cached snapshots.
func (tc *ThemeCoordinator) DiscoverAndSync() ([]DiscoveredTheme, error) {
	if tc == nil {
		return nil, nil
	}
	byID := make(map[string]DiscoveredTheme)
	cleanedApp := make(fstest.MapFS)

	// 1. Embedded ViewsFS (production single-binary)
	if vfs := unwrapViewsRootFS(tc.cfg.ViewsFS); vfs != nil {
		if err := scanLayoutsThemesFS(vfs, byID, cleanedApp); err != nil {
			return nil, err
		}
	}
	// 2. Disk ViewsDir (local dev or hybrid overrides)
	if dir := strings.TrimSpace(tc.cfg.ViewsDir); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if err := scanLayoutsThemesFS(os.DirFS(dir), byID, cleanedApp); err != nil {
				return nil, err
			}
		}
	}
	// 3. Optional classic ThemesFS / ThemesDir
	if tc.cfg.ThemesFS != nil {
		if err := scanClassicThemesFS(tc.cfg.ThemesFS, byID); err != nil {
			return nil, err
		}
	}
	if tdir := strings.TrimSpace(tc.cfg.ThemesDir); tdir != "" {
		if info, err := os.Stat(tdir); err == nil && info.IsDir() {
			if err := scanClassicThemesFS(os.DirFS(tdir), byID); err != nil {
				return nil, err
			}
		}
	}

	keys := make([]string, 0, len(byID))
	for k := range byID {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	reg := css.NewThemeRegistry(css.ProfileFull)
	reg.SetAssetURLPrefix("/assets/_themes")
	// Always register a built-in default theme so standalone MVC apps with zero theme files still compile /assets/theme.css cleanly.
	defaultPkg := defaultStandaloneThemePackage(tc.cfg.AppName)
	_ = reg.RegisterTheme(defaultPkg)

	list := make([]DiscoveredTheme, 0, len(keys))
	for _, k := range keys {
		dt := byID[k]
		if dt.Package != nil {
			if err := reg.RegisterTheme(dt.Package); err != nil {
				return nil, err
			}
		}
		list = append(list, dt)
	}

	tc.mu.Lock()
	tc.discovered = byID
	tc.discoveredList = list
	tc.cleanedAppFS = cleanedApp
	activeSlug := tc.defaultActive
	if activeSlug == "" && len(list) == 1 {
		activeSlug = list[0].ID
		tc.defaultActive = activeSlug
	}
	if activeSlug != "" {
		if _, ok := byID[activeSlug]; ok {
			_ = reg.SetActiveTheme("", activeSlug)
		}
	}
	for tid, slug := range tc.tenantActive {
		if _, ok := byID[slug]; ok {
			_ = reg.SetActiveTheme(tid, slug)
		}
	}
	tc.registry = reg
	hasAdmin := tc.adminProvider != nil
	tc.mu.Unlock()

	tc.InvalidateSnapshots()
	if !hasAdmin {
		tc.publishStandaloneAssets()
	}
	if tc.cfg.Views != nil {
		_ = tc.cfg.Views.SetViewSources(tc.buildStandaloneViewSources("", "")...)
	}
	return list, nil
}

func (tc *ThemeCoordinator) publishStandaloneAssets() {
	if tc == nil || tc.cfg.VirtualAssets == nil {
		return
	}
	updates := make(map[string][]byte)
	snap := tc.ResolveStandaloneSnapshot("", "")
	if snap != nil && len(snap.CSSBytes) > 0 {
		updates["theme.css"] = snap.CSSBytes
		if tc.cfg.LegacyAssets != nil {
			tc.cfg.LegacyAssets.Register("theme.css", "text/css; charset=utf-8", snap.CSSBytes)
		}
	}
	tc.mu.RLock()
	list := append([]DiscoveredTheme(nil), tc.discoveredList...)
	tc.mu.RUnlock()

	for _, dt := range list {
		thSnap := tc.ResolveStandaloneSnapshot("", dt.ID)
		if thSnap != nil && len(thSnap.CSSBytes) > 0 {
			updates["_themes/"+dt.ID+"/theme.css"] = thSnap.CSSBytes
		}
		if dt.Package != nil {
			for relAsset, rawBytes := range dt.Package.Assets {
				cleanRel := strings.TrimPrefix(path.Clean(relAsset), "/")
				if cleanRel != "" && cleanRel != "." && !strings.HasPrefix(cleanRel, "..") {
					updates["_themes/"+dt.ID+"/"+cleanRel] = rawBytes
				}
			}
		}
	}
	if len(updates) > 0 {
		_ = tc.cfg.VirtualAssets.SetBatch(updates)
	}
}

// ResolveStandaloneSnapshot returns the lock-free cached CoreThemeSnapshot for (tenantID, explicitTheme).
func (tc *ThemeCoordinator) ResolveStandaloneSnapshot(tenantID, explicitTheme string) *CoreThemeSnapshot {
	if tc == nil {
		return nil
	}
	hasDiskThemes := false
	hasViewsDirOnDisk := false
	if tc.cfg.DevReload && tc.cfg.ViewsDir != "" {
		if info, err := os.Stat(tc.cfg.ViewsDir); err == nil && info.IsDir() {
			hasViewsDirOnDisk = true
			if tInfo, tErr := os.Stat(filepath.Join(tc.cfg.ViewsDir, "layouts", "themes")); tErr == nil && tInfo.IsDir() {
				hasDiskThemes = true
				tc.refreshDiskThemesQuietly()
			}
		}
	}
	tid := strings.TrimSpace(tenantID)
	reqSlug := view.ThemeNameSlug(explicitTheme)
	key := tid + "|" + reqSlug
	if tc.cfg.DevReload && hasViewsDirOnDisk {
		key += "|disk"
	}

	if !hasDiskThemes {
		if cur := tc.snapshots.Load(); cur != nil {
			if snap, ok := (*cur)[key]; ok {
				return snap
			}
		}
	}

	snap := tc.compileStandaloneSnapshot(tid, reqSlug)
	if !hasDiskThemes {
		tc.mu.Lock()
		old := tc.snapshots.Load()
		oldLen := 0
		if old != nil {
			oldLen = len(*old)
		}
		next := make(map[string]*CoreThemeSnapshot, oldLen+2)
		if old != nil {
			for k, v := range *old {
				next[k] = v
			}
		}
		next[key] = snap
		tc.snapshots.Store(&next)
		tc.mu.Unlock()
	}
	return snap
}

func (tc *ThemeCoordinator) refreshDiskThemesQuietly() {
	byID := make(map[string]DiscoveredTheme)
	cleanedApp := make(fstest.MapFS)
	if vfs := unwrapViewsRootFS(tc.cfg.ViewsFS); vfs != nil {
		_ = scanLayoutsThemesFS(vfs, byID, cleanedApp)
	}
	if dir := strings.TrimSpace(tc.cfg.ViewsDir); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			_ = scanLayoutsThemesFS(os.DirFS(dir), byID, cleanedApp)
		}
	}
	reg := css.NewThemeRegistry(css.ProfileFull)
	reg.SetAssetURLPrefix("/assets/_themes")
	_ = reg.RegisterTheme(defaultStandaloneThemePackage(tc.cfg.AppName))
	keys := make([]string, 0, len(byID))
	for k := range byID {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	list := make([]DiscoveredTheme, 0, len(keys))
	for _, k := range keys {
		dt := byID[k]
		if dt.Package != nil {
			_ = reg.RegisterTheme(dt.Package)
		}
		list = append(list, dt)
	}
	tc.mu.Lock()
	tc.discovered = byID
	tc.discoveredList = list
	tc.cleanedAppFS = cleanedApp
	if tc.defaultActive == "" && len(list) == 1 {
		tc.defaultActive = list[0].ID
	}
	if tc.defaultActive != "" {
		_ = reg.SetActiveTheme("", tc.defaultActive)
	}
	for t, s := range tc.tenantActive {
		_ = reg.SetActiveTheme(t, s)
	}
	tc.registry = reg
	tc.mu.Unlock()
}

func (tc *ThemeCoordinator) compileStandaloneSnapshot(tid, explicitSlug string) *CoreThemeSnapshot {
	tc.mu.RLock()
	reg := tc.registry
	targetSlug := explicitSlug
	if targetSlug == "" {
		if tid != "" && tc.tenantActive[tid] != "" {
			targetSlug = tc.tenantActive[tid]
		} else if tc.defaultActive != "" {
			targetSlug = tc.defaultActive
		} else if len(tc.discoveredList) > 0 {
			targetSlug = tc.discoveredList[0].ID
		} else {
			targetSlug = "default"
		}
	}
	dt, hasDT := tc.discovered[targetSlug]
	tc.mu.RUnlock()

	cssSnap, err := reg.ResolveSnapshot(tid, targetSlug, false)
	var rawCSS string
	if err == nil && cssSnap != nil && cssSnap.Bundle != nil {
		rawCSS = cssSnap.Bundle.CSS
	} else {
		rawCSS = css.DefaultBundle().CSS
	}
	if hasDT && strings.TrimSpace(dt.CustomizerCSS) != "" {
		if cleanOv, sErr := css.SanitizeThemePackageCSS(dt.CustomizerCSS); sErr == nil && cleanOv != "" {
			rawCSS += "\n@layer overrides {\n" + cleanOv + "\n}\n"
		}
	}

	cssBytes := []byte(rawCSS)
	sum := sha256.Sum256(cssBytes)
	verHash := hex.EncodeToString(sum[:])[:12]
	etag := `"` + hex.EncodeToString(sum[:])[:16] + `"`

	var gzBuf bytes.Buffer
	if gz := acquireThemeGzipWriter(&gzBuf); gz != nil {
		_, _ = gz.Write(cssBytes)
		_ = gz.Close()
		releaseThemeGzipWriter(gz)
	}

	sources := tc.buildStandaloneViewSources(tid, targetSlug)
	preparedSources, pErr := view.PrepareViewSources(sources...)
	if pErr != nil {
		preparedSources = sources
	}

	dynLayout := "layouts/theme"
	if hasDT && dt.LayoutView != "" {
		dynLayout = dt.LayoutView
	}
	tone := "light"
	if hasDT && dt.PaletteTone != "" {
		tone = dt.PaletteTone
	}

	ro := view.RenderOptions{
		Sources: preparedSources,
		DynamicThemes: map[string]string{
			"layouts/theme": dynLayout,
			"theme/layout":  dynLayout,
		},
		SPALayoutID: targetSlug + "@" + verHash,
	}

	return &CoreThemeSnapshot{
		TenantID:      tid,
		ThemeID:       targetSlug,
		PaletteTone:   tone,
		ColorScheme:   "light dark",
		VersionHash:   verHash,
		ETag:          etag,
		CSSBytes:      cssBytes,
		GzipBytes:     gzBuf.Bytes(),
		RenderOptions: ro,
	}
}

func (tc *ThemeCoordinator) buildStandaloneViewSources(tid, targetSlug string) []view.ViewSource {
	var sources []view.ViewSource
	tc.mu.RLock()
	if targetSlug == "" {
		if tid != "" && tc.tenantActive[tid] != "" {
			targetSlug = tc.tenantActive[tid]
		} else if tc.defaultActive != "" {
			targetSlug = tc.defaultActive
		} else if len(tc.discoveredList) > 0 {
			targetSlug = tc.discoveredList[0].ID
		}
	}
	// Active theme -> parent theme chain
	seen := make(map[string]bool, 8)
	cur := targetSlug
	idx := 0
	for cur != "" && !seen[cur] && idx < 8 {
		seen[cur] = true
		dt, ok := tc.discovered[cur]
		if !ok {
			break
		}
		layerName := "active"
		if dt.ParentID != "" && idx == 0 {
			layerName = "child"
		} else if idx > 0 {
			layerName = "parent"
		}
		if dt.ThemeFS != nil {
			sources = append(sources, view.ViewSource{Name: layerName, FS: dt.ThemeFS})
		}
		cur = dt.ParentID
		idx++
	}
	var cleanedCopy fstest.MapFS
	if len(tc.cleanedAppFS) > 0 {
		cleanedCopy = make(fstest.MapFS, len(tc.cleanedAppFS))
		for k, v := range tc.cleanedAppFS {
			cleanedCopy[k] = v
		}
	}
	tc.mu.RUnlock()

	if len(cleanedCopy) > 0 {
		sources = append(sources, view.ViewSource{Name: "app", FS: cleanedCopy})
	}
	if vfs := unwrapViewsRootFS(tc.cfg.ViewsFS); vfs != nil {
		sources = append(sources, view.ViewSource{Name: "app", FS: vfs})
	}
	if dir := strings.TrimSpace(tc.cfg.ViewsDir); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			sources = append(sources, view.ViewSource{Name: "app", FS: os.DirFS(dir)})
		}
	}

	sources = append(sources, view.ViewSource{Name: "theme", FS: canonicalStandaloneThemeMapFS})
	return sources
}

var canonicalStandaloneThemeMapFS = fstest.MapFS{
	"layouts/theme.blade.html":          &fstest.MapFile{Data: []byte(canonicalStandaloneThemeLayoutBlade)},
	"templates/theme/layout.blade.html": &fstest.MapFile{Data: []byte(canonicalStandaloneThemeLayoutBlade)},
	"components/theme-shell.blade.html": &fstest.MapFile{Data: []byte(canonicalStandaloneThemeShellBlade)},
}

var themeGzipWriterPool = sync.Pool{}

func acquireThemeGzipWriter(dst *bytes.Buffer) *gzip.Writer {
	if v := themeGzipWriterPool.Get(); v != nil {
		gz := v.(*gzip.Writer)
		gz.Reset(dst)
		return gz
	}
	gz, err := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	if err != nil {
		return nil
	}
	return gz
}

func releaseThemeGzipWriter(gz *gzip.Writer) {
	if gz == nil {
		return
	}
	themeGzipWriterPool.Put(gz)
}

type lazyThemeRenderResolver struct {
	tc   *ThemeCoordinator
	req  *http.Request
	once sync.Once
	ro   view.RenderOptions
	ok   bool
}

func (l *lazyThemeRenderResolver) ResolveRenderOptions(ctx context.Context) (view.RenderOptions, bool) {
	l.once.Do(func() {
		req := l.req
		lookupCtx := ctx
		if lookupCtx == nil && req != nil {
			lookupCtx = req.Context()
		}
		if req != nil && lookupCtx != nil && lookupCtx != req.Context() {
			req = req.WithContext(lookupCtx)
		}
		pinned, _ := PinnedThemeFromContext(lookupCtx)

		l.tc.mu.RLock()
		adminProv := l.tc.adminProvider
		l.tc.mu.RUnlock()

		var ro view.RenderOptions
		var ok bool
		if adminProv != nil {
			ro, ok = adminProv.ResolveRequestRenderOptions(req, pinned)
		}
		if !ok {
			tid := store.CurrentTenantID(lookupCtx)
			snap := l.tc.ResolveStandaloneSnapshot(tid, pinned)
			if snap != nil {
				ro = snap.RenderOptions
				ok = true
			}
		}
		if !ok {
			return
		}
		if ro.CSPNonce == "" {
			ro.CSPNonce = security.CSPNonceFromContext(lookupCtx)
		}
		ro.ExtraFuncs = l.tc.requestBoundFuncs(req)
		ro.ExtraDirectives = l.tc.requestBoundDirectives(req)
		l.ro = ro
		l.ok = true
	})
	return l.ro, l.ok
}

// WithBoundRenderOptions attaches ro onto r.Context() populated with request-bound
// ExtraFuncs, ExtraDirectives, and CSPNonce (useful when an inner handler refines tenant context).
func (tc *ThemeCoordinator) WithBoundRenderOptions(r *http.Request, ro view.RenderOptions) context.Context {
	if r == nil {
		return view.WithRenderOptions(context.Background(), ro)
	}
	if ro.CSPNonce == "" {
		ro.CSPNonce = security.CSPNonceFromContext(r.Context())
	}
	ro.ExtraFuncs = tc.requestBoundFuncs(r)
	ro.ExtraDirectives = tc.requestBoundDirectives(r)
	return view.WithRenderOptions(r.Context(), ro)
}

// Middleware attaches a lazy request-scoped theme RenderOptionsResolver onto r.Context()
// so Engine.Render calls automatically inherit tenant active theme, Customizer draft preview,
// CSP nonce, and route-pinned overrides while non-HTML routes (JSON APIs, health checks,
// static assets) incur zero FuncMap or theme snapshot allocations.
func (tc *ThemeCoordinator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tc == nil || r == nil {
			next.ServeHTTP(w, r)
			return
		}
		resolver := &lazyThemeRenderResolver{tc: tc, req: r}
		r = r.WithContext(view.WithRenderOptionsResolver(r.Context(), resolver))
		resolver.req = r
		next.ServeHTTP(w, r)
	})
}

// ServeStylesheetHTTP serves /assets/theme.css (and ?theme=<slug>) with ETag 304 and gzip support,
// delegating to AdminThemeProvider when mvc/packs/admin is attached.
func (tc *ThemeCoordinator) ServeStylesheetHTTP(w http.ResponseWriter, r *http.Request) {
	if tc == nil {
		http.NotFound(w, r)
		return
	}
	tc.mu.RLock()
	adminProv := tc.adminProvider
	tc.mu.RUnlock()
	if adminProv != nil {
		adminProv.ServeStylesheetHTTP(w, r)
		return
	}

	var tid, reqTheme string
	if r != nil {
		tid = store.CurrentTenantID(r.Context())
		if r.URL != nil {
			if tid == "" {
				tid = strings.TrimSpace(r.URL.Query().Get("tenant"))
			}
			reqTheme = view.ThemeNameSlug(r.URL.Query().Get("theme"))
		}
	}
	snap := tc.ResolveStandaloneSnapshot(tid, reqTheme)
	if snap == nil {
		http.NotFound(w, r)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/css; charset=utf-8")
	h.Set("ETag", snap.ETag)
	h.Set("Vary", "Accept-Encoding")
	if r != nil && r.URL != nil && r.URL.Query().Get("ver") != "" {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=60, must-revalidate")
	}
	if r != nil && strings.TrimSpace(r.Header.Get("If-None-Match")) == snap.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	payload := snap.CSSBytes
	if r != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && len(snap.GzipBytes) > 0 {
		h.Set("Content-Encoding", "gzip")
		payload = snap.GzipBytes
	}
	w.WriteHeader(http.StatusOK)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write(payload)
	}
}

func (tc *ThemeCoordinator) resolveStylesheetMetaForRequest(r *http.Request, explicitTheme string) (href, tone, csMeta string) {
	explicitSlug := view.ThemeNameSlug(explicitTheme)
	if explicitSlug == "" && r != nil {
		if p, ok := PinnedThemeFromContext(r.Context()); ok {
			explicitSlug = p
		}
	}
	tc.mu.RLock()
	adminProv := tc.adminProvider
	tc.mu.RUnlock()
	if adminProv != nil {
		return adminProv.ResolveThemeStylesheetURL(r, explicitSlug)
	}

	var tid, forceCS string
	if r != nil {
		tid = store.CurrentTenantID(r.Context())
		if r.URL != nil {
			if cs := strings.TrimSpace(r.URL.Query().Get("color_scheme")); cs == "light" || cs == "dark" {
				forceCS = cs
			}
		}
	}
	snap := tc.ResolveStandaloneSnapshot(tid, explicitSlug)
	if snap == nil {
		return "/assets/theme.css", "light", `<meta name="color-scheme" content="light dark">`
	}
	tone = snap.PaletteTone
	mode := snap.ColorScheme
	if forceCS != "" {
		tone = forceCS
		mode = forceCS
	}
	q := url.Values{}
	if tid != "" {
		q.Set("tenant", tid)
	}
	if snap.ThemeID != "" {
		q.Set("theme", snap.ThemeID)
	}
	if snap.VersionHash != "" {
		q.Set("ver", snap.VersionHash)
	}
	href = "/assets/theme.css"
	if enc := q.Encode(); enc != "" {
		href += "?" + enc
	}
	csMeta = `<meta name="color-scheme" content="` + html.EscapeString(mode) + `">`
	return href, tone, csMeta
}

func (tc *ThemeCoordinator) registerViewDirectivesAndFuncs(eng *view.Engine) {
	eng.AddFuncs(tc.requestBoundFuncs(nil))
	for name, fn := range tc.requestBoundDirectives(nil) {
		eng.Directive(name, fn)
	}
}

func (tc *ThemeCoordinator) requestBoundFuncs(r *http.Request) template.FuncMap {
	return template.FuncMap{
		"themeOption": func(key string, def ...string) string {
			fallback := ""
			if len(def) > 0 {
				fallback = def[0]
			}
			tc.mu.RLock()
			adminProv := tc.adminProvider
			appName := tc.cfg.AppName
			tc.mu.RUnlock()
			if adminProv != nil {
				return adminProv.LookupThemeOption(r, key, fallback)
			}
			if key == "site_title" && fallback == "" && appName != "" {
				return appName
			}
			return fallback
		},
		"themeAsset": func(relPath string, themeOpt ...string) string {
			clean := strings.TrimPrefix(path.Clean(strings.TrimSpace(relPath)), "/")
			if clean == "" || clean == "." || strings.HasPrefix(clean, "..") {
				return ""
			}
			explicit := ""
			if len(themeOpt) > 0 {
				explicit = view.ThemeNameSlug(themeOpt[0])
			}
			if explicit == "" && r != nil {
				if p, ok := PinnedThemeFromContext(r.Context()); ok {
					explicit = p
				}
			}
			if explicit == "" {
				var tid string
				if r != nil {
					tid = store.CurrentTenantID(r.Context())
				}
				explicit = tc.ActiveThemeID(tid)
			}
			return "/assets/_themes/" + url.PathEscape(explicit) + "/" + clean
		},
		"pinnedThemeStyles": func(themeName string) template.HTML {
			href, _, _ := tc.resolveStylesheetMetaForRequest(r, themeName)
			return template.HTML(`<link id="rg-theme-stylesheet" data-raw-theme-css rel="stylesheet" href="` + html.EscapeString(href) + `">`)
		},
	}
}

func (tc *ThemeCoordinator) requestBoundDirectives(r *http.Request) map[string]view.CustomDirectiveFunc {
	parseFirstStringArg := func(expr string) string {
		s := strings.TrimSpace(expr)
		s = strings.Trim(s, `"'`)
		return strings.TrimSpace(s)
	}
	return map[string]view.CustomDirectiveFunc{
		"themeAttrs": func(expr string, _ func(string) (any, error)) (string, error) {
			_, tone, _ := tc.resolveStylesheetMetaForRequest(r, parseFirstStringArg(expr))
			esc := html.EscapeString(tone)
			return `data-raw-theme="` + esc + `" data-rg-theme="` + esc + `"`, nil
		},
		"themeStyles": func(expr string, _ func(string) (any, error)) (string, error) {
			href, _, _ := tc.resolveStylesheetMetaForRequest(r, parseFirstStringArg(expr))
			return `<link id="rg-theme-stylesheet" data-raw-theme-css rel="stylesheet" href="` + html.EscapeString(href) + `">`, nil
		},
		"themeHead": func(expr string, eval func(string) (any, error)) (string, error) {
			href, _, csMeta := tc.resolveStylesheetMetaForRequest(r, parseFirstStringArg(expr))
			var b strings.Builder
			b.WriteString(csMeta)
			b.WriteByte('\n')
			b.WriteString(`<link id="rg-theme-stylesheet" data-raw-theme-css rel="stylesheet" href="` + html.EscapeString(href) + `">`)
			if eval != nil {
				if val, err := eval("$CMSHeadExtrasHTML"); err == nil && val != nil {
					if extra, ok := val.(template.HTML); ok && extra != "" {
						b.WriteByte('\n')
						b.WriteString(string(extra))
					} else if extraStr, ok := val.(string); ok && extraStr != "" {
						b.WriteByte('\n')
						b.WriteString(extraStr)
					}
				}
			}
			return b.String(), nil
		},
		"themeBodyOpen": func(_ string, eval func(string) (any, error)) (string, error) {
			skip := `<a class="skip-link screen-reader-text rg-skip-link" href="#wp--skip-link--target">Skip to content</a>`
			if eval != nil {
				if val, err := eval("$CMSAdminBarHTML"); err == nil && val != nil {
					if bar, ok := val.(template.HTML); ok && bar != "" {
						return skip + "\n" + string(bar), nil
					} else if barStr, ok := val.(string); ok && barStr != "" {
						return skip + "\n" + barStr, nil
					}
				}
			}
			tc.mu.RLock()
			adminProv := tc.adminProvider
			tc.mu.RUnlock()
			if adminProv != nil {
				if bar := adminProv.RenderAdminBarHTML(r); bar != "" {
					return skip + "\n" + bar, nil
				}
			}
			return skip, nil
		},
		"themeMenu": func(expr string, _ func(string) (any, error)) (string, error) {
			loc := parseFirstStringArg(expr)
			if loc == "" {
				loc = "primary"
			}
			tc.mu.RLock()
			adminProv := tc.adminProvider
			tc.mu.RUnlock()
			if adminProv != nil {
				if out := adminProv.RenderMenuHTML(r, loc); out != "" {
					return out, nil
				}
			}
			curAttr := ""
			if r != nil && r.URL != nil && r.URL.Path == "/" {
				curAttr = ` aria-current="page"`
			}
			return `<ul><li><a href="/"` + curAttr + `>Home</a></li></ul>`, nil
		},
		"themeWidgets": func(expr string, _ func(string) (any, error)) (string, error) {
			area := parseFirstStringArg(expr)
			if area == "" {
				area = "primary-sidebar"
			}
			tc.mu.RLock()
			adminProv := tc.adminProvider
			tc.mu.RUnlock()
			if adminProv != nil {
				return adminProv.RenderWidgetAreaHTML(r, area), nil
			}
			return "", nil
		},
	}
}

func unwrapViewsRootFS(fsys fs.FS) fs.FS {
	if fsys == nil {
		return nil
	}
	for _, candidate := range []string{"resources/views", "views"} {
		if info, err := fs.Stat(fsys, candidate); err == nil && info.IsDir() {
			if sub, sErr := fs.Sub(fsys, candidate); sErr == nil {
				return sub
			}
		}
	}
	return fsys
}

func annotateBladeThemeDirectivesWithSlug(src, slug string) string {
	if slug == "" || !strings.Contains(src, "@theme") {
		return src
	}
	for _, dir := range []string{"@themeHead", "@themeStyles", "@themeAttrs"} {
		idx := 0
		for {
			rel := strings.Index(src[idx:], dir)
			if rel < 0 {
				break
			}
			pos := idx + rel
			after := pos + len(dir)
			// Skip if part of a longer identifier (e.g. @themeStylesheet) or already parameterized with (...)
			if after < len(src) {
				next := src[after]
				if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || (next >= '0' && next <= '9') || next == '_' || next == '(' {
					idx = after
					continue
				}
			}
			inject := dir + "('" + slug + "')"
			src = src[:pos] + inject + src[after:]
			idx = pos + len(inject)
		}
	}
	// Ensure @stack('styles') is emitted right after @themeHead(...) if the layout doesn't already declare @stack('styles')
	if strings.Contains(src, "@themeHead(") && !strings.Contains(src, "@stack('styles')") && !strings.Contains(src, `@stack("styles")`) {
		target := "@themeHead('" + slug + "')"
		src = strings.Replace(src, target, target+"\n@stack('styles')", 1)
	}
	return src
}

func scanLayoutsThemesFS(vfs fs.FS, out map[string]DiscoveredTheme, cleanedApp fstest.MapFS) error {
	entries, err := fs.ReadDir(vfs, "layouts/themes")
	if err != nil {
		return nil // layouts/themes directory is optional
	}
	for _, d := range entries {
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if d.IsDir() {
			subFS, sErr := fs.Sub(vfs, "layouts/themes/"+name)
			if sErr != nil {
				continue
			}
			dt, ok, pErr := buildTier3ThemeFromFS(name, "layouts/themes/"+name, subFS, cleanedApp)
			if pErr != nil {
				return pErr
			}
			if ok {
				out[dt.ID] = dt
			}
			continue
		}
		if !strings.HasSuffix(strings.ToLower(name), ".blade.html") {
			continue
		}
		baseName := name[:len(name)-len(".blade.html")]
		rawBlade, rErr := fs.ReadFile(vfs, "layouts/themes/"+name)
		if rErr != nil {
			continue
		}
		dt, pErr := buildTier1Or2ThemeFromFS(vfs, baseName, string(rawBlade), cleanedApp)
		if pErr != nil {
			return pErr
		}
		out[dt.ID] = dt
	}
	return nil
}

func buildTier1Or2ThemeFromFS(vfs fs.FS, baseName, rawBlade string, cleanedApp fstest.MapFS) (DiscoveredTheme, error) {
	meta, extractedCSS, cleanedBlade := view.ExtractBladeThemeMetadataAndStyles(rawBlade)
	slug := view.ThemeNameSlug(baseName)
	if mID := view.ThemeNameSlug(meta["id"]); mID != "" {
		slug = mID
	} else if mSlug := view.ThemeNameSlug(meta["slug"]); mSlug != "" {
		slug = mSlug
	}
	title := view.ThemeHumanTitle(baseName)
	for _, k := range []string{"title", "name", "theme name"} {
		if strings.TrimSpace(meta[k]) != "" {
			title = strings.TrimSpace(meta[k])
			break
		}
	}
	parentSlug := ""
	for _, k := range []string{"parent", "template", "extends"} {
		if strings.TrimSpace(meta[k]) != "" {
			parentSlug = view.ThemeNameSlug(meta[k])
			break
		}
	}
	tone := "light"
	for _, k := range []string{"palette", "palette_tone", "palette-tone", "tone", "color_scheme", "color-scheme", "scheme"} {
		if v := strings.ToLower(strings.TrimSpace(meta[k])); v == "dark" || v == "light" {
			tone = v
			break
		}
	}

	cleanedBlade = annotateBladeThemeDirectivesWithSlug(cleanedBlade, slug)
	relAppPath := "layouts/themes/" + baseName + ".blade.html"
	if cleanedApp != nil {
		cleanedApp[relAppPath] = &fstest.MapFile{Data: []byte(cleanedBlade)}
	}

	tier := "single-file"
	manifest := defaultStandaloneThemePackage(title).Manifest
	manifest.RawGo.ID = slug
	manifest.RawGo.Title = title
	manifest.RawGo.Parent = parentSlug
	manifest.RawGo.PaletteTone = tone
	if desc := strings.TrimSpace(meta["description"]); desc != "" {
		manifest.RawGo.Description = desc
	}
	if ver := strings.TrimSpace(meta["version"]); ver != "" {
		manifest.RawGo.ThemeVersion = ver
	}
	if auth := strings.TrimSpace(meta["author"]); auth != "" {
		manifest.RawGo.Author = auth
	}
	for k, v := range meta {
		if strings.HasPrefix(k, "--raw-") {
			if strings.HasSuffix(k, "-dark") {
				manifest.RawGo.Tokens.Dark[strings.TrimSuffix(k, "-dark")] = v
			} else if strings.HasSuffix(k, "-light") {
				manifest.RawGo.Tokens.Light[strings.TrimSuffix(k, "-light")] = v
			} else {
				manifest.RawGo.Tokens.Shared[k] = v
			}
		}
	}

	// Tier 2 Optional Sidecars: <Name>.theme.json, <Name>.css, <Name>.customizer.css
	var sidecarThemeJSON []byte
	if rawJSON, err := fs.ReadFile(vfs, "layouts/themes/"+baseName+".theme.json"); err == nil {
		tier = "sidecar"
		sidecarThemeJSON = rawJSON
		var sideManifest css.ThemeManifest
		if err := json.Unmarshal(rawJSON, &sideManifest); err != nil {
			return DiscoveredTheme{}, fmt.Errorf("core: invalid %s.theme.json: %w", baseName, err)
		}
		if sideManifest.RawGo.ID == "" {
			sideManifest.RawGo.ID = slug
		} else {
			slug = view.ThemeNameSlug(sideManifest.RawGo.ID)
		}
		if sideManifest.RawGo.Title == "" {
			sideManifest.RawGo.Title = title
		} else {
			title = sideManifest.RawGo.Title
		}
		if sideManifest.RawGo.Parent != "" {
			parentSlug = view.ThemeNameSlug(sideManifest.RawGo.Parent)
		}
		if sideManifest.RawGo.PaletteTone != "" {
			tone = sideManifest.RawGo.PaletteTone
		}
		manifest = sideManifest
	}
	manifest.NormalizeAndSync()

	var cssParts []string
	if rawSideCSS, err := fs.ReadFile(vfs, "layouts/themes/"+baseName+".css"); err == nil {
		tier = "sidecar"
		cleanSide, sErr := css.SanitizeThemePackageCSS(string(rawSideCSS))
		if sErr != nil {
			return DiscoveredTheme{}, fmt.Errorf("core: invalid %s.css: %w", baseName, sErr)
		}
		if strings.TrimSpace(cleanSide) != "" {
			cssParts = append(cssParts, cleanSide)
		}
	}
	if strings.TrimSpace(extractedCSS) != "" {
		cleanExt, sErr := css.SanitizeThemePackageCSS(extractedCSS)
		if sErr != nil {
			return DiscoveredTheme{}, fmt.Errorf("core: invalid <style @themeStyle> in %s.blade.html: %w", baseName, sErr)
		}
		cssParts = append(cssParts, cleanExt)
	}
	var customizerCSS string
	if rawCustCSS, err := fs.ReadFile(vfs, "layouts/themes/"+baseName+".customizer.css"); err == nil {
		tier = "sidecar"
		cleanCust, sErr := css.SanitizeThemePackageCSS(string(rawCustCSS))
		if sErr != nil {
			return DiscoveredTheme{}, fmt.Errorf("core: invalid %s.customizer.css: %w", baseName, sErr)
		}
		customizerCSS = cleanCust
	}

	joinedCSS := strings.Join(cssParts, "\n")
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		manifestJSON = sidecarThemeJSON
	}

	themeMapFS := fstest.MapFS{
		"layout.blade.html": &fstest.MapFile{Data: []byte(cleanedBlade)},
		relAppPath:          &fstest.MapFile{Data: []byte(cleanedBlade)},
		"theme.json":        &fstest.MapFile{Data: manifestJSON},
	}
	if joinedCSS != "" {
		themeMapFS["style.css"] = &fstest.MapFile{Data: []byte(joinedCSS)}
	}

	pkg := &css.ThemePackage{
		Manifest: manifest,
		StyleCSS: joinedCSS,
		Templates: map[string]string{
			"layout.blade.html": cleanedBlade,
		},
	}
	return DiscoveredTheme{
		ID:                 slug,
		RawName:            baseName,
		Title:              title,
		Tier:               tier,
		LayoutView:         "layouts/themes/" + baseName,
		ParentID:           parentSlug,
		PaletteTone:        tone,
		CleanedLayoutBlade: cleanedBlade,
		ExtractedCSS:       extractedCSS,
		CustomizerCSS:      customizerCSS,
		Package:            pkg,
		ThemeFS:            themeMapFS,
	}, nil
}

func buildTier3ThemeFromFS(dirName, appPrefix string, subFS fs.FS, cleanedApp fstest.MapFS) (DiscoveredTheme, bool, error) {
	slug := view.ThemeNameSlug(dirName)
	title := view.ThemeHumanTitle(dirName)
	parentSlug := ""
	tone := "light"

	themeMapFS := make(fstest.MapFS)
	templates := make(map[string]string)
	parts := make(map[string]string)
	patterns := make(map[string]string)
	binAssets := make(map[string][]byte)
	var extractedCSSParts []string
	var styleCSS, customizerCSS, cleanedMainLayout, layoutView string
	var hasManifest bool
	var manifest css.ThemeManifest

	err := fs.WalkDir(subFS, ".", func(relPath string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if relPath == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("core: symlink %q disallowed in theme %q", relPath, dirName)
		}
		if d.IsDir() {
			if strings.HasPrefix(path.Base(relPath), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(path.Base(relPath), ".") || strings.HasSuffix(relPath, ".go") {
			return nil
		}
		raw, rErr := fs.ReadFile(subFS, relPath)
		if rErr != nil {
			return rErr
		}
		switch {
		case relPath == "theme.json":
			if err := json.Unmarshal(raw, &manifest); err != nil {
				return fmt.Errorf("core: invalid theme.json in %q: %w", dirName, err)
			}
			hasManifest = true
			if manifest.RawGo.ID != "" {
				slug = view.ThemeNameSlug(manifest.RawGo.ID)
			}
			if manifest.RawGo.Title != "" {
				title = manifest.RawGo.Title
			}
			if manifest.RawGo.Parent != "" {
				parentSlug = view.ThemeNameSlug(manifest.RawGo.Parent)
			}
			if manifest.RawGo.PaletteTone != "" {
				tone = manifest.RawGo.PaletteTone
			}
			themeMapFS["theme.json"] = &fstest.MapFile{Data: raw}
		case relPath == "style.css":
			styleCSS = string(raw)
		case relPath == "customizer.css":
			cleanC, cErr := css.SanitizeThemePackageCSS(string(raw))
			if cErr != nil {
				return cErr
			}
			customizerCSS = cleanC
		case strings.HasPrefix(relPath, "assets/"):
			if err := css.ValidateThemeAssetBytes(relPath, raw); err != nil {
				return err
			}
			subAsset := strings.TrimPrefix(relPath, "assets/")
			binAssets[subAsset] = append([]byte(nil), raw...)
			themeMapFS[relPath] = &fstest.MapFile{Data: append([]byte(nil), raw...)}
		case strings.HasSuffix(relPath, ".blade.html") || strings.HasSuffix(relPath, ".html"):
			meta, extCSS, cleaned := view.ExtractBladeThemeMetadataAndStyles(string(raw))
			if !hasManifest {
				if v := strings.TrimSpace(meta["title"]); v != "" {
					title = v
				}
				if v := strings.TrimSpace(meta["parent"]); v != "" {
					parentSlug = view.ThemeNameSlug(v)
				}
				if v := strings.ToLower(strings.TrimSpace(meta["palette"])); v == "dark" || v == "light" {
					tone = v
				}
			}
			if strings.TrimSpace(extCSS) != "" {
				extractedCSSParts = append(extractedCSSParts, extCSS)
			}
			cleaned = annotateBladeThemeDirectivesWithSlug(cleaned, slug)
			themeMapFS[relPath] = &fstest.MapFile{Data: []byte(cleaned)}
			if cleanedApp != nil && appPrefix != "" {
				cleanedApp[appPrefix+"/"+relPath] = &fstest.MapFile{Data: []byte(cleaned)}
			}
			switch {
			case relPath == "layout.blade.html" || relPath == "templates/layout.blade.html":
				cleanedMainLayout = cleaned
				if appPrefix != "" {
					layoutView = appPrefix + "/" + strings.TrimSuffix(relPath, ".blade.html")
				} else {
					layoutView = "layout"
				}
				templates["layout.blade.html"] = cleaned
			case relPath == "index.blade.html" && layoutView == "":
				cleanedMainLayout = cleaned
				if appPrefix != "" {
					layoutView = appPrefix + "/index"
				} else {
					layoutView = "index"
				}
				templates["index.blade.html"] = cleaned
			case strings.HasPrefix(relPath, "templates/"):
				templates[strings.TrimPrefix(relPath, "templates/")] = cleaned
			case strings.HasPrefix(relPath, "parts/"):
				parts[strings.TrimPrefix(relPath, "parts/")] = cleaned
			}
		case strings.HasPrefix(relPath, "patterns/") && strings.HasSuffix(relPath, ".json"):
			patterns[strings.TrimPrefix(relPath, "patterns/")] = string(raw)
			themeMapFS[relPath] = &fstest.MapFile{Data: append([]byte(nil), raw...)}
		}
		return nil
	})
	if err != nil {
		return DiscoveredTheme{}, false, err
	}
	if !hasManifest && layoutView == "" && len(templates) == 0 && len(parts) == 0 && styleCSS == "" {
		return DiscoveredTheme{}, false, nil
	}

	if !hasManifest {
		manifest = defaultStandaloneThemePackage(title).Manifest
		manifest.RawGo.ID = slug
		manifest.RawGo.Title = title
		manifest.RawGo.Parent = parentSlug
		manifest.RawGo.PaletteTone = tone
	} else {
		if manifest.RawGo.ID == "" {
			manifest.RawGo.ID = slug
		}
		if manifest.RawGo.Title == "" {
			manifest.RawGo.Title = title
		}
	}
	manifest.NormalizeAndSync()
	if _, hasJSON := themeMapFS["theme.json"]; !hasJSON {
		if rawM, mErr := json.MarshalIndent(manifest, "", "  "); mErr == nil {
			themeMapFS["theme.json"] = &fstest.MapFile{Data: rawM}
		}
	}

	var allCSS []string
	if strings.TrimSpace(styleCSS) != "" {
		sanitized, rwErr := css.SanitizeThemePackageCSS(styleCSS)
		if rwErr != nil {
			return DiscoveredTheme{}, false, rwErr
		}
		allCSS = append(allCSS, sanitized)
	}
	for _, ext := range extractedCSSParts {
		sanitized, rwErr := css.SanitizeThemePackageCSS(ext)
		if rwErr != nil {
			return DiscoveredTheme{}, false, rwErr
		}
		allCSS = append(allCSS, sanitized)
	}
	joinedCSS := strings.Join(allCSS, "\n")
	if joinedCSS != "" {
		themeMapFS["style.css"] = &fstest.MapFile{Data: []byte(joinedCSS)}
	}
	if cleanedMainLayout != "" {
		if _, hasRoot := themeMapFS["layout.blade.html"]; !hasRoot {
			themeMapFS["layout.blade.html"] = &fstest.MapFile{Data: []byte(cleanedMainLayout)}
		}
	}

	pkg := &css.ThemePackage{
		Manifest:  manifest,
		StyleCSS:  joinedCSS,
		Templates: templates,
		Parts:     parts,
		Patterns:  patterns,
		Assets:    binAssets,
	}
	return DiscoveredTheme{
		ID:                 slug,
		RawName:            dirName,
		Title:              title,
		Tier:               "package",
		LayoutView:         layoutView,
		ParentID:           parentSlug,
		PaletteTone:        tone,
		CleanedLayoutBlade: cleanedMainLayout,
		ExtractedCSS:       strings.Join(extractedCSSParts, "\n"),
		CustomizerCSS:      customizerCSS,
		Package:            pkg,
		ThemeFS:            themeMapFS,
	}, true, nil
}

func scanClassicThemesFS(tfs fs.FS, out map[string]DiscoveredTheme) error {
	entries, err := fs.ReadDir(tfs, ".")
	if err != nil {
		return nil
	}
	for _, d := range entries {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		sub, sErr := fs.Sub(tfs, d.Name())
		if sErr != nil {
			continue
		}
		dt, ok, pErr := buildTier3ThemeFromFS(d.Name(), "", sub, nil)
		if pErr != nil {
			return pErr
		}
		if ok {
			if _, exists := out[dt.ID]; !exists {
				out[dt.ID] = dt
			}
		}
	}
	return nil
}

func defaultStandaloneThemePackage(appName string) *css.ThemePackage {
	if strings.TrimSpace(appName) == "" {
		appName = "RawGo Default"
	}
	m := css.ThemeManifest{
		Schema:  "https://schemas.wp.org/trunk/theme.json",
		Version: 3,
		RawGo: css.ThemeRawGoMeta{
			Schema:       css.ThemeSchemaV1,
			ID:           "default",
			Title:        appName,
			ThemeVersion: "1.0.0",
			PaletteTone:  "light",
			Tokens: css.ThemeTokenSet{
				Shared: map[string]string{
					"--raw-font-sans":    `system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif`,
					"--raw-container-md": "720px",
					"--raw-container-xl": "1200px",
					"--raw-radius-md":    "0.5rem",
				},
				Light: map[string]string{
					"--raw-bg":               "#ffffff",
					"--raw-surface":          "#f8fafc",
					"--raw-text":             "#0f172a",
					"--raw-muted":            "#475569",
					"--raw-primary":          "#1d4ed8",
					"--raw-primary-hover":    "#1e40af",
					"--raw-primary-contrast": "#ffffff",
					"--raw-border":           "#cbd5e1",
				},
				Dark: map[string]string{
					"--raw-bg":               "#0b0f19",
					"--raw-surface":          "#111827",
					"--raw-text":             "#f8fafc",
					"--raw-muted":            "#cbd5e1",
					"--raw-primary":          "#60a5fa",
					"--raw-primary-hover":    "#93c5fd",
					"--raw-primary-contrast": "#090d16",
					"--raw-border":           "#475569",
				},
			},
		},
	}
	m.NormalizeAndSync()
	return &css.ThemePackage{Manifest: m}
}
