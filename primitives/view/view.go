// Package view provides a server-rendered html/template view engine, form/error
// binding helpers, content-hashed static asset serving, and a built-in vanilla
// CSS/JavaScript progressive enhancement runtime using only the Go standard library.
package view

import (
	"bytes"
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

// BuiltinReactiveBootJS boots @rawgo/reactive in the browser from the server-serialized
// #__RAWNODE_STATE__ JSON envelope, initializes scoped signals and HydrationRuntime
// boundaries, binds declarative reactive signal/filter elements, and cleans up on pagehide.
const BuiltinReactiveBootJS = `
(async () => {
  'use strict';
  if (typeof window === 'undefined' || typeof document === 'undefined') return;

  const stateEl = document.getElementById('__RAWNODE_STATE__');
  if (!stateEl) return;

  let envelope = null;
  try {
    envelope = JSON.parse(stateEl.textContent || '{}');
  } catch (err) {
    console.warn('[RawGo Reactive] Failed to parse #__RAWNODE_STATE__:', err);
    return;
  }

  const pageState = (envelope && envelope.state) ? envelope.state : {};
  globalThis.__RAW_STATE__ = pageState;
  globalThis.__RAWNODE_STATE_ENVELOPE__ = envelope;

  try {
    const Reactive = await import('@rawgo/reactive');
    globalThis.RawnodeReactive = Reactive;

    const runtime = Reactive.createReactiveRuntime({
      profile: 'production',
      buildId: envelope.buildId || 'rawgo-v1',
      assets: { document }
    });
    await runtime.boot();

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

    // Apply @rawgo/reactive directives on [data-rn-directives] subtrees
    if (typeof Reactive.applyDirectivesTree === 'function') {
      document.querySelectorAll('[data-rn-directives]').forEach((rootEl) => {
        try {
          Reactive.applyDirectivesTree(rootEl, pageState);
        } catch (err) {
          console.warn('[RawGo Reactive] Directive binding error:', err);
        }
      });
    }

    // Start HydrationRuntime if hydration boundaries exist in the envelope
    let hydrationRuntime = null;
    if (pageState.hydration && Array.isArray(pageState.hydration.boundaries) && pageState.hydration.boundaries.length > 0 && typeof Reactive.HydrationRuntime === 'function') {
      hydrationRuntime = new Reactive.HydrationRuntime({
        runtime,
        manifest: pageState.hydration,
        root: document,
        strictBuildId: false
      });
      await hydrationRuntime.start();
    }

    document.documentElement.setAttribute('data-rawgo-reactive', 'ready');
    globalThis.RawGoReactive = { runtime, Reactive, signals: signalsMap, hydration: hydrationRuntime };

    window.addEventListener('pagehide', () => {
      if (hydrationRuntime) void hydrationRuntime.close();
      void runtime.close();
    }, { once: true });
  } catch (err) {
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
