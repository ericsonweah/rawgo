// Package view provides a server-rendered html/template view engine, form/error
// binding helpers, content-hashed static asset serving, and a built-in vanilla
// CSS/JavaScript progressive enhancement runtime using only the Go standard library.
package view

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrTemplateNotFound indicates the requested page template has not been registered.
var ErrTemplateNotFound = errors.New("view: template not found")

// PageData is a structured view-model carrier for server-rendered pages and forms.
type PageData struct {
	Title       string
	CSRFToken   string
	CurrentPath string
	User        any
	Flashes     any
	Errors      map[string][]string
	Old         map[string]string
	Data        any
}

// AssetEntry holds the bytes, content type, ETag, and fingerprinted path of a static asset.
type AssetEntry struct {
	LogicalName       string
	FingerprintedName string
	ContentType       string
	ETag              string
	Content           []byte
}

// AssetManager serves content-hashed static assets with ETag/Cache-Control and includes
// the built-in RawGo progressive enhancement stylesheet (rawgo.css) and script (rawgo.js).
type AssetManager struct {
	mu           sync.RWMutex
	prefix       string
	byLogical    map[string]*AssetEntry
	byHashedName map[string]*AssetEntry
}

// NewAssetManager creates an AssetManager mounted at urlPrefix (defaults to "/assets")
// and pre-registers the built-in rawgo.css and rawgo.js assets.
func NewAssetManager(urlPrefix string) *AssetManager {
	if urlPrefix == "" {
		urlPrefix = "/assets"
	}
	urlPrefix = "/" + strings.Trim(urlPrefix, "/")
	am := &AssetManager{
		prefix:       urlPrefix,
		byLogical:    make(map[string]*AssetEntry),
		byHashedName: make(map[string]*AssetEntry),
	}
	_ = am.Register("rawgo.css", "text/css; charset=utf-8", []byte(BuiltinCSS))
	_ = am.Register("rawgo.js", "application/javascript; charset=utf-8", []byte(BuiltinJS))
	_ = am.Register("rawgo-reactive.js", "text/javascript; charset=utf-8", []byte(BuiltinReactiveBootJS))
	return am
}

// Register adds or replaces a named asset and computes its SHA-256 fingerprint.
func (am *AssetManager) Register(logicalName, contentType string, content []byte) error {
	clean := strings.TrimPrefix(path.Clean("/"+logicalName), "/")
	if clean == "" || strings.Contains(clean, "..") {
		return errors.New("view: invalid asset name")
	}
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(clean))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
	}
	sum := sha256.Sum256(content)
	shortHash := hex.EncodeToString(sum[:6])
	ext := path.Ext(clean)
	base := strings.TrimSuffix(clean, ext)
	fingerprinted := fmt.Sprintf("%s.%s%s", base, shortHash, ext)
	etag := fmt.Sprintf(`"%s"`, shortHash)

	cp := make([]byte, len(content))
	copy(cp, content)
	entry := &AssetEntry{
		LogicalName:       clean,
		FingerprintedName: fingerprinted,
		ContentType:       contentType,
		ETag:              etag,
		Content:           cp,
	}

	am.mu.Lock()
	defer am.mu.Unlock()
	am.byLogical[clean] = entry
	am.byHashedName[fingerprinted] = entry
	am.byHashedName[clean] = entry
	return nil
}

// RegisterFS loads all files from fsys into the AssetManager.
func (am *AssetManager) RegisterFS(fsys fs.FS) error {
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		return am.Register(p, "", data)
	})
}

// Path resolves a logical asset name (e.g. "rawgo.css") to its fingerprinted URL path
// (e.g. "/assets/rawgo.a1b2c3d4e5f6.css").
func (am *AssetManager) Path(logicalName string) string {
	clean := strings.TrimPrefix(path.Clean("/"+logicalName), "/")
	am.mu.RLock()
	entry, ok := am.byLogical[clean]
	am.mu.RUnlock()
	if !ok {
		return am.prefix + "/" + clean
	}
	return am.prefix + "/" + entry.FingerprintedName
}

// ServeHTTP serves registered static assets with ETag, 304 Not Modified, and nosniff headers.
func (am *AssetManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	rawPath := r.URL.Path
	if strings.Contains(rawPath, "..") || strings.ContainsRune(rawPath, '\\') {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	rel := strings.TrimPrefix(rawPath, am.prefix)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}

	am.mu.RLock()
	entry, ok := am.byHashedName[rel]
	am.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", entry.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", entry.ETag)
	if entry.FingerprintedName == rel {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}

	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == entry.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(entry.Content)
	}
}

// LiveMountFunc mounts a named rawgo-live component with initial props and returns its outer HTML.
type LiveMountFunc func(ctx context.Context, name string, props map[string]any) (string, error)

// Engine compiles and renders server-side Blade and html/template layouts, pages,
// components, partials, and progressive enhancement fragments with strict context-aware HTML escaping.
type Engine struct {
	mu          sync.RWMutex
	layout      string
	layouts     map[string]string
	partials    map[string]string
	components  map[string]string
	directives  map[string]CustomDirectiveFunc
	pages       map[string]*template.Template
	bladePages  map[string]string
	isBladePage map[string]bool
	assets      *AssetManager
	funcs       template.FuncMap
	liveMounter LiveMountFunc
}

// NewEngine creates a View Engine linked with assets (or a default AssetManager if nil).
func NewEngine(assets *AssetManager, extraFuncs template.FuncMap) *Engine {
	if assets == nil {
		assets = NewAssetManager("/assets")
	}
	e := &Engine{
		layouts:     make(map[string]string),
		partials:    make(map[string]string),
		components:  make(map[string]string),
		directives:  make(map[string]CustomDirectiveFunc),
		pages:       make(map[string]*template.Template),
		bladePages:  make(map[string]string),
		isBladePage: make(map[string]bool),
		assets:      assets,
		funcs:       make(template.FuncMap),
	}
	for k, v := range e.defaultFuncs() {
		e.funcs[k] = v
	}
	for k, v := range extraFuncs {
		e.funcs[k] = v
	}
	return e
}

// Assets returns the Engine's AssetManager.
func (e *Engine) Assets() *AssetManager {
	return e.assets
}

// SetLiveMounter configures the callback used by @live('name', $props) and <x-live> to mount
// server-side rawgo-live components during view rendering.
func (e *Engine) SetLiveMounter(fn LiveMountFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.liveMounter = fn
}

func (e *Engine) defaultFuncs() template.FuncMap {
	return template.FuncMap{
		"asset": func(logical string) string {
			return e.assets.Path(logical)
		},
		"csrfField": func(token string) template.HTML {
			escaped := template.HTMLEscapeString(token)
			return template.HTML(`<input type="hidden" name="_csrf" value="` + escaped + `">`)
		},
		"methodField": func(method string) template.HTML {
			escaped := template.HTMLEscapeString(strings.ToUpper(strings.TrimSpace(method)))
			return template.HTML(`<input type="hidden" name="_method" value="` + escaped + `">`)
		},
		"hasError": func(errs map[string][]string, field string) bool {
			return len(errs[field]) > 0
		},
		"fieldError": func(errs map[string][]string, field string) string {
			if msgs := errs[field]; len(msgs) > 0 {
				return msgs[0]
			}
			return ""
		},
		"oldValue": func(old map[string]string, field, fallback string) string {
			if old != nil {
				if v, ok := old[field]; ok {
					return v
				}
			}
			return fallback
		},
		"ariaInvalid": func(errs map[string][]string, field string) template.HTMLAttr {
			if len(errs[field]) > 0 {
				return template.HTMLAttr(`aria-invalid="true"`)
			}
			return ""
		},
		"reactiveImportMap": func() template.HTML {
			return ReactiveImportMap("/reactive")
		},
		"reactiveState": func(state map[string]any, signals map[string]any) template.HTML {
			script, err := ReactiveStateScript(state, signals, nil, "rawgo-v1")
			if err != nil {
				return ""
			}
			return script
		},
		"live": func(name string, props ...map[string]any) (template.HTML, error) {
			e.mu.RLock()
			mounter := e.liveMounter
			e.mu.RUnlock()
			if mounter == nil {
				return "", errors.New("view: liveMounter is not configured on Engine")
			}
			var p map[string]any
			if len(props) > 0 {
				p = props[0]
			}
			out, err := mounter(context.Background(), name, p)
			return template.HTML(out), err
		},
	}
}

// SetLayout sets the base layout template source (supports both Blade @yield('content')
// and Go html/template {{template "content" .}}).
func (e *Engine) SetLayout(layoutSource string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.layout = layoutSource
	e.layouts["layout"] = layoutSource
	e.layouts["layouts.app"] = layoutSource
	e.layouts["layouts/app"] = layoutSource
}

// RegisterLayout registers a named Blade layout (e.g. "layouts.app" for @extends('layouts.app')).
func (e *Engine) RegisterLayout(name, layoutSource string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.layouts[name] = layoutSource
	slash := strings.ReplaceAll(name, ".", "/")
	e.layouts[slash] = layoutSource
	if e.layout == "" {
		e.layout = layoutSource
	}
}

// RegisterPartial registers a reusable partial template snippet by name.
func (e *Engine) RegisterPartial(name, source string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.partials[name] = source
	slash := strings.ReplaceAll(name, ".", "/")
	e.partials[slash] = source
}

// RegisterComponent registers a Blade component template (for <x-name> or @component('name')).
func (e *Engine) RegisterComponent(name, source string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	clean := strings.TrimPrefix(strings.TrimSpace(name), "x-")
	clean = strings.TrimPrefix(clean, "components.")
	clean = strings.TrimPrefix(clean, "components/")
	slash := strings.ReplaceAll(clean, ".", "/")
	e.components[clean] = source
	e.components[slash] = source
	e.components["components/"+slash] = source
	e.components["components."+strings.ReplaceAll(slash, "/", ".")] = source
}

// Directive registers a custom Blade directive (@name(...)) on the Engine
// (isomorphic with VanillaBlade.directive(name, fn) in @rawgo/reactive).
func (e *Engine) Directive(name string, fn CustomDirectiveFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.directives[strings.TrimPrefix(strings.TrimSpace(name), "@")] = fn
}

func (e *Engine) lookupDirective(name string) (CustomDirectiveFunc, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	fn, ok := e.directives[name]
	return fn, ok
}

func (e *Engine) lookupBladeView(name string) (string, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	clean := strings.TrimSpace(name)
	slash := strings.ReplaceAll(clean, ".", "/")
	for _, cand := range []string{clean, slash} {
		if src, ok := e.components[cand]; ok {
			return src, true
		}
		if src, ok := e.partials[cand]; ok {
			return src, true
		}
		if src, ok := e.layouts[cand]; ok {
			return src, true
		}
		if src, ok := e.bladePages[cand]; ok {
			return src, true
		}
	}
	return "", false
}

// RegisterPage compiles a named page template combined with the current layout and partials.
// Pages using Blade syntax (@directives, <x-...> components, {!! ... !!}, etc.) are compiled
// with the isomorphic Blade engine; legacy Go html/template pages remain supported as well.
func (e *Engine) RegisterPage(name, pageSource string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.bladePages[name] = pageSource
	if isBladeTemplate(pageSource) || isBladeTemplate(e.layout) {
		e.isBladePage[name] = true
		return nil
	}

	root := template.New("layout").Funcs(e.funcs)
	if e.layout != "" {
		if _, err := root.Parse(e.layout); err != nil {
			return fmt.Errorf("view: parse layout for %q: %w", name, err)
		}
	}
	for pName, pSrc := range e.partials {
		if isBladeTemplate(pSrc) {
			continue
		}
		if _, err := root.New(pName).Parse(pSrc); err != nil {
			return fmt.Errorf("view: parse partial %q: %w", pName, err)
		}
	}
	if e.layout == "" {
		if _, err := root.Parse(pageSource); err != nil {
			return fmt.Errorf("view: parse standalone page %q: %w", name, err)
		}
	} else {
		if _, err := root.New("content").Parse(pageSource); err != nil {
			return fmt.Errorf("view: parse page %q: %w", name, err)
		}
	}
	e.pages[name] = root
	return nil
}

// Render executes the named page template into a buffer first (so template errors
// never write partial HTML with a 200 status) and writes the result to w.
// If r carries the "X-RawGo-Fragment" header matching a defined @fragment, @section, or block,
// only that fragment block is rendered for progressive enhancement swaps.
func (e *Engine) Render(w http.ResponseWriter, r *http.Request, status int, pageName string, data any) error {
	e.mu.RLock()
	useBlade := e.isBladePage[pageName]
	bladeSrc, hasBlade := e.bladePages[pageName]
	tmpl, hasGoTmpl := e.pages[pageName]
	e.mu.RUnlock()

	frag := ""
	if r != nil {
		frag = strings.TrimSpace(r.Header.Get("X-RawGo-Fragment"))
	}

	if useBlade && hasBlade {
		out, err := e.renderBladeSource(bladeSrc, frag, data)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, err = w.Write([]byte(out))
		return err
	}

	if !hasGoTmpl {
		if hasBlade {
			out, err := e.renderBladeSource(bladeSrc, frag, data)
			if err != nil {
				return err
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, err = w.Write([]byte(out))
			return err
		}
		return fmt.Errorf("%w: %s", ErrTemplateNotFound, pageName)
	}

	targetBlock := "layout"
	if frag != "" && tmpl.Lookup(frag) != nil {
		targetBlock = frag
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, targetBlock, data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := buf.WriteTo(w)
	return err
}

// BuiltinCSS provides RawGo's responsive, accessible design system and progressive
// enhancement styles (:user-invalid, @container responsive tables, dialog::backdrop).
const BuiltinCSS = `
:root {
  --raw-bg: #f8fafc;
  --raw-surface: #ffffff;
  --raw-text: #0f172a;
  --raw-muted: #475569;
  --raw-border: #cbd5e1;
  --raw-primary: #0b57d0;
  --raw-primary-hover: #0842a0;
  --raw-danger: #d93025;
  --raw-danger-bg: #fce8e6;
  --raw-success: #188038;
  --raw-success-bg: #e6f4ea;
  --raw-warning: #b06000;
  --raw-warning-bg: #fef7e0;
  color-scheme: light;
}

*, *::before, *::after {
  box-sizing: border-box;
}

body {
  margin: 0;
  font-family: system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  font-size: 1rem;
  line-height: 1.5;
  color: var(--raw-text);
  background-color: var(--raw-bg);
}

.raw-container {
  max-inline-size: 1120px;
  margin-inline: auto;
  padding-inline: 1.25rem;
  padding-block: 1.5rem;
}

.raw-nav {
  background: var(--raw-surface);
  border-block-end: 1px solid var(--raw-border);
  padding-block: 0.75rem;
  padding-inline: 1.25rem;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
}

.raw-card {
  background: var(--raw-surface);
  border: 1px solid var(--raw-border);
  border-radius: 0.5rem;
  padding: 1.25rem;
  margin-block-end: 1.25rem;
}

/* Form layout & Gestalt Proximity */
.field, .form-group {
  margin-block-end: 1.5rem;
}

label {
  display: inline-block;
  font-weight: 600;
  padding: 10px 0;
  margin: -10px 0 0.25rem 0;
}

.hint, .rules-list {
  display: block;
  color: var(--raw-muted);
  font-size: 0.875rem;
  margin-block-end: 0.35rem;
}

input:not([type="checkbox"]):not([type="radio"]),
select,
textarea {
  display: block;
  inline-size: 100%;
  font-size: 1rem;
  padding: 0.75rem;
  min-height: 48px;
  border: 1px solid var(--raw-border);
  border-radius: 0.375rem;
  background-color: var(--raw-surface);
  color: var(--raw-text);
}

@media (pointer: coarse) {
  input:not([type="checkbox"]):not([type="radio"]),
  select,
  button,
  .raw-btn {
    min-height: 52px;
  }
}

input:focus-visible,
select:focus-visible,
textarea:focus-visible,
button:focus-visible,
a:focus-visible,
.table-wrapper:focus-visible {
  outline: 3px solid var(--raw-primary);
  outline-offset: 2px;
}

/* Validation after interaction (:user-invalid & fallback) */
.error-msg {
  display: none;
  color: var(--raw-danger);
  font-size: 0.875rem;
  font-weight: 500;
  margin-block-start: 0.25rem;
}

.error-msg.server-error {
  display: block;
}

input:user-invalid,
textarea:user-invalid,
select:user-invalid,
input.user-invalid-fallback,
textarea.user-invalid-fallback,
select.user-invalid-fallback,
input[aria-invalid="true"],
textarea[aria-invalid="true"] {
  border-color: var(--raw-danger);
  background-color: var(--raw-danger-bg);
}

input:user-invalid + .error-msg,
textarea:user-invalid + .error-msg,
input.user-invalid-fallback + .error-msg,
textarea.user-invalid-fallback + .error-msg {
  display: block;
}

input:user-valid,
textarea:user-valid {
  border-color: var(--raw-success);
}

.field:has(input:user-invalid) .rules-list {
  color: var(--raw-danger);
  font-weight: 600;
}

.field:has(input:user-valid) .rules-list {
  display: none;
}

button, .raw-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 0.4rem;
  font-size: 1rem;
  font-weight: 600;
  min-height: 48px;
  padding-inline: 1.1rem;
  padding-block: 0.5rem;
  border-radius: 0.375rem;
  border: 1px solid transparent;
  background-color: var(--raw-primary);
  color: #ffffff;
  cursor: pointer;
  text-decoration: none;
}

button:hover, .raw-btn:hover {
  background-color: var(--raw-primary-hover);
}

button.secondary, .raw-btn.secondary {
  background-color: var(--raw-surface);
  color: var(--raw-text);
  border-color: var(--raw-border);
}

button.danger, .raw-btn.danger {
  background-color: var(--raw-danger);
  color: #ffffff;
}

/* Native Dialog & Light Dismiss */
dialog {
  border: 1px solid var(--raw-border);
  border-radius: 0.5rem;
  padding: 1.5rem;
  max-inline-size: min(540px, 92vw);
  inline-size: 100%;
}

dialog::backdrop {
  background-color: rgba(0, 0, 0, 0.5);
  backdrop-filter: blur(2px);
}

/* Responsive Data Table with Sticky Headers and Container Queries */
.table-wrapper {
  overflow: auto;
  max-inline-size: 100%;
  max-block-size: min(500px, 80vh);
  container-type: inline-size;
  border: 1px solid var(--raw-border);
  border-radius: 0.375rem;
}

table {
  inline-size: 100%;
  border-collapse: separate;
  border-spacing: 0;
}

th, td {
  text-align: start;
  padding: 0.75rem 1rem;
  border-block-end: 1px solid var(--raw-border);
}

thead {
  position: sticky;
  inset-block-start: 0;
  z-index: 1;
  background: #f1f5f9;
}

tbody th {
  position: sticky;
  inset-inline-start: 0;
  background: var(--raw-surface);
}

@container (width < 600px) {
  table, thead, tbody, tr, th, td {
    display: block;
  }
  thead {
    display: none;
  }
  tr {
    margin-block-end: 1.5rem;
    border: 1px solid var(--raw-border);
  }
  tbody th {
    position: sticky;
    inset-block-start: 0;
    z-index: 2;
    background: #f1f5f9;
  }
  td:nth-child(2)::before {
    content: var(--label-2, "") ": ";
    font-weight: 600;
  }
  td:nth-child(3)::before {
    content: var(--label-3, "") ": ";
    font-weight: 600;
  }
  td:nth-child(4)::before {
    content: var(--label-4, "") ": ";
    font-weight: 600;
  }
}

.flash-banner {
  padding: 0.85rem 1rem;
  border-radius: 0.375rem;
  margin-block-end: 1rem;
  font-weight: 500;
}
.flash-banner.success {
  background: var(--raw-success-bg);
  color: var(--raw-success);
  border: 1px solid var(--raw-success);
}
.flash-banner.error {
  background: var(--raw-danger-bg);
  color: var(--raw-danger);
  border: 1px solid var(--raw-danger);
}
`

// BuiltinJS provides RawGo's zero-dependency vanilla JavaScript progressive
// enhancement runtime.
const BuiltinJS = `
(() => {
  'use strict';

  // 1. Fallback for :user-invalid in older browsers + ARIA sync for :user-invalid
  const UserInvalidFallback = (() => {
    const dirtyState = new WeakMap();
    const updateState = (input) => {
      if (typeof input.checkValidity !== 'function') return;
      const isValid = input.checkValidity();
      input.classList.toggle('user-invalid-fallback', !isValid);
      input.classList.toggle('user-valid-fallback', isValid);
      if (!isValid) {
        input.setAttribute('aria-invalid', 'true');
      } else {
        input.removeAttribute('aria-invalid');
      }
    };
    const handleEvent = (event) => {
      const input = event.target;
      if (event.type === 'reset') {
        const controls = input.elements || [];
        for (const control of controls) {
          dirtyState.delete(control);
          control.classList.remove('user-invalid-fallback', 'user-valid-fallback');
          control.removeAttribute('aria-invalid');
        }
        return;
      }
      if (!input || typeof input.checkValidity !== 'function') return;
      if (event.type === 'input' || event.type === 'change') {
        const state = dirtyState.get(input) || { hasInteracted: false, hasBlurred: false };
        state.hasInteracted = true;
        dirtyState.set(input, state);
        if (state.hasBlurred) updateState(input);
      } else if (event.type === 'blur') {
        const state = dirtyState.get(input) || { hasInteracted: false, hasBlurred: false };
        state.hasBlurred = true;
        dirtyState.set(input, state);
        if (state.hasInteracted) updateState(input);
      }
    };
    const init = (root = document) => {
      if (typeof CSS !== 'undefined' && CSS.supports && CSS.supports('selector(:user-invalid)')) return;
      root.addEventListener('blur', handleEvent, true);
      root.addEventListener('input', handleEvent);
      root.addEventListener('change', handleEvent);
      root.addEventListener('reset', handleEvent, true);
    };
    return { init };
  })();

  UserInvalidFallback.init(document);

  // Sync aria-invalid with native CSS :user-invalid state
  const syncAria = (el) => {
    if (!el || typeof el.matches !== 'function') return;
    try {
      if (el.matches(':user-invalid')) {
        el.setAttribute('aria-invalid', 'true');
      } else if (el.matches(':user-valid')) {
        el.setAttribute('aria-invalid', 'false');
      }
    } catch (_) {}
  };
  document.addEventListener('blur', (e) => syncAria(e.target), true);
  document.addEventListener('input', (e) => {
    if (e.target && e.target.hasAttribute && e.target.hasAttribute('aria-invalid')) {
      syncAria(e.target);
    }
  });

  // 2. Prevent double-post by disabling submit button after a valid form submission
  document.addEventListener('submit', (e) => {
    const form = e.target;
    if (!form || form.method === 'dialog') return;
    if (typeof form.checkValidity === 'function' && !form.checkValidity()) return;
    const btn = form.querySelector('button[type="submit"], input[type="submit"]');
    if (btn && !btn.dataset.rawSubmitting) {
      btn.dataset.rawSubmitting = 'true';
    }
  });

  // 3. Password visibility toggle ([data-raw-toggle-password="#inputId"])
  document.addEventListener('click', (e) => {
    const toggleBtn = e.target.closest('[data-raw-toggle-password]');
    if (toggleBtn) {
      const targetSel = toggleBtn.getAttribute('data-raw-toggle-password');
      const pwdInput = document.querySelector(targetSel);
      if (pwdInput) {
        const isPwd = pwdInput.type === 'password';
        pwdInput.type = isPwd ? 'text' : 'password';
        toggleBtn.setAttribute('aria-pressed', isPwd ? 'true' : 'false');
        toggleBtn.textContent = isPwd ? 'Hide password' : 'Show password';
      }
    }

    // 4. Declarative modal dialog opener ([data-raw-dialog-open="#dialogId"])
    const openBtn = e.target.closest('[data-raw-dialog-open]');
    if (openBtn) {
      const dlg = document.querySelector(openBtn.getAttribute('data-raw-dialog-open'));
      if (dlg && typeof dlg.showModal === 'function') {
        dlg.showModal();
      }
    }
  });

  // 5. Fallback for <dialog closedby="any"> in browsers without native closedBy support
  if (typeof HTMLDialogElement !== 'undefined' && !('closedBy' in HTMLDialogElement.prototype)) {
    document.querySelectorAll('dialog[closedby="any"]').forEach((dialog) => {
      dialog.addEventListener('click', (event) => {
        if (event.target !== dialog) return;
        const rect = dialog.getBoundingClientRect();
        const isDialogContent = (
          rect.top <= event.clientY &&
          event.clientY <= rect.top + rect.height &&
          rect.left <= event.clientX &&
          event.clientX <= rect.left + rect.width
        );
        if (isDialogContent) return;
        dialog.close();
      });
    });
  }

  // 6. Declarative Server-Sent Events live stream enhancement ([data-raw-sse="/events/stream"])
  document.querySelectorAll('[data-raw-sse]').forEach((el) => {
    const url = el.getAttribute('data-raw-sse');
    if (!url || typeof EventSource === 'undefined') return;
    const es = new EventSource(url);
    const listTarget = el.querySelector('[data-raw-sse-list]') || el;
    const statusBadge = document.querySelector('[data-raw-sse-status]');
    es.onopen = () => {
      if (statusBadge) statusBadge.textContent = 'Live Connected';
    };
    es.onerror = () => {
      if (statusBadge) statusBadge.textContent = 'Reconnecting...';
    };
    const handleEvent = (ev) => {
      try {
        const payload = JSON.parse(ev.data);
        const item = document.createElement('li');
        item.className = 'raw-sse-event';
        item.textContent = (payload.title || payload.message || ev.data) + (payload.severity ? ' [' + payload.severity + ']' : '');
        listTarget.prepend(item);
      } catch (_) {
        const item = document.createElement('li');
        item.className = 'raw-sse-event';
        item.textContent = ev.data;
        listTarget.prepend(item);
      }
    };
    es.addEventListener('message', handleEvent);
    es.addEventListener('incident.created', handleEvent);
    es.addEventListener('incident.escalated', handleEvent);
    es.addEventListener('notification', handleEvent);
  });

  // 7. Declarative AJAX fragment swap with View Transitions ([data-raw-form="fragmentName"][data-raw-target="#selector"])
  document.addEventListener('submit', async (e) => {
    const form = e.target;
    if (!form || !form.hasAttribute || !form.hasAttribute('data-raw-form')) return;
    const fragName = form.getAttribute('data-raw-form');
    const targetSel = form.getAttribute('data-raw-target');
    const targetEl = targetSel ? document.querySelector(targetSel) : null;
    if (!fragName || !targetEl || typeof window.fetch !== 'function') return;

    e.preventDefault();
    try {
      const resp = await fetch(form.action || window.location.href, {
        method: (form.method || 'POST').toUpperCase(),
        headers: { 'X-RawGo-Fragment': fragName },
        body: new FormData(form),
        credentials: 'same-origin'
      });
      if (resp.redirected) {
        window.location.href = resp.url;
        return;
      }
      const html = await resp.text();
      const applySwap = () => {
        targetEl.innerHTML = html;
      };
      if (typeof document.startViewTransition === 'function') {
        document.startViewTransition(applySwap);
      } else {
        applySwap();
      }
    } catch (_) {
      form.submit();
    }
  });
})();
`

// BuiltinReactiveBootJS boots @rawgo/reactive and rawgo-live in the browser from the
// server-serialized #__RAWNODE_STATE__ JSON envelope and [raw-live] component roots,
// initializes scoped signals, HydrationRuntime boundaries, and the multiplexed WebSocket
// LiveRuntime, binds declarative reactive/live directives, and cleans up on pagehide.
const BuiltinReactiveBootJS = `
import { createReactiveRuntime } from '@rawgo/reactive/runtime';
import { createLiveRuntime } from '@rawgo/reactive/live';

(async () => {
  'use strict';
  if (typeof window === 'undefined' || typeof document === 'undefined') return;

  const stateEl = document.getElementById('__RAWNODE_STATE__');
  const hasLiveRoots = !!document.querySelector('[raw-live]');
  if (!stateEl && !hasLiveRoots) return;

  let envelope = {};
  if (stateEl) {
    try {
      envelope = JSON.parse(stateEl.textContent || '{}');
    } catch (err) {
      console.warn('[RawGo Reactive] Failed to parse #__RAWNODE_STATE__:', err);
    }
  }

  const pageState = (envelope && envelope.state) ? envelope.state : {};
  globalThis.__RAW_STATE__ = pageState;
  globalThis.__RAWNODE_STATE_ENVELOPE__ = envelope;

  function parseLiveDirectiveCall(expr) {
    const s = String(expr || '').trim();
    if (!s) return null;
    const parenIdx = s.indexOf('(');
    if (parenIdx === -1) {
      return { action: s, params: [] };
    }
    const action = s.slice(0, parenIdx).trim();
    const argsRaw = s.slice(parenIdx + 1, s.lastIndexOf(')')).trim();
    if (!argsRaw) return { action, params: [] };
    const params = [];
    let cur = '';
    let quote = '';
    let depth = 0;
    for (let i = 0; i < argsRaw.length; i++) {
      const ch = argsRaw[i];
      if (quote) {
        if (ch === '\\' && i + 1 < argsRaw.length) {
          cur += ch + argsRaw[++i];
          continue;
        }
        if (ch === quote) quote = '';
        cur += ch;
        continue;
      }
      if (ch === "'" || ch === '"') {
        quote = ch;
        cur += ch;
        continue;
      }
      if (ch === '(' || ch === '[' || ch === '{') depth++;
      else if (ch === ')' || ch === ']' || ch === '}') depth--;
      if (ch === ',' && depth === 0) {
        params.push(parseLiveArgLiteral(cur));
        cur = '';
      } else {
        cur += ch;
      }
    }
    if (cur.trim() !== '') params.push(parseLiveArgLiteral(cur));
    return { action, params };
  }

  function parseLiveArgLiteral(raw) {
    const t = String(raw || '').trim();
    if ((t.startsWith("'") && t.endsWith("'")) || (t.startsWith('"') && t.endsWith('"'))) {
      return t.slice(1, -1);
    }
    if (t === 'true') return true;
    if (t === 'false') return false;
    if (t === 'null') return null;
    if (/^-?\d+(\.\d+)?$/.test(t)) return Number(t);
    try { return JSON.parse(t); } catch (_) { return t; }
  }

  function extractModelSpec(el) {
    if (!el || !el.attributes) return null;
    for (let i = 0; i < el.attributes.length; i++) {
      const a = el.attributes[i];
      if (!a || !a.name) continue;
      if (a.name === 'data-raw-model' || a.name === 'data-raw-model-live') {
        return {
          field: a.value,
          isLive: a.name === 'data-raw-model-live',
          isBlur: false,
          isNumber: false,
          debounceMs: 0
        };
      }
      if (a.name.startsWith('raw:model') || a.name.startsWith('wire:model')) {
        const parts = a.name.split('.').slice(1);
        let isLive = parts.includes('live');
        let isBlur = parts.includes('blur') || parts.includes('lazy');
        let isNumber = parts.includes('number');
        let debounceMs = 0;
        const debIdx = parts.indexOf('debounce');
        if (debIdx !== -1) {
          isLive = true;
          const dur = parts[debIdx + 1] || '250ms';
          if (dur.endsWith('ms')) debounceMs = parseInt(dur, 10) || 250;
          else if (dur.endsWith('s')) debounceMs = (parseFloat(dur) || 0.25) * 1000;
          else debounceMs = parseInt(dur, 10) || 250;
        }
        return { field: a.value, isLive, isBlur, isNumber, debounceMs };
      }
    }
    return null;
  }

  function readInputModelValue(el, isNumber = false) {
    if (el.type === 'checkbox') return !!el.checked;
    const raw = 'value' in el ? el.value : '';
    if (isNumber || el.type === 'number') {
      const n = Number(raw);
      return Number.isNaN(n) ? raw : n;
    }
    return raw;
  }

  function collectLiveModels(scopeEl) {
    const models = {};
    if (!scopeEl) return models;
    scopeEl.querySelectorAll('input,select,textarea').forEach((el) => {
      const spec = extractModelSpec(el);
      const key = spec ? spec.field : el.getAttribute('name');
      if (!key || key === '_csrf' || key === '_token' || key === '_method') return;
      if (el.type === 'radio') {
        if (el.checked) models[key] = readInputModelValue(el, spec?.isNumber);
      } else {
        models[key] = readInputModelValue(el, spec?.isNumber);
      }
    });
    return models;
  }

  function decodeSnapshotState(rawSnapshot) {
    if (!rawSnapshot) return {};
    try {
      const b64 = rawSnapshot.replace(/-/g, '+').replace(/_/g, '/');
      const pad = b64.length % 4 === 0 ? '' : '='.repeat(4 - (b64.length % 4));
      const jsonStr = atob(b64 + pad);
      const parsed = JSON.parse(jsonStr);
      return (parsed && typeof parsed.state === 'object' && parsed.state) ? parsed.state : {};
    } catch (_) {
      return {};
    }
  }

  try {
    const runtime = createReactiveRuntime({
      profile: 'production',
      buildId: envelope.buildId || 'rawgo-v1',
      assets: { document }
    });
    await runtime.boot();
    document.documentElement.setAttribute('data-rawgo-reactive', 'ready');

    const signalsMap = new Map();
    const initialSignals = pageState.signals || {};
    for (const [name, val] of Object.entries(initialSignals)) {
      if (name === '__proto__' || name === 'constructor' || name === 'prototype') continue;
      const sig = runtime.signal(val, { name });
      signalsMap.set(name, sig);
    }

    // Bind [data-rn-signal="name"] elements to live reactive signals
    document.querySelectorAll('[data-rn-signal]').forEach((el) => {
      const sigName = el.getAttribute('data-rn-signal');
      if (!sigName) return;
      let sig = signalsMap.get(sigName);
      if (!sig) {
        sig = runtime.signal(el.textContent || '', { name: sigName });
        signalsMap.set(sigName, sig);
      }
      runtime.effect(() => {
        const nextVal = String(sig());
        if (el.textContent !== nextVal) {
          el.textContent = nextVal;
        }
      });
    });

    // Bind reactive client filter inputs ([data-rn-filter-input="selector"]) using @rawgo/reactive signal + computed
    document.querySelectorAll('[data-rn-filter-input]').forEach((inputEl) => {
      const rowSelector = inputEl.getAttribute('data-rn-filter-input');
      const countTargetSel = inputEl.getAttribute('data-rn-filter-count');
      const countTarget = countTargetSel ? document.querySelector(countTargetSel) : null;
      if (!rowSelector) return;

      const querySig = runtime.signal(inputEl.value || '', { name: 'filterQuery' });
      signalsMap.set('filterQuery', querySig);

      inputEl.addEventListener('input', () => {
        querySig.set(inputEl.value || '');
      });

      runtime.effect(() => {
        const q = String(querySig() || '').trim().toLowerCase();
        const rows = document.querySelectorAll(rowSelector);
        let visibleCount = 0;
        rows.forEach((row) => {
          const text = (row.getAttribute('data-rn-filter-text') || row.textContent || '').toLowerCase();
          const show = !q || text.includes(q);
          row.hidden = !show;
          if (show) visibleCount++;
        });
        if (countTarget) {
          countTarget.textContent = String(visibleCount);
        }
      });
    });

    // Start HydrationRuntime if hydration boundaries exist in the envelope
    let hydrationRuntime = null;
    if (pageState.hydration && Array.isArray(pageState.hydration.boundaries) && pageState.hydration.boundaries.length > 0) {
      const HydMod = await import('@rawgo/reactive/hydration');
      if (typeof HydMod.HydrationRuntime === 'function') {
        hydrationRuntime = new HydMod.HydrationRuntime({
          runtime,
          manifest: pageState.hydration,
          root: document,
          strictBuildId: false
        });
        await hydrationRuntime.start();
      }
    }

    // Boot rawgo-live WebSocket runtime if [raw-live] components exist on the page
    let liveRuntime = null;
    if (typeof createLiveRuntime === 'function' && (document.querySelector('[raw-live]') || document.documentElement.hasAttribute('data-rawgo-live-ws'))) {
      const wsProto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
      const wsPath = document.documentElement.getAttribute('data-rawgo-live-ws') || '/ws/live';
      const wsUrl = wsPath.startsWith('ws') ? wsPath : (wsProto + '//' + window.location.host + wsPath);

      liveRuntime = createLiveRuntime({
        runtime,
        url: wsUrl,
        ackResult: 'payload',
        heartbeat: false
      });

      const registeredRoots = new Set();
      const cleanStatesByCid = new Map();
      const entangledByCid = new Map();
      const pollTimers = [];
      const debounceTimers = new WeakMap();
      let isSyncingFromServer = false;

      const bindSignalDomNodes = (scopeRoot) => {
        (scopeRoot || document).querySelectorAll('[data-rn-signal]').forEach((el) => {
          if (el.hasAttribute('data-rn-signal-bound')) return;
          const sigName = el.getAttribute('data-rn-signal');
          if (!sigName) return;
          let sig = signalsMap.get(sigName);
          if (!sig) {
            sig = runtime.signal(el.textContent || '', { name: sigName });
            signalsMap.set(sigName, sig);
          }
          el.setAttribute('data-rn-signal-bound', 'true');
          runtime.effect(() => {
            const nextVal = String(sig());
            if ('value' in el && (el.tagName === 'INPUT' || el.tagName === 'SELECT' || el.tagName === 'TEXTAREA')) {
              if (el.value !== nextVal) el.value = nextVal;
            } else if (el.textContent !== nextVal) {
              el.textContent = nextVal;
            }
          });
        });
      };

      const ensureEntangledSignal = (root, field, initialVal) => {
        const cid = root.getAttribute('data-rn-component-id') || root.getAttribute('data-rn-cid') || root.id;
        if (!cid || !field) return null;
        let compSignals = entangledByCid.get(cid);
        if (!compSignals) {
          compSignals = new Map();
          entangledByCid.set(cid, compSignals);
        }
        if (compSignals.has(field)) {
          return compSignals.get(field);
        }
        let sig = signalsMap.get(field);
        if (!sig) {
          sig = runtime.signal(initialVal, { name: field });
          signalsMap.set(field, sig);
        } else if (initialVal !== undefined) {
          isSyncingFromServer = true;
          try { sig.set(initialVal); } finally { isSyncingFromServer = false; }
        }
        compSignals.set(field, sig);

        let initialized = false;
        let lastSent = sig();
        runtime.effect(() => {
          const val = sig();
          if (!initialized) {
            initialized = true;
            lastSent = val;
            return;
          }
          if (isSyncingFromServer || Object.is(val, lastSent)) return;
          lastSent = val;
          void sendLiveAction(root, '$set', [field, val]).catch(() => {});
        });
        return sig;
      };

      const syncEntangledAndCleanState = (root, stateObj) => {
        if (!root) return;
        const cid = root.getAttribute('data-rn-component-id') || root.getAttribute('data-rn-cid') || root.id;
        const nextState = stateObj || decodeSnapshotState(root.getAttribute('raw-snapshot'));
        cleanStatesByCid.set(cid, Object.assign({}, nextState));

        // Discover any [raw:entangle] / [wire:entangle] elements inside root
        root.querySelectorAll('[raw\\:entangle],[raw\\:entangle\\.live],[wire\\:entangle],[wire\\:entangle\\.live],[data-raw-entangle]').forEach((el) => {
          const field = el.getAttribute('raw:entangle') || el.getAttribute('raw:entangle.live') || el.getAttribute('wire:entangle') || el.getAttribute('wire:entangle.live') || el.getAttribute('data-raw-entangle');
          if (field) {
            ensureEntangledSignal(root, field, nextState[field]);
          }
        });

        const compSignals = entangledByCid.get(cid);
        if (compSignals && compSignals.size > 0) {
          isSyncingFromServer = true;
          try {
            for (const [field, sig] of compSignals.entries()) {
              if (Object.prototype.hasOwnProperty.call(nextState, field)) {
                sig.set(nextState[field]);
              }
            }
          } finally {
            isSyncingFromServer = false;
          }
        }
        bindSignalDomNodes(root);
        updateDirtyIndicators(root);
      };

      const targetMatches = (el, activeName) => {
        const targetAttr = el.getAttribute('raw:target') || el.getAttribute('wire:target') || el.getAttribute('data-raw-target');
        if (!targetAttr) return true;
        if (!activeName) return false;
        const targets = targetAttr.split(',').map((s) => s.trim()).filter(Boolean);
        return targets.some((t) => {
          const base = t.indexOf('(') !== -1 ? t.slice(0, t.indexOf('(')).trim() : t;
          return base === activeName || t === activeName;
        });
      };

      const updateLoadingIndicators = (root, actionName, isLoading, params = []) => {
        if (!root) return;
        const effectiveTarget = (actionName === '$set' || actionName === '$toggle') && params.length > 0 ? String(params[0]) : actionName;
        root.querySelectorAll('*').forEach((el) => {
          if (!el.attributes) return;
          let hasLoading = false;
          let isRemove = false;
          let loadClass = '';
          let loadAttr = '';
          for (let i = 0; i < el.attributes.length; i++) {
            const a = el.attributes[i];
            if (!a || !a.name) continue;
            if (a.name === 'raw:loading' || a.name === 'wire:loading' || a.name === 'data-raw-loading-indicator') hasLoading = true;
            else if (a.name === 'raw:loading.remove' || a.name === 'wire:loading.remove') { hasLoading = true; isRemove = true; }
            else if (a.name === 'raw:loading.class' || a.name === 'wire:loading.class') { hasLoading = true; loadClass = a.value; }
            else if (a.name === 'raw:loading.attr' || a.name === 'wire:loading.attr') { hasLoading = true; loadAttr = a.value; }
          }
          if (!hasLoading || !targetMatches(el, effectiveTarget)) return;

          if (loadClass) {
            loadClass.split(/\s+/).filter(Boolean).forEach((cls) => {
              if (isLoading) el.classList.add(cls);
              else el.classList.remove(cls);
            });
          }
          if (loadAttr) {
            loadAttr.split(/\s+/).filter(Boolean).forEach((attrName) => {
              if (isLoading) el.setAttribute(attrName, '');
              else el.removeAttribute(attrName);
            });
          }
          if (!loadClass && !loadAttr) {
            if (isRemove) {
              el.hidden = !!isLoading;
            } else {
              el.hidden = !isLoading;
            }
          }
        });
      };

      const updateDirtyIndicators = (root) => {
        if (!root) return;
        const cid = root.getAttribute('data-rn-component-id') || root.getAttribute('data-rn-cid') || root.id;
        const clean = cleanStatesByCid.get(cid) || {};
        const dirtyFields = new Set();

        root.querySelectorAll('input,select,textarea').forEach((el) => {
          const spec = extractModelSpec(el);
          if (!spec || !spec.field) return;
          const curVal = readInputModelValue(el, spec.isNumber);
          const cleanVal = clean[spec.field];
          const isDirty = cleanVal !== undefined && String(curVal) !== String(cleanVal);
          if (isDirty) {
            dirtyFields.add(spec.field);
            el.setAttribute('data-raw-dirty', 'true');
          } else {
            el.removeAttribute('data-raw-dirty');
          }
        });

        if (dirtyFields.size > 0) root.setAttribute('data-raw-dirty', 'true');
        else root.removeAttribute('data-raw-dirty');

        root.querySelectorAll('*').forEach((el) => {
          if (!el.attributes) return;
          let hasDirty = false;
          let isRemove = false;
          let dirtyClass = '';
          for (let i = 0; i < el.attributes.length; i++) {
            const a = el.attributes[i];
            if (!a || !a.name) continue;
            if (a.name === 'raw:dirty' || a.name === 'wire:dirty') hasDirty = true;
            else if (a.name === 'raw:dirty.remove' || a.name === 'wire:dirty.remove') { hasDirty = true; isRemove = true; }
            else if (a.name === 'raw:dirty.class' || a.name === 'wire:dirty.class') { hasDirty = true; dirtyClass = a.value; }
          }
          if (!hasDirty) return;
          const targetAttr = el.getAttribute('raw:target') || el.getAttribute('wire:target');
          const matchesDirty = targetAttr
            ? targetAttr.split(',').map((s) => s.trim()).some((f) => dirtyFields.has(f))
            : dirtyFields.size > 0;

          if (dirtyClass) {
            dirtyClass.split(/\s+/).filter(Boolean).forEach((cls) => {
              if (matchesDirty) el.classList.add(cls);
              else el.classList.remove(cls);
            });
          } else if (isRemove) {
            el.hidden = matchesDirty;
          } else {
            el.hidden = !matchesDirty;
          }
        });
      };

      const setupPollDirectives = (root) => {
        if (!root) return;
        const candidates = [root, ...root.querySelectorAll('*')];
        candidates.forEach((el) => {
          if (!el.attributes || el.hasAttribute('data-raw-poll-bound')) return;
          for (let i = 0; i < el.attributes.length; i++) {
            const a = el.attributes[i];
            if (!a || !a.name) continue;
            if (a.name.startsWith('raw:poll') || a.name.startsWith('wire:poll')) {
              el.setAttribute('data-raw-poll-bound', 'true');
              const parts = a.name.split('.').slice(1);
              const keepAlive = parts.includes('keep-alive');
              let intervalMs = 2000;
              for (const p of parts) {
                if (p.endsWith('ms')) intervalMs = parseInt(p, 10) || 2000;
                else if (p.endsWith('s')) intervalMs = (parseFloat(p) || 2) * 1000;
              }
              const parsed = parseLiveDirectiveCall(a.value || '$refresh') || { action: '$refresh', params: [] };
              const timer = setInterval(() => {
                if (!document.contains(root)) {
                  clearInterval(timer);
                  return;
                }
                if (!keepAlive && document.visibilityState === 'hidden') return;
                void sendLiveAction(root, parsed.action, parsed.params).catch(() => {});
              }, Math.max(100, intervalMs));
              pollTimers.push(timer);
              break;
            }
          }
        });
      };

      const registerLiveDomRoots = () => {
        document.querySelectorAll('[raw-live]').forEach((root) => {
          const cid = root.getAttribute('data-rn-component-id') || root.getAttribute('data-rn-cid') || root.id;
          if (!cid) return;
          if (!registeredRoots.has(cid)) {
            registeredRoots.add(cid);
            liveRuntime.register(cid, { id: cid, status: 'mounted', root });
          }
          syncEntangledAndCleanState(root, null);
          setupPollDirectives(root);
        });
      };
      registerLiveDomRoots();

      liveRuntime.connection.on('open', () => {
        document.documentElement.setAttribute('data-rawgo-live', 'connected');
        document.dispatchEvent(new CustomEvent('raw:connected', { detail: { url: wsUrl } }));
        // Send signed snapshots of all mounted [raw-live] components for instant server session registration
        const snapshots = {};
        document.querySelectorAll('[raw-live]').forEach((root) => {
          const cid = root.getAttribute('data-rn-component-id') || root.getAttribute('data-rn-cid') || root.id;
          const snapshot = root.getAttribute('raw-snapshot');
          const signature = root.getAttribute('raw-signature');
          if (cid && snapshot && signature) {
            snapshots[cid] = { snapshot, signature };
          }
        });
        if (Object.keys(snapshots).length > 0) {
          try {
            liveRuntime.connection.send('recovery_sync', { snapshots });
          } catch (_) {}
        }
      });

      liveRuntime.connection.on('close', () => {
        document.documentElement.setAttribute('data-rawgo-live', 'disconnected');
        document.dispatchEvent(new CustomEvent('raw:disconnected', { detail: {} }));
      });

      const applyLiveEffects = (sourceRoot, effects) => {
        if (!effects || typeof effects !== 'object') return;
        if (Array.isArray(effects.dispatches)) {
          effects.dispatches.forEach((d) => {
            if (!d || !d.event) return;
            document.dispatchEvent(new CustomEvent('raw:event:' + d.event, { detail: d.payload, bubbles: true }));
            document.dispatchEvent(new CustomEvent(d.event, { detail: d.payload, bubbles: true }));
            // Also trigger declarative [raw:on:<event>="action"] listeners on mounted components
            document.querySelectorAll('[raw-live]').forEach((compRoot) => {
              const cid = compRoot.getAttribute('data-rn-component-id') || compRoot.id;
              const cname = compRoot.getAttribute('raw-live') || compRoot.getAttribute('raw-name');
              if (d.to && d.to !== cid && d.to !== cname) return;
              const candidates = [compRoot, ...compRoot.querySelectorAll('*')];
              candidates.forEach((el) => {
                const handlerExpr = el.getAttribute?.('raw:on:' + d.event) || el.getAttribute?.('wire:on:' + d.event) || el.getAttribute?.('data-raw-on-' + d.event);
                if (!handlerExpr) return;
                const parsed = parseLiveDirectiveCall(handlerExpr);
                if (parsed) {
                  const args = parsed.params.length > 0 ? parsed.params : (d.payload !== undefined ? [d.payload] : []);
                  void sendLiveAction(compRoot, parsed.action, args).catch(() => {});
                }
              });
            });
          });
        }
        if (effects.redirect && effects.redirect.url) {
          const ev = new CustomEvent('raw:redirect', { detail: effects.redirect, cancelable: true });
          document.dispatchEvent(ev);
          if (!ev.defaultPrevented && !liveFacade.preventRedirect) {
            window.location.assign(effects.redirect.url);
          }
        }
      };

      // Handle real-time raw:stream chunks pushed over WebSocket before/during actions
      liveRuntime.connection.on('stream', (payload) => {
        if (!payload || !payload.target) return;
        const targetName = String(payload.target);
        const scope = payload.componentId
          ? (document.querySelector('[data-rn-component-id="' + payload.componentId + '"]') || document)
          : document;
        const streamEls = scope.querySelectorAll('[raw\\:stream="' + targetName + '"],[wire\\:stream="' + targetName + '"],[data-raw-stream="' + targetName + '"]');
        streamEls.forEach((el) => {
          const chunk = String(payload.content ?? '');
          if (payload.replace) {
            el.textContent = chunk;
          } else {
            el.textContent = (el.textContent || '') + chunk;
          }
          el.setAttribute('data-raw-stream-cached', el.textContent);
        });
        document.dispatchEvent(new CustomEvent('raw:stream', { detail: payload }));
      });

      liveRuntime.on('patched', (result, packet) => {
        const cid = packet?.componentId || packet?.payload?.componentId;
        const root = cid ? document.querySelector('[data-rn-component-id="' + cid + '"],[data-rn-cid="' + cid + '"]') : null;
        if (root && packet?.payload) {
          if (packet.payload.snapshot) root.setAttribute('raw-snapshot', packet.payload.snapshot);
          if (packet.payload.signature) root.setAttribute('raw-signature', packet.payload.signature);
          root.removeAttribute('data-raw-loading');
          updateLoadingIndicators(root, root.getAttribute('data-raw-last-action') || '', false);
          syncEntangledAndCleanState(root, packet.payload.state);
          setupPollDirectives(root);
        }
        if (packet?.payload?.effects) {
          applyLiveEffects(root, packet.payload.effects);
        }
        document.documentElement.setAttribute('data-rawgo-live-patched', 'true');
        document.dispatchEvent(new CustomEvent('raw:live:response', { detail: packet?.payload || {} }));
        document.dispatchEvent(new CustomEvent('raw:after-update', {
          detail: { cid, component: root, response: packet?.payload || {} }
        }));
        const beacon = root?.getAttribute('data-raw-patch-beacon') || document.querySelector('[data-raw-patch-beacon]')?.getAttribute('data-raw-patch-beacon');
        if (beacon) {
          void fetch(beacon).catch(() => {});
        }
      });

      let renderSeq = 0;
      const sendLiveAction = (rootOrId, action, params = [], extraModels = null) => {
        const root = typeof rootOrId === 'string'
          ? document.querySelector('[data-rn-component-id="' + rootOrId + '"],[data-rn-cid="' + rootOrId + '"],#' + rootOrId)
          : rootOrId?.closest?.('[raw-live]') || rootOrId;
        if (!root) return Promise.reject(new Error('Live component root not found'));
        const cid = root.getAttribute('data-rn-component-id') || root.getAttribute('data-rn-cid') || root.id;
        const snapshot = root.getAttribute('raw-snapshot') || '';
        const signature = root.getAttribute('raw-signature') || '';
        const renderId = 'rnd_' + Date.now() + '_' + (++renderSeq);
        const models = extraModels || collectLiveModels(root);

        root.setAttribute('data-pending-id', renderId);
        root.setAttribute('data-raw-loading', 'true');
        root.setAttribute('data-raw-last-action', action);
        updateLoadingIndicators(root, action, true, Array.isArray(params) ? params : [params]);
        document.dispatchEvent(new CustomEvent('raw:live:action', {
          detail: { cid, action, params, renderId }
        }));

        return liveRuntime.connection.send('action', {
          action,
          params: Array.isArray(params) ? params : [params],
          models,
          snapshot,
          signature,
          renderId
        }, {
          componentId: cid,
          generation: 1,
          ack: true
        }).then((ackPayload) => {
          document.dispatchEvent(new CustomEvent('raw:live:ack', { detail: ackPayload || { renderId } }));
          return ackPayload;
        }).catch((err) => {
          root.removeAttribute('data-raw-loading');
          updateLoadingIndicators(root, action, false, Array.isArray(params) ? params : [params]);
          document.dispatchEvent(new CustomEvent('raw:live:ack', {
            detail: { renderId, error: { message: err?.message || String(err) } }
          }));
          throw err;
        });
      };

      const checkLiveConfirm = (el) => {
        if (!el || !el.getAttribute) return true;
        const msg = el.getAttribute('raw:confirm') || el.getAttribute('wire:confirm') || el.getAttribute('data-raw-confirm');
        if (!msg) return true;
        if (typeof liveFacade.confirmHandler === 'function') {
          return !!liveFacade.confirmHandler(msg, el);
        }
        return typeof window.confirm === 'function' ? window.confirm(msg) : true;
      };

      const liveFacade = {
        runtime: liveRuntime,
        confirmHandler: null,
        preventRedirect: false,
        connectionState() {
          return {
            connected: liveRuntime.connection.state === 'open',
            state: liveRuntime.connection.state
          };
        },
        call(root, action, params = []) {
          void sendLiveAction(root, action, params).catch(() => {});
          return true;
        },
        action(rootOrId, action, params = [], models = null) {
          return sendLiveAction(rootOrId, action, params, models);
        },
        entangle(rootOrId, field, initialVal = undefined) {
          const root = typeof rootOrId === 'string'
            ? document.querySelector('[data-rn-component-id="' + rootOrId + '"],[data-rn-cid="' + rootOrId + '"],#' + rootOrId)
            : rootOrId?.closest?.('[raw-live]') || rootOrId;
          return root ? ensureEntangledSignal(root, field, initialVal) : null;
        },
        signal(field) {
          return signalsMap.get(field) || null;
        },
        join(room, meta = {}) {
          return liveRuntime.join(room, meta);
        },
        leave(room) {
          return liveRuntime.leave(room);
        }
      };

      globalThis.RawGo = Object.assign(globalThis.RawGo || {}, { Live: liveFacade });
      globalThis.RawNode = Object.assign(globalThis.RawNode || {}, { Live: liveFacade });

      // Event delegation for raw:click / wire:click
      document.addEventListener('click', (e) => {
        const trigger = e.target?.closest?.('[raw\\:click],[wire\\:click],[data-raw-click]');
        if (!trigger) return;
        const root = trigger.closest('[raw-live]');
        if (!root) return;
        const expr = trigger.getAttribute('raw:click') || trigger.getAttribute('wire:click') || trigger.getAttribute('data-raw-click');
        const parsed = parseLiveDirectiveCall(expr);
        if (!parsed) return;
        if (trigger.tagName === 'A' || trigger.type === 'submit' || trigger.type === 'button') {
          e.preventDefault();
        }
        if (!checkLiveConfirm(trigger)) return;
        void sendLiveAction(root, parsed.action, parsed.params);
      });

      // Event delegation for raw:submit / wire:submit / wire:submit.prevent
      document.addEventListener('submit', (e) => {
        const form = e.target?.closest?.('form[raw\\:submit],form[wire\\:submit],form[wire\\:submit\\.prevent],form[data-raw-submit]');
        if (!form) return;
        const root = form.closest('[raw-live]');
        if (!root) return;
        const expr = form.getAttribute('raw:submit') || form.getAttribute('wire:submit') || form.getAttribute('wire:submit.prevent') || form.getAttribute('data-raw-submit');
        const parsed = parseLiveDirectiveCall(expr);
        if (!parsed) return;
        e.preventDefault();
        if (!checkLiveConfirm(form)) return;
        const formModels = Object.assign(collectLiveModels(root), collectLiveModels(form));
        void sendLiveAction(root, parsed.action, parsed.params, formModels);
      });

      // Event delegation for raw:keydown / wire:keydown (.enter, .escape, .space, .up, .down, etc.)
      document.addEventListener('keydown', (e) => {
        const target = e.target;
        if (!target || !target.attributes) return;
        const root = target.closest?.('[raw-live]');
        if (!root) return;
        for (let i = 0; i < target.attributes.length; i++) {
          const a = target.attributes[i];
          if (!a || !a.name) continue;
          if (!a.name.startsWith('raw:keydown') && !a.name.startsWith('wire:keydown')) continue;
          const mods = a.name.split('.').slice(1);
          const keyChecks = {
            enter: () => e.key === 'Enter',
            escape: () => e.key === 'Escape' || e.key === 'Esc',
            esc: () => e.key === 'Escape' || e.key === 'Esc',
            space: () => e.key === ' ' || e.code === 'Space',
            tab: () => e.key === 'Tab',
            up: () => e.key === 'ArrowUp',
            down: () => e.key === 'ArrowDown',
            left: () => e.key === 'ArrowLeft',
            right: () => e.key === 'ArrowRight'
          };
          const matched = mods.every((m) => (keyChecks[m] ? keyChecks[m]() : true));
          if (!matched) continue;
          const parsed = parseLiveDirectiveCall(a.value);
          if (!parsed) continue;
          if (mods.includes('prevent') || mods.includes('enter')) e.preventDefault();
          if (!checkLiveConfirm(target)) return;
          void sendLiveAction(root, parsed.action, parsed.params);
          break;
        }
      });

      // Event delegation for raw:model* / wire:model* (.live, .debounce.<N>ms, .blur, .lazy, .number)
      const handleModelEvent = (e, isInputEvent) => {
        const target = e.target;
        if (!target || !target.attributes) return;
        const root = target.closest?.('[raw-live]');
        if (!root) return;
        const spec = extractModelSpec(target);
        if (!spec || !spec.field) return;

        updateDirtyIndicators(root);

        if (isInputEvent) {
          if (!spec.isLive) return;
          const val = readInputModelValue(target, spec.isNumber);
          if (spec.debounceMs > 0) {
            const prevTimer = debounceTimers.get(target);
            if (prevTimer) clearTimeout(prevTimer);
            const nextTimer = setTimeout(() => {
              debounceTimers.delete(target);
              void sendLiveAction(root, '$set', [spec.field, readInputModelValue(target, spec.isNumber)]);
            }, spec.debounceMs);
            debounceTimers.set(target, nextTimer);
          } else {
            void sendLiveAction(root, '$set', [spec.field, val]);
          }
        } else {
          // change/blur event
          if (spec.isLive && !spec.isBlur) return;
          const val = readInputModelValue(target, spec.isNumber);
          void sendLiveAction(root, '$set', [spec.field, val]);
        }
      };
      document.addEventListener('input', (e) => handleModelEvent(e, true));
      document.addEventListener('change', (e) => handleModelEvent(e, false));

      await liveRuntime.start();

      // Execute any [raw:init] / [wire:init] / [data-raw-init] actions once the WebSocket is open
      document.querySelectorAll('[raw\\:init],[wire\\:init],[data-raw-init]').forEach((el) => {
        if (el.hasAttribute('data-raw-init-ran')) return;
        const root = el.closest?.('[raw-live]');
        if (!root) return;
        const expr = el.getAttribute('raw:init') || el.getAttribute('wire:init') || el.getAttribute('data-raw-init');
        const parsed = parseLiveDirectiveCall(expr);
        if (!parsed) return;
        el.setAttribute('data-raw-init-ran', 'true');
        void sendLiveAction(root, parsed.action, parsed.params);
      });
    }

    document.documentElement.setAttribute('data-rawgo-reactive', 'ready');
    globalThis.RawGoReactive = { runtime, signals: signalsMap, hydration: hydrationRuntime, live: liveRuntime };

    window.addEventListener('pagehide', () => {
      if (liveRuntime) void liveRuntime.close();
      if (hydrationRuntime) void hydrationRuntime.close();
      void runtime.close();
    }, { once: true });
  } catch (err) {
    document.documentElement.setAttribute('data-rawgo-reactive-error', String(err?.message || err));
    console.warn('[RawGo Reactive] Bootstrap skipped or failed:', err);
  }
})();
`

// HydrationBoundary describes a progressive island hydration region matching
// @rawgo/reactive's HydrationManifest contract.
type HydrationBoundary struct {
	ID           string         `json:"id"`
	Selector     string         `json:"selector"`
	Module       string         `json:"module,omitempty"`
	Component    string         `json:"component,omitempty"`
	Props        map[string]any `json:"props,omitempty"`
	State        any            `json:"state,omitempty"`
	Policy       string         `json:"policy"`
	Dependencies []string       `json:"dependencies"`
	Media        string         `json:"media,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// HydrationManifestData matches @rawgo/reactive's HydrationManifest.toJSON() contract.
type HydrationManifestData struct {
	Version    int                 `json:"version"`
	BuildID    string              `json:"buildId,omitempty"`
	Boundaries []HydrationBoundary `json:"boundaries"`
}

// ReactiveStateEnvelope matches @rawgo/reactive's StateSerializer.serialize() contract
// emitted inside <script type="application/json" id="__RAWNODE_STATE__">.
type ReactiveStateEnvelope struct {
	Version   int            `json:"version"`
	BuildID   string         `json:"buildId,omitempty"`
	CreatedAt int64          `json:"createdAt"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	State     map[string]any `json:"state"`
}

// MaxReactiveStateBytes is the default 2 MiB maximum state payload size matching StateSerializer.js.
const MaxReactiveStateBytes = 2 * 1024 * 1024

// SerializeReactiveState serializes state, initial signals, and hydration boundaries into an
// XSS-escaped JSON string compatible with @rawgo/reactive's StateSerializer.deserialize().
func SerializeReactiveState(state map[string]any, signals map[string]any, boundaries []HydrationBoundary, buildID string) (string, error) {
	if buildID == "" {
		buildID = "rawgo-v1"
	}
	mergedState := make(map[string]any, len(state)+2)
	for k, v := range state {
		if k == "__proto__" || k == "constructor" || k == "prototype" {
			continue
		}
		mergedState[k] = v
	}
	cleanSignals := make(map[string]any, len(signals))
	for k, v := range signals {
		if k == "__proto__" || k == "constructor" || k == "prototype" {
			continue
		}
		cleanSignals[k] = v
	}
	mergedState["signals"] = cleanSignals
	if boundaries == nil {
		boundaries = []HydrationBoundary{}
	}
	for i := range boundaries {
		if boundaries[i].Policy == "" {
			boundaries[i].Policy = "immediate"
		}
		if boundaries[i].Selector == "" && boundaries[i].ID != "" {
			boundaries[i].Selector = fmt.Sprintf(`[data-rn-hydrate=%q]`, boundaries[i].ID)
		}
		if boundaries[i].Dependencies == nil {
			boundaries[i].Dependencies = []string{}
		}
	}
	mergedState["hydration"] = HydrationManifestData{
		Version:    1,
		BuildID:    buildID,
		Boundaries: boundaries,
	}

	env := ReactiveStateEnvelope{
		Version:   1,
		BuildID:   buildID,
		CreatedAt: time.Now().UTC().UnixMilli(),
		Metadata:  map[string]any{"engine": "rawgo-view"},
		State:     mergedState,
	}

	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	// Escape <, U+2028, and U+2029 identically to @rawgo/reactive/ssr/StateSerializer.js
	escaped := strings.ReplaceAll(string(raw), "<", `\u003c`)
	escaped = strings.ReplaceAll(escaped, "\u2028", `\u2028`)
	escaped = strings.ReplaceAll(escaped, "\u2029", `\u2029`)
	if len(escaped) > MaxReactiveStateBytes {
		return "", errors.New("view: SSR reactive state exceeds configured 2 MiB limit")
	}
	return escaped, nil
}

// ReactiveStateScript renders the <script type="application/json" id="__RAWNODE_STATE__"> element.
func ReactiveStateScript(state map[string]any, signals map[string]any, boundaries []HydrationBoundary, buildID string) (template.HTML, error) {
	serialized, err := SerializeReactiveState(state, signals, boundaries, buildID)
	if err != nil {
		return "", err
	}
	return template.HTML(`<script type="application/json" id="__RAWNODE_STATE__">` + serialized + `</script>`), nil
}

// ReactiveImportMapJSON returns the deterministic JSON body of the browser <script type="importmap">
// mapping @rawgo/reactive and @rawnode/reactive specifiers to basePath (default "/reactive").
func ReactiveImportMapJSON(basePath string) string {
	base := "/" + strings.Trim(basePath, "/")
	if base == "/" {
		base = "/reactive"
	}
	return fmt.Sprintf(`{"imports":{"@rawgo/reactive":"%[1]s/index.js","@rawgo/reactive/":"%[1]s/","@rawgo/reactive/reactivity":"%[1]s/libs/reactivity.js","@rawgo/reactive/runtime":"%[1]s/runtime/index.js","@rawgo/reactive/hydration":"%[1]s/hydration/index.js","@rawgo/reactive/directives":"%[1]s/directives/directives.js","@rawgo/reactive/live":"%[1]s/live/index.js","@rawgo/reactive/router":"%[1]s/router/enterprise.js","@rawgo/reactive/ssr":"%[1]s/ssr/index.js","@rawgo/reactive/data":"%[1]s/data/index.js","@rawgo/reactive/components":"%[1]s/components/index.js","@rawnode/reactive":"%[1]s/index.js","@rawnode/reactive/":"%[1]s/","@rawnode/reactive/reactivity":"%[1]s/libs/reactivity.js","@rawnode/reactive/runtime":"%[1]s/runtime/index.js","@rawnode/reactive/hydration":"%[1]s/hydration/index.js","@rawnode/reactive/directives":"%[1]s/directives/directives.js","@rawnode/reactive/live":"%[1]s/live/index.js","#reactive/data":"%[1]s/data/index.js","#reactive/data/":"%[1]s/data/","#reactive/live":"%[1]s/live/index.js","#reactive/live/":"%[1]s/live/","#reactive/rendering":"%[1]s/rendering/index.js","#reactive/rendering/":"%[1]s/rendering/"}}`, base)
}

// ReactiveImportMap returns a <script type="importmap"> tag for @rawgo/reactive.
func ReactiveImportMap(basePath string) template.HTML {
	return template.HTML(`<script type="importmap">` + ReactiveImportMapJSON(basePath) + `</script>`)
}

// ReactiveImportMapCSPHash returns the "'sha256-...'" CSP source expression authorizing
// the deterministic <script type="importmap"> emitted by ReactiveImportMap(basePath).
func ReactiveImportMapCSPHash(basePath string) string {
	sum := sha256.Sum256([]byte(ReactiveImportMapJSON(basePath)))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// NewModuleDirHandler returns an http.Handler that safely serves ES modules (.js, .mjs, .json, .css)
// from a local directory (such as frontend/reactive) mounted under urlPrefix (e.g. "/reactive"),
// enforcing strict path-traversal containment, ETag caching, and X-Content-Type-Options: nosniff.
func NewModuleDirHandler(dir string, urlPrefix string) http.Handler {
	cleanDir := filepath.Clean(dir)
	prefix := "/" + strings.Trim(urlPrefix, "/")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.Path
		if strings.Contains(rawPath, "..") || strings.ContainsRune(rawPath, '\\') || strings.ContainsRune(rawPath, '\x00') {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		rel := strings.TrimPrefix(rawPath, prefix)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			rel = "index.js"
		}
		for _, seg := range strings.Split(rel, "/") {
			if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		fullPath := filepath.Join(cleanDir, filepath.FromSlash(rel))
		relCheck, err := filepath.Rel(cleanDir, fullPath)
		if err != nil || strings.HasPrefix(relCheck, "..") {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		info, err := os.Stat(fullPath)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		ext := strings.ToLower(filepath.Ext(fullPath))
		var contentType string
		switch ext {
		case ".js", ".mjs":
			contentType = "text/javascript; charset=utf-8"
		case ".json":
			contentType = "application/json; charset=utf-8"
		case ".css":
			contentType = "text/css; charset=utf-8"
		case ".ts":
			contentType = "text/plain; charset=utf-8"
		default:
			http.Error(w, "Forbidden file type", http.StatusForbidden)
			return
		}

		data, err := os.ReadFile(fullPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		sum := sha256.Sum256(data)
		etag := fmt.Sprintf(`"%s"`, hex.EncodeToString(sum[:8]))
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "public, max-age=300")
		if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(data)
		}
	})
}
