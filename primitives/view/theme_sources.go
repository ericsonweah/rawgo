package view

import (
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
)

// ViewSource defines an ordered template filesystem layer (such as an embed.FS,
// disk directory via os.DirFS, or in-memory theme FS) for child-theme, parent-theme,
// and application template resolution.
type ViewSource struct {
	// Name identifies this layer (e.g. "fse", "child", "parent", "theme", "app").
	// Templates can explicitly address a layer using "name::logical/view"
	// (for example, @extends('parent::layouts.app') inside a child theme layout).
	Name   string
	FS     fs.FS
	Subdir string
}

// RenderOptions supplies per-request layered ViewSources, dynamic theme aliases,
// CSP nonces, SDSPA layout identifiers, and context-bound template helpers without
// mutating Engine-wide state across concurrent multi-tenant or draft-preview requests.
type RenderOptions struct {
	Sources         []ViewSource
	DynamicThemes   map[string]string
	CSPNonce        string
	SPALayoutID     string
	ExtraFuncs      template.FuncMap
	ExtraDirectives map[string]CustomDirectiveFunc
}

type renderOptionsCtxKey struct{}

// RenderOptionsResolver computes per-request RenderOptions on demand when
// RenderOptionsFromContext is called (for example during Engine.Render), avoiding
// eager template FuncMap and theme snapshot allocations on non-HTML routes.
type RenderOptionsResolver interface {
	ResolveRenderOptions(ctx context.Context) (RenderOptions, bool)
}

type lazyRenderOptionsFunc struct {
	once sync.Once
	fn   func(context.Context) (RenderOptions, bool)
	opts RenderOptions
	ok   bool
}

func (l *lazyRenderOptionsFunc) ResolveRenderOptions(ctx context.Context) (RenderOptions, bool) {
	l.once.Do(func() {
		l.opts, l.ok = l.fn(ctx)
	})
	return l.opts, l.ok
}

// WithRenderOptions attaches per-request RenderOptions to ctx so existing calls to
// Engine.Render(w, r, status, pageName, data) automatically inherit tenant/draft
// ViewSources, @extends('layouts.theme') aliases, CSP nonces, and SDSPA layout IDs.
func WithRenderOptions(ctx context.Context, opts RenderOptions) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, renderOptionsCtxKey{}, opts)
}

// WithRenderOptionsResolver attaches a lazy RenderOptionsResolver to ctx.
// If an inner handler subsequently calls WithRenderOptions, the explicit RenderOptions
// cleanly overrides the outer resolver.
func WithRenderOptionsResolver(ctx context.Context, resolver RenderOptionsResolver) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if resolver == nil {
		return ctx
	}
	return context.WithValue(ctx, renderOptionsCtxKey{}, resolver)
}

// WithLazyRenderOptions attaches a memoized lazy RenderOptions callback to ctx.
// fn is invoked at most once and only when RenderOptionsFromContext is called.
func WithLazyRenderOptions(ctx context.Context, fn func(context.Context) (RenderOptions, bool)) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, renderOptionsCtxKey{}, &lazyRenderOptionsFunc{fn: fn})
}

// RenderOptionsFromContext retrieves per-request RenderOptions previously attached via
// WithRenderOptions, WithRenderOptionsResolver, or WithLazyRenderOptions.
func RenderOptionsFromContext(ctx context.Context) (RenderOptions, bool) {
	if ctx == nil {
		return RenderOptions{}, false
	}
	switch v := ctx.Value(renderOptionsCtxKey{}).(type) {
	case RenderOptions:
		return v, true
	case RenderOptionsResolver:
		return v.ResolveRenderOptions(ctx)
	default:
		return RenderOptions{}, false
	}
}

// PrepareViewSources validates and resolves Subdir slices for an ordered slice of ViewSource
// layers once (e.g. when constructing an immutable sync/atomic theme snapshot) so per-request
// rendering incurs zero fs.Sub overhead.
func PrepareViewSources(sources ...ViewSource) ([]ViewSource, error) {
	prepared := make([]ViewSource, 0, len(sources))
	for i, src := range sources {
		if src.FS == nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(src.Name))
		if name == "" {
			name = fmt.Sprintf("layer-%d", i)
		}
		if !isValidViewNamespaceIdent(name) {
			return nil, fmt.Errorf("view: invalid ViewSource name %q", src.Name)
		}
		targetFS := src.FS
		sub := strings.Trim(strings.TrimSpace(src.Subdir), "/")
		if sub != "" && sub != "." {
			if strings.Contains(sub, "..") || strings.ContainsRune(sub, '\\') {
				return nil, fmt.Errorf("view: invalid ViewSource subdir %q", src.Subdir)
			}
			subFS, err := fs.Sub(src.FS, sub)
			if err != nil {
				return nil, fmt.Errorf("view: ViewSource %q subdir %q: %w", name, sub, err)
			}
			targetFS = subFS
		}
		prepared = append(prepared, ViewSource{
			Name: name,
			FS:   targetFS,
		})
	}
	return prepared, nil
}

// ThemeNameSlug converts a PascalCase, camelCase, or kebab-case theme identifier
// (e.g. "MyFirstTheme" or "Editorial_Pro") into a canonical lowercase kebab-case slug ("my-first-theme").
func ThemeNameSlug(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, ext := range canonicalViewExtensions {
		if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			s = s[:len(s)-len(ext)]
			break
		}
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 4)
	lastHyphen := false
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && !lastHyphen {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('-')
				}
			}
			b.WriteRune(unicode.ToLower(r))
			lastHyphen = false
			continue
		}
		if unicode.IsLower(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastHyphen = false
			continue
		}
		if !lastHyphen && b.Len() > 0 {
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// ThemeHumanTitle derives a human-readable display title from a PascalCase or kebab-case theme name
// (e.g. "MyFirstTheme" -> "My First Theme", "sovereign-editorial" -> "Sovereign Editorial").
func ThemeHumanTitle(raw string) string {
	slug := ThemeNameSlug(raw)
	if slug == "" {
		return ""
	}
	parts := strings.Split(slug, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// ExtractBladeThemeMetadataAndStyles extracts optional {{-- @theme ... --}} docblock metadata
// and compile-time <style @themeStyle>...</style> blocks from a Blade layout file, returning the
// normalized metadata map, concatenated CSS, and the cleaned Blade source with @themeStyle blocks stripped
// so inline <style> tags are never emitted under strict style-src 'self' CSP.
func ExtractBladeThemeMetadataAndStyles(src string) (meta map[string]string, extractedCSS string, cleanedBlade string) {
	meta = make(map[string]string)
	trimmed := strings.TrimLeft(src, " \t\r\n")
	if strings.HasPrefix(trimmed, "{{--") {
		if endIdx := strings.Index(trimmed[4:], "--}}"); endIdx >= 0 {
			commentBody := trimmed[4 : 4+endIdx]
			lowerBody := strings.ToLower(commentBody)
			if strings.Contains(lowerBody, "@theme") || strings.Contains(lowerBody, "theme name:") {
				lines := strings.Split(commentBody, "\n")
				for _, rawLine := range lines {
					line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawLine), "*"))
					if line == "" || strings.EqualFold(line, "@theme") {
						continue
					}
					if strings.HasPrefix(strings.ToLower(line), "@theme ") {
						rest := strings.TrimSpace(line[len("@theme "):])
						if rest != "" && !strings.Contains(rest, ":") {
							meta["title"] = strings.Trim(rest, `"'`)
							continue
						}
						line = rest
					}
					line = strings.TrimPrefix(line, "@")
					colon := strings.IndexByte(line, ':')
					if colon <= 0 {
						continue
					}
					k := strings.ToLower(strings.TrimSpace(line[:colon]))
					v := strings.Trim(strings.TrimSpace(line[colon+1:]), `"'`)
					if v == "" {
						continue
					}
					switch k {
					case "id", "slug":
						meta["id"] = ThemeNameSlug(v)
					case "name", "title", "theme name":
						meta["title"] = v
					case "parent", "template", "extends":
						meta["parent"] = ThemeNameSlug(v)
					case "version":
						meta["version"] = v
					case "description":
						meta["description"] = v
					case "author":
						meta["author"] = v
					case "color_scheme", "color-scheme", "colorscheme", "scheme":
						meta["color_scheme"] = strings.ToLower(v)
					case "inherit_active_tokens", "inherit-active-tokens":
						meta["inherit_active_tokens"] = strings.ToLower(v)
					default:
						meta[k] = v
					}
				}
			}
		}
	}
	cleanedBlade, extractedCSS = stripAndCollectThemeStyleBlocks(src)
	return meta, extractedCSS, cleanedBlade
}

// StripThemeStyleBlocks strips compile-time <style @themeStyle>...</style> (or <style data-theme-style>)
// blocks from a Blade template when present, returning src unchanged on the fast path.
func StripThemeStyleBlocks(src string) string {
	if !strings.Contains(src, "@themeStyle") && !strings.Contains(src, "data-theme-style") {
		return src
	}
	cleaned, _ := stripAndCollectThemeStyleBlocks(src)
	return cleaned
}

func stripAndCollectThemeStyleBlocks(src string) (cleaned string, cssOut string) {
	if !strings.Contains(src, "@themeStyle") && !strings.Contains(src, "data-theme-style") {
		return src, ""
	}
	var htmlBuf strings.Builder
	var cssBuf strings.Builder
	htmlBuf.Grow(len(src))
	lower := strings.ToLower(src)
	pos := 0
	for pos < len(src) {
		relOpen := strings.Index(lower[pos:], "<style")
		if relOpen < 0 {
			htmlBuf.WriteString(src[pos:])
			break
		}
		openIdx := pos + relOpen
		afterStyle := openIdx + len("<style")
		if afterStyle < len(src) {
			ch := src[afterStyle]
			if ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' && ch != '>' {
				htmlBuf.WriteString(src[pos:afterStyle])
				pos = afterStyle
				continue
			}
		}
		gtRel := strings.IndexByte(src[afterStyle:], '>')
		if gtRel < 0 {
			htmlBuf.WriteString(src[pos:])
			break
		}
		gtIdx := afterStyle + gtRel
		openTagAttrs := src[afterStyle:gtIdx]
		lowerAttrs := strings.ToLower(openTagAttrs)
		isThemeStyle := strings.Contains(lowerAttrs, "@themestyle") || strings.Contains(lowerAttrs, "data-theme-style")
		if !isThemeStyle {
			htmlBuf.WriteString(src[pos : gtIdx+1])
			pos = gtIdx + 1
			continue
		}
		closeRel := strings.Index(lower[gtIdx+1:], "</style>")
		if closeRel < 0 {
			htmlBuf.WriteString(src[pos:])
			break
		}
		closeIdx := gtIdx + 1 + closeRel
		htmlBuf.WriteString(src[pos:openIdx])
		innerCSS := strings.TrimSpace(src[gtIdx+1 : closeIdx])
		if innerCSS != "" {
			if cssBuf.Len() > 0 {
				cssBuf.WriteByte('\n')
			}
			cssBuf.WriteString(innerCSS)
		}
		pos = closeIdx + len("</style>")
	}
	return htmlBuf.String(), cssBuf.String()
}

// AddFuncs registers or updates template helper functions on the Engine after construction.
// It is safe for concurrent use with rendering and allows MVC extensions/packs attached
// after view.NewEngine to expose theme, menu, widget, and asset helpers seamlessly.
func (e *Engine) AddFuncs(funcs template.FuncMap) {
	if e == nil || len(funcs) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.funcs == nil {
		e.funcs = make(template.FuncMap, len(funcs))
	}
	for k, v := range funcs {
		if k != "" && v != nil {
			e.funcs[k] = v
		}
	}
}

// SetViewSources configures the ordered list of fs.FS template layers (highest priority first,
// e.g. FSE Overrides -> Child Theme -> Parent Theme -> App Embedded Views). Passing no sources clears layered FS lookup.
func (e *Engine) SetViewSources(sources ...ViewSource) error {
	if e == nil {
		return nil
	}
	prepared, err := PrepareViewSources(sources...)
	if err != nil {
		return err
	}

	e.mu.Lock()
	e.viewSources = prepared
	clear(e.cachedLayeredViews)
	clear(e.cachedFileRevs)
	e.mu.Unlock()
	e.BumpReloadRevision()
	return nil
}

// ViewSources returns a shallow copy of the Engine's currently configured ViewSource layers.
func (e *Engine) ViewSources() []ViewSource {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]ViewSource, len(e.viewSources))
	copy(out, e.viewSources)
	return out
}

func resolveDynamicThemeAlias(rawName string, opts *RenderOptions) string {
	if opts == nil || len(opts.DynamicThemes) == 0 {
		return rawName
	}
	norm := NormalizeLogicalViewName(rawName)
	if mapped, ok := opts.DynamicThemes[norm]; ok && mapped != "" {
		return mapped
	}
	if mapped, ok := opts.DynamicThemes[strings.TrimSpace(rawName)]; ok && mapped != "" {
		return mapped
	}
	return rawName
}

func buildLayeredCandidatePrefixes(normTarget string) []string {
	compTrim := strings.TrimPrefix(strings.TrimPrefix(normTarget, "x-"), "components/")
	prefixes := make([]string, 0, 10)
	addPref := func(p string) {
		if p == "" {
			return
		}
		for _, ex := range prefixes {
			if ex == p {
				return
			}
		}
		prefixes = append(prefixes, p)
	}
	addPref(normTarget)
	// Progressive Theme Scaling: Tier 1 ("layouts/themes/MyFirstTheme.blade.html")
	// <-> Tier 3 directory ("layouts/themes/MyFirstTheme/layout.blade.html" or ".../index.blade.html")
	if strings.HasPrefix(normTarget, "layouts/themes/") {
		rest := strings.TrimPrefix(normTarget, "layouts/themes/")
		if rest != "" && !strings.Contains(rest, "/") {
			addPref("layouts/themes/" + rest + "/layout")
			addPref("layouts/themes/" + rest + "/index")
		}
	}
	if !strings.HasPrefix(normTarget, "templates/") {
		addPref("templates/" + normTarget)
	}
	if !strings.HasPrefix(normTarget, "parts/") {
		addPref("parts/" + normTarget)
	}
	if !strings.HasPrefix(normTarget, "partials/") {
		addPref("partials/" + normTarget)
	}
	if !strings.HasPrefix(normTarget, "layouts/") {
		addPref("layouts/" + normTarget)
		if strings.HasPrefix(normTarget, "themes/") {
			rest := strings.TrimPrefix(normTarget, "themes/")
			if rest != "" && !strings.Contains(rest, "/") {
				addPref("layouts/themes/" + rest + "/layout")
				addPref("layouts/themes/" + rest + "/index")
			}
		}
	}
	if !strings.HasPrefix(normTarget, "components/") {
		addPref("components/" + compTrim)
	}
	if normTarget == "layout" {
		addPref("index")
	}
	return prefixes
}

// resolveThemeSlugInFS resolves a case-insensitive or kebab-slug reference under "layouts/themes/<name>"
// (for example, @extends('layouts.themes.my-first-theme') matching "layouts/themes/MyFirstTheme.blade.html"
// or "layouts/themes/MyFirstTheme/layout.blade.html").
func resolveThemeSlugInFS(fsys fs.FS, normTarget string) (string, bool) {
	var themeRef string
	if strings.HasPrefix(normTarget, "layouts/themes/") {
		themeRef = strings.TrimPrefix(normTarget, "layouts/themes/")
	} else if strings.HasPrefix(normTarget, "themes/") {
		themeRef = strings.TrimPrefix(normTarget, "themes/")
	}
	if themeRef == "" || strings.Contains(themeRef, "/") {
		return "", false
	}
	wantSlug := ThemeNameSlug(themeRef)
	if wantSlug == "" {
		return "", false
	}
	entries, err := fs.ReadDir(fsys, "layouts/themes")
	if err != nil {
		return "", false
	}
	for _, d := range entries {
		entryName := d.Name()
		if strings.HasPrefix(entryName, ".") {
			continue
		}
		if d.IsDir() {
			if strings.EqualFold(entryName, themeRef) || ThemeNameSlug(entryName) == wantSlug {
				for _, leaf := range []string{"layout", "index"} {
					for _, ext := range canonicalViewExtensions {
						rel := "layouts/themes/" + entryName + "/" + leaf + ext
						if rawBytes, rErr := fs.ReadFile(fsys, rel); rErr == nil {
							return wrapMarkdownViewSource(rel, string(rawBytes)), true
						}
					}
				}
			}
			continue
		}
		if !hasSupportedViewExtension(entryName) {
			continue
		}
		if strings.EqualFold(NormalizeLogicalViewName(entryName), themeRef) || ThemeNameSlug(entryName) == wantSlug {
			rel := "layouts/themes/" + entryName
			if rawBytes, rErr := fs.ReadFile(fsys, rel); rErr == nil {
				return wrapMarkdownViewSource(rel, string(rawBytes)), true
			}
		}
	}
	return "", false
}

func resolveThemeSlugInDiskRoot(rootDir, realRoot, normTarget string) (string, string, []byte, bool) {
	var themeRef string
	if strings.HasPrefix(normTarget, "layouts/themes/") {
		themeRef = strings.TrimPrefix(normTarget, "layouts/themes/")
	} else if strings.HasPrefix(normTarget, "themes/") {
		themeRef = strings.TrimPrefix(normTarget, "themes/")
	}
	if themeRef == "" || strings.Contains(themeRef, "/") {
		return "", "", nil, false
	}
	wantSlug := ThemeNameSlug(themeRef)
	if wantSlug == "" {
		return "", "", nil, false
	}
	themesDir := filepath.Join(rootDir, "layouts", "themes")
	entries, err := os.ReadDir(themesDir)
	if err != nil {
		return "", "", nil, false
	}
	checkSafe := func(full string) bool {
		cleanFull := filepath.Clean(full)
		if !strings.HasPrefix(cleanFull, filepath.Clean(rootDir)+string(filepath.Separator)) {
			return false
		}
		if evalPath, symErr := filepath.EvalSymlinks(cleanFull); symErr == nil {
			if !strings.HasPrefix(filepath.Clean(evalPath), filepath.Clean(realRoot)+string(filepath.Separator)) {
				return false
			}
		}
		return true
	}
	for _, d := range entries {
		entryName := d.Name()
		if strings.HasPrefix(entryName, ".") {
			continue
		}
		if d.IsDir() {
			if strings.EqualFold(entryName, themeRef) || ThemeNameSlug(entryName) == wantSlug {
				for _, leaf := range []string{"layout", "index"} {
					for _, ext := range canonicalViewExtensions {
						cand := filepath.Join(themesDir, entryName, leaf+ext)
						if !checkSafe(cand) {
							continue
						}
						if rawBytes, rErr := os.ReadFile(cand); rErr == nil {
							pref := "layouts/themes/" + entryName + "/" + leaf
							return cand, pref, rawBytes, true
						}
					}
				}
			}
			continue
		}
		if !hasSupportedViewExtension(entryName) {
			continue
		}
		if strings.EqualFold(NormalizeLogicalViewName(entryName), themeRef) || ThemeNameSlug(entryName) == wantSlug {
			cand := filepath.Join(themesDir, entryName)
			if !checkSafe(cand) {
				continue
			}
			if rawBytes, rErr := os.ReadFile(cand); rErr == nil {
				pref := "layouts/themes/" + NormalizeLogicalViewName(entryName)
				return cand, pref, rawBytes, true
			}
		}
	}
	return "", "", nil, false
}

func (e *Engine) resolveFromViewSources(rawName string) (string, bool, error) {
	return e.resolveFromViewSourcesWithOpts(rawName, nil)
}

func (e *Engine) resolveFromViewSourcesWithOpts(rawName string, opts *RenderOptions) (string, bool, error) {
	if e == nil {
		return "", false, nil
	}
	rawName = resolveDynamicThemeAlias(rawName, opts)

	var (
		sources   []ViewSource
		devReload bool
		cacheable bool
	)
	normKey := NormalizeLogicalViewName(rawName)

	if opts != nil && len(opts.Sources) > 0 {
		sources = opts.Sources
		e.mu.RLock()
		devReload = e.devReload
		e.mu.RUnlock()
		cacheable = false
	} else {
		e.mu.RLock()
		numSources := len(e.viewSources)
		devReload = e.devReload
		if numSources == 0 {
			e.mu.RUnlock()
			return "", false, nil
		}
		if !devReload {
			if cached, ok := e.cachedLayeredViews[normKey]; ok {
				e.mu.RUnlock()
				if cached == "__MISS__" {
					return "", false, nil
				}
				return cached, true, nil
			}
		}
		sources = make([]ViewSource, numSources)
		copy(sources, e.viewSources)
		e.mu.RUnlock()
		cacheable = !devReload
	}

	ns, targetName, hasNS := splitViewNamespace(rawName)
	ns = strings.ToLower(strings.TrimSpace(ns))
	normTarget := NormalizeLogicalViewName(targetName)
	prefixes := buildLayeredCandidatePrefixes(normTarget)

	candidates := selectViewSourcesForNamespace(sources, ns, hasNS)
	for _, layer := range candidates {
		if layer.FS == nil {
			continue
		}
		for _, pref := range prefixes {
			for _, ext := range canonicalViewExtensions {
				rel := pref + ext
				if !fs.ValidPath(rel) {
					continue
				}
				rawBytes, err := fs.ReadFile(layer.FS, rel)
				if err != nil {
					continue
				}
				src := StripThemeStyleBlocks(wrapMarkdownViewSource(rel, string(rawBytes)))
				if cacheable {
					e.mu.Lock()
					e.cachedLayeredViews[normKey] = src
					e.mu.Unlock()
				}
				return src, true, nil
			}
		}
		if slugSrc, slugOK := resolveThemeSlugInFS(layer.FS, normTarget); slugOK {
			slugSrc = StripThemeStyleBlocks(slugSrc)
			if cacheable {
				e.mu.Lock()
				e.cachedLayeredViews[normKey] = slugSrc
				e.mu.Unlock()
			}
			return slugSrc, true, nil
		}
	}

	if cacheable {
		e.mu.Lock()
		if !e.devReload {
			e.cachedLayeredViews[normKey] = "__MISS__"
		}
		e.mu.Unlock()
	}
	return "", false, nil
}

func selectViewSourcesForNamespace(sources []ViewSource, ns string, hasNS bool) []ViewSource {
	if !hasNS || ns == "" || ns == "theme" {
		return sources
	}
	var exact []ViewSource
	for _, s := range sources {
		if strings.EqualFold(s.Name, ns) {
			exact = append(exact, s)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	// If "parent::" is requested and no layer is literally named "parent", skip any leading
	// "fse" / "child" layers so child-theme templates can safely @extends('parent::layouts.app').
	if ns == "parent" && len(sources) > 1 {
		start := 1
		for start < len(sources) && (strings.EqualFold(sources[start-1].Name, "fse") || strings.HasPrefix(strings.ToLower(sources[start-1].Name), "fse-")) {
			if start+1 < len(sources) {
				start++
			} else {
				break
			}
		}
		return sources[start:]
	}
	return nil
}

// RenderWithOptions executes the named page template with explicit per-request RenderOptions.
func (e *Engine) RenderWithOptions(w http.ResponseWriter, r *http.Request, status int, pageName string, data any, opts RenderOptions) error {
	if r != nil {
		r = r.WithContext(WithRenderOptions(r.Context(), opts))
		return e.Render(w, r, status, pageName, data)
	}
	return e.renderHTTPWithOpts(w, nil, status, pageName, data, &opts)
}

// RenderBladeWithOptions renders a logical Blade view name or inline template string using explicit per-request RenderOptions.
func (e *Engine) RenderBladeWithOptions(viewOrSource string, data any, opts RenderOptions) (string, error) {
	src := viewOrSource
	if registered, ok := e.lookupBladeViewWithOpts(strings.TrimSpace(viewOrSource), &opts); ok {
		src = registered
	}
	return e.renderBladeSourceWithOpts(src, "", data, &opts)
}

// TypedView binds a logical view identifier to a compile-time Go struct or props type T.
type TypedView[T any] struct {
	Name string
}

// Define declares a strongly-typed view descriptor for compile-time safe rendering.
func Define[T any](name string) TypedView[T] {
	return TypedView[T]{Name: strings.TrimSpace(name)}
}

// Render executes the typed view into w wrapped in PageData (preserving CSRF, Old, Errors, and Title).
func (tv TypedView[T]) Render(e *Engine, w http.ResponseWriter, r *http.Request, status int, title string, props T) error {
	return RenderTyped(e, w, r, status, tv.Name, title, props)
}

// RenderWithPageData executes the typed view using an explicit PageData envelope whose Data field is set to props.
func (tv TypedView[T]) RenderWithPageData(e *Engine, w http.ResponseWriter, r *http.Request, status int, pd PageData, props T) error {
	if e == nil {
		return fmt.Errorf("view: nil Engine for TypedView %q", tv.Name)
	}
	pd.Data = props
	return e.Render(w, r, status, tv.Name, pd)
}

// RenderString evaluates the typed view directly to an HTML string.
func (tv TypedView[T]) RenderString(e *Engine, props T) (string, error) {
	if e == nil {
		return "", fmt.Errorf("view: nil Engine for TypedView %q", tv.Name)
	}
	return e.RenderBlade(tv.Name, props)
}

// RenderTyped renders a named view using strongly-typed Go props T inside a standard PageData envelope.
func RenderTyped[T any](e *Engine, w http.ResponseWriter, r *http.Request, status int, name, title string, props T) error {
	if e == nil {
		return fmt.Errorf("view: nil Engine for view %q", name)
	}
	return e.Render(w, r, status, name, PageData{
		Title: title,
		Data:  props,
	})
}
