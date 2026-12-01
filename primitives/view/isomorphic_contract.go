package view

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

// ViewContractVersion identifies the shared RawGo Blade-like isomorphic view language specification.
const ViewContractVersion = "1.0.0"

// Deterministic diagnostic codes shared between Go (rawgo-view) and Browser (rawgo-reactive / view-client).
const (
	DiagUnclosedExpression         = "RAWGO_VIEW_UNCLOSED_EXPRESSION"
	DiagUnclosedDirective          = "RAWGO_VIEW_UNCLOSED_DIRECTIVE"
	DiagUnexpectedClosingDirective = "RAWGO_VIEW_UNEXPECTED_CLOSING_DIRECTIVE"
	DiagMalformedExpression        = "RAWGO_VIEW_MALFORMED_EXPRESSION"
	DiagServerOnlyDirective        = "RAWGO_VIEW_SERVER_ONLY_DIRECTIVE"
	DiagViewNotFound               = "RAWGO_VIEW_NOT_FOUND"
	DiagPathTraversal              = "RAWGO_VIEW_PATH_TRAVERSAL"
	DiagRevisionMismatch           = "RAWGO_VIEW_REVISION_MISMATCH"
)

// ErrInvalidViewName indicates a path traversal or invalid logical view identifier.
var ErrInvalidViewName = errors.New("view: invalid logical view name")

// ErrServerOnlyView indicates a view or directive is server-owned and ineligible for browser compilation.
var ErrServerOnlyView = errors.New("view: server-only view or directive")

// ErrRevisionMismatch indicates a client/server view or state revision skew.
var ErrRevisionMismatch = errors.New("view: view revision mismatch")

// ViewDiagnosticError represents a structured template parse, evaluation, or boundary error
// with logical view identifier and 1-based line/column source location.
type ViewDiagnosticError struct {
	Code      string `json:"code"`
	View      string `json:"view"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	Directive string `json:"directive,omitempty"`
	Message   string `json:"message"`
	Cause     error  `json:"-"`
}

func (e *ViewDiagnosticError) Error() string {
	loc := e.View
	if loc == "" {
		loc = "inline"
	}
	if e.Line > 0 {
		loc = fmt.Sprintf("%s:%d:%d", loc, e.Line, e.Column)
	}
	if e.Directive != "" {
		return fmt.Sprintf("%s [%s] (@%s): %s", e.Code, loc, e.Directive, e.Message)
	}
	return fmt.Sprintf("%s [%s]: %s", e.Code, loc, e.Message)
}

func (e *ViewDiagnosticError) Unwrap() error {
	if e.Cause != nil {
		return e.Cause
	}
	switch e.Code {
	case DiagViewNotFound:
		return ErrTemplateNotFound
	case DiagPathTraversal:
		return ErrInvalidViewName
	case DiagServerOnlyDirective:
		return ErrServerOnlyView
	case DiagRevisionMismatch:
		return ErrRevisionMismatch
	}
	return nil
}

func splitViewNamespace(name string) (ns string, rest string, hasNS bool) {
	trimmed := strings.TrimSpace(name)
	idx := strings.Index(trimmed, "::")
	if idx <= 0 {
		return "", trimmed, false
	}
	return trimmed[:idx], trimmed[idx+2:], true
}

func isValidViewNamespaceIdent(ns string) bool {
	if ns == "" || len(ns) > 64 {
		return false
	}
	for i := 0; i < len(ns); i++ {
		c := ns[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func isCleanLogicalViewFastPath(s string) bool {
	n := len(s)
	if n == 0 || s[0] <= ' ' || s[n-1] <= ' ' || s[0] == '/' || s[0] == '.' {
		return false
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if c == 0 || c == '\\' || c == ':' {
			return false
		}
		if c == '.' && i+1 < n && s[i+1] == '.' {
			return false
		}
		if c == '/' && i+1 < n && s[i+1] == '/' {
			return false
		}
	}
	return true
}

// ValidateLogicalViewName ensures a logical view name cannot traverse directories or escape the canonical root.
func ValidateLogicalViewName(name string) error {
	if isCleanLogicalViewFastPath(name) {
		return nil
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return &ViewDiagnosticError{
			Code:    DiagPathTraversal,
			View:    name,
			Line:    1,
			Column:  1,
			Message: "logical view name must not be empty",
			Cause:   ErrInvalidViewName,
		}
	}
	if ns, rest, hasNS := splitViewNamespace(trimmed); hasNS {
		if !isValidViewNamespaceIdent(ns) || strings.Contains(rest, "::") {
			return &ViewDiagnosticError{
				Code:    DiagPathTraversal,
				View:    name,
				Line:    1,
				Column:  1,
				Message: fmt.Sprintf("invalid view namespace in identifier %q", name),
				Cause:   ErrInvalidViewName,
			}
		}
		trimmed = rest
		if trimmed == "" {
			return &ViewDiagnosticError{
				Code:    DiagPathTraversal,
				View:    name,
				Line:    1,
				Column:  1,
				Message: fmt.Sprintf("empty target in namespaced view identifier %q", name),
				Cause:   ErrInvalidViewName,
			}
		}
	}
	if strings.ContainsRune(trimmed, 0) ||
		strings.ContainsRune(trimmed, '\\') ||
		strings.ContainsRune(trimmed, ':') ||
		strings.HasPrefix(trimmed, "/") ||
		strings.HasPrefix(trimmed, ".") ||
		strings.Contains(trimmed, "..") ||
		strings.Contains(trimmed, "//") {
		return &ViewDiagnosticError{
			Code:    DiagPathTraversal,
			View:    name,
			Line:    1,
			Column:  1,
			Message: fmt.Sprintf("path traversal or unsafe characters in view identifier %q", name),
			Cause:   ErrInvalidViewName,
		}
	}
	return nil
}

var canonicalViewExtensions = []string{
	".blade.html",
	".blade.tmpl",
	".blade.md",
	".blade.markdown",
	".html",
	".tmpl",
	".md",
	".markdown",
}

// NormalizeLogicalViewName converts dotted or slashed view names into canonical slash form
// (e.g., "partials.incident-preview-card" -> "partials/incident-preview-card"),
// while preserving optional "namespace::" prefixes and ".server" or ".private" boundary suffixes.
func NormalizeLogicalViewName(name string) string {
	ns, clean, hasNS := splitViewNamespace(name)
	clean = strings.TrimSpace(clean)
	for _, ext := range canonicalViewExtensions {
		if len(clean) > len(ext) && strings.EqualFold(clean[len(clean)-len(ext):], ext) {
			clean = clean[:len(clean)-len(ext)]
			break
		}
	}
	suffix := ""
	lower := strings.ToLower(clean)
	if strings.HasSuffix(lower, ".server") {
		suffix = ".server"
		clean = clean[:len(clean)-len(".server")]
	} else if strings.HasSuffix(lower, ".private") {
		suffix = ".private"
		clean = clean[:len(clean)-len(".private")]
	}
	normalized := strings.ReplaceAll(clean, ".", "/") + suffix
	if hasNS {
		return strings.ToLower(ns) + "::" + normalized
	}
	return normalized
}

func isAutomaticServerOnlyViewName(name string) (bool, string) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false, ""
	}
	norm := NormalizeLogicalViewName(trimmed)
	lowerNorm := strings.ToLower(norm)
	if strings.HasSuffix(lowerNorm, ".server") {
		return true, fmt.Sprintf("view %q uses server-only naming suffix (*.server.*)", trimmed)
	}
	if strings.HasSuffix(lowerNorm, ".private") {
		return true, fmt.Sprintf("view %q uses private naming suffix (*.private.*)", trimmed)
	}
	for _, seg := range strings.Split(lowerNorm, "/") {
		switch seg {
		case "_private", "private", "emails", "mail", "admin":
			return true, fmt.Sprintf("view %q resides under server-only namespace %q", trimmed, seg+"/")
		}
	}
	return false, ""
}

// SetRoot configures the canonical filesystem view directory (e.g. "resources/views")
// used for both server-side rendering and browser artifact generation.
func (e *Engine) SetRoot(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		e.mu.Lock()
		e.rootDir = ""
		e.cachedFileRevs = make(map[string]string)
		e.mu.Unlock()
		return nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.rootDir = abs
	e.cachedFileRevs = make(map[string]string)
	e.mu.Unlock()
	return nil
}

// Root returns the configured canonical filesystem view directory, or "" if unconfigured.
func (e *Engine) Root() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.rootDir
}

// SetDevReload controls whether file-backed views under Root() are re-read on every access
// (true for development hot-reload; false for production in-memory caching).
func (e *Engine) SetDevReload(enabled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if enabled {
		clear(e.cachedFileRevs)
		clear(e.cachedLayeredViews)
	}
	e.devReload = enabled
}

// DevReload reports whether development view source reloading is active.
func (e *Engine) DevReload() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.devReload
}

// MarkServerOnly marks or unmarks a logical view (page, layout, partial, or component) as server-only.
func (e *Engine) MarkServerOnly(viewName string, serverOnly bool) {
	norm := NormalizeLogicalViewName(viewName)
	e.mu.Lock()
	defer e.mu.Unlock()
	if serverOnly {
		e.serverOnlyViews[norm] = true
		e.serverOnlyViews[viewName] = true
	} else {
		delete(e.serverOnlyViews, norm)
		delete(e.serverOnlyViews, viewName)
	}
}

// IsServerOnly reports whether a logical view is marked server-only explicitly or by private/server-only naming convention.
func (e *Engine) IsServerOnly(viewName string) bool {
	so, _ := e.serverOnlyReason(viewName)
	return so
}

func (e *Engine) serverOnlyReason(viewName string) (bool, string) {
	norm := NormalizeLogicalViewName(viewName)
	e.mu.RLock()
	explicit := e.serverOnlyViews[norm] || e.serverOnlyViews[viewName]
	e.mu.RUnlock()
	if explicit {
		return true, fmt.Sprintf("view %q is explicitly marked server-only", norm)
	}
	if autoSO, reason := isAutomaticServerOnlyViewName(viewName); autoSO {
		return true, reason
	}
	if autoSO, reason := isAutomaticServerOnlyViewName(norm); autoSO {
		return true, reason
	}
	return false, ""
}

// SetAllowedHydrationKeys configures an explicit allowlist of public state keys for a logical view.
func (e *Engine) SetAllowedHydrationKeys(viewName string, keys []string) {
	norm := NormalizeLogicalViewName(viewName)
	cp := append([]string(nil), keys...)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.allowedHydrationKeys[norm] = cp
	e.allowedHydrationKeys[viewName] = cp
}

// AllowedHydrationKeys returns any configured hydration key allowlist for a logical view.
func (e *Engine) AllowedHydrationKeys(viewName string) []string {
	norm := NormalizeLogicalViewName(viewName)
	e.mu.RLock()
	defer e.mu.RUnlock()
	if ks, ok := e.allowedHydrationKeys[norm]; ok {
		return append([]string(nil), ks...)
	}
	if ks, ok := e.allowedHydrationKeys[viewName]; ok {
		return append([]string(nil), ks...)
	}
	return nil
}

func (e *Engine) lookupCachedDiskViewLocked(key string) (string, bool) {
	if src, okP := e.bladePages[key]; okP {
		return src, true
	}
	if src, okC := e.components[key]; okC {
		return src, true
	}
	compTrim := strings.TrimPrefix(strings.TrimPrefix(key, "x-"), "components/")
	if src, okC := e.components["components/"+compTrim]; okC {
		return src, true
	}
	if src, okPt := e.partials[key]; okPt {
		return src, true
	}
	if src, okPt := e.partials["partials/"+key]; okPt {
		return src, true
	}
	if src, okL := e.layouts[key]; okL {
		return src, true
	}
	if src, okL := e.layouts["layouts/"+key]; okL {
		return src, true
	}
	return "", false
}

func (e *Engine) resolveCanonicalViewSource(name string) (string, bool, error) {
	return e.resolveCanonicalViewSourceWithOpts(name, nil)
}

func (e *Engine) resolveCanonicalViewSourceWithOpts(name string, opts *RenderOptions) (string, bool, error) {
	name = resolveDynamicThemeAlias(name, opts)
	if err := ValidateLogicalViewName(name); err != nil {
		return "", false, err
	}
	hasOptSources := opts != nil && len(opts.Sources) > 0
	e.mu.RLock()
	hasLayered := hasOptSources || len(e.viewSources) > 0
	rootDir := e.rootDir
	devReload := e.devReload
	if !hasLayered && rootDir == "" {
		e.mu.RUnlock()
		return "", false, nil
	}
	if !hasLayered && !devReload && strings.IndexByte(name, ':') == -1 {
		if cached, ok := e.cachedFileRevs[name]; ok && cached != "" {
			if cached == "__MISS__" {
				e.mu.RUnlock()
				return "", false, nil
			}
			if src, found := e.lookupCachedDiskViewLocked(name); found {
				e.mu.RUnlock()
				return src, true, nil
			}
		}
	}
	e.mu.RUnlock()

	if hasLayered {
		if layeredSrc, foundLayered, layeredErr := e.resolveFromViewSourcesWithOpts(name, opts); layeredErr != nil || foundLayered {
			return layeredSrc, foundLayered, layeredErr
		}
	}
	ns, targetName, hasNS := splitViewNamespace(name)
	if hasNS && !strings.EqualFold(ns, "app") {
		return "", false, nil
	}
	if hasNS {
		name = targetName
	}
	if rootDir == "" {
		return "", false, nil
	}
	norm := NormalizeLogicalViewName(name)
	if !devReload && !hasOptSources {
		e.mu.RLock()
		if cached, ok := e.cachedFileRevs[norm]; ok && cached != "" {
			if cached == "__MISS__" {
				e.mu.RUnlock()
				return "", false, nil
			}
			if src, found := e.lookupCachedDiskViewLocked(norm); found {
				e.mu.RUnlock()
				return src, true, nil
			}
		}
		e.mu.RUnlock()
	}
	compTrim := strings.TrimPrefix(strings.TrimPrefix(norm, "x-"), "components/")
	prefixes := buildLayeredCandidatePrefixes(norm)
	exts := canonicalViewExtensions

	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		realRoot = rootDir
	}

	cacheAndReturn := func(pref string, rawBytes []byte, fullPath string) (string, bool, error) {
		src := StripThemeStyleBlocks(wrapMarkdownViewSource(fullPath, string(rawBytes)))
		sum := sha256.Sum256(rawBytes)
		hashHex := hex.EncodeToString(sum[:])

		e.mu.Lock()
		e.cachedFileRevs[norm] = hashHex
		e.cachedFileRevs[pref] = hashHex
		if strings.HasPrefix(pref, "layouts/") {
			e.layouts[pref] = src
		} else if strings.HasPrefix(pref, "partials/") || strings.HasPrefix(pref, "parts/") {
			e.partials[pref] = src
		} else if strings.HasPrefix(pref, "components/") {
			e.components[compTrim] = src
			e.components[pref] = src
		} else {
			e.bladePages[pref] = src
			e.isBladePage[pref] = true
		}
		e.mu.Unlock()
		return src, true, nil
	}

	for _, pref := range prefixes {
		for _, ext := range exts {
			relPath := filepath.FromSlash(pref + ext)
			fullPath := filepath.Join(rootDir, relPath)
			cleanFull := filepath.Clean(fullPath)
			if !strings.HasPrefix(cleanFull, filepath.Clean(rootDir)+string(filepath.Separator)) {
				return "", false, &ViewDiagnosticError{
					Code:    DiagPathTraversal,
					View:    name,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("resolved path escapes view root: %q", name),
					Cause:   ErrInvalidViewName,
				}
			}
			info, statErr := os.Stat(cleanFull)
			if statErr != nil || info.IsDir() {
				continue
			}
			if evalPath, symErr := filepath.EvalSymlinks(cleanFull); symErr == nil {
				if !strings.HasPrefix(filepath.Clean(evalPath), filepath.Clean(realRoot)+string(filepath.Separator)) {
					return "", false, &ViewDiagnosticError{
						Code:    DiagPathTraversal,
						View:    name,
						Line:    1,
						Column:  1,
						Message: fmt.Sprintf("symlink escapes canonical view root: %q", name),
						Cause:   ErrInvalidViewName,
					}
				}
			}
			rawBytes, readErr := os.ReadFile(cleanFull)
			if readErr != nil {
				return "", false, readErr
			}
			return cacheAndReturn(pref, rawBytes, cleanFull)
		}
	}

	if slugFull, slugPref, slugBytes, slugOK := resolveThemeSlugInDiskRoot(rootDir, realRoot, norm); slugOK {
		return cacheAndReturn(slugPref, slugBytes, slugFull)
	}

	if !devReload && !hasOptSources {
		e.mu.Lock()
		if !e.devReload && e.rootDir == rootDir {
			if _, exists := e.cachedFileRevs[norm]; !exists {
				e.cachedFileRevs[norm] = "__MISS__"
			}
		}
		e.mu.Unlock()
	}

	return "", false, nil
}

// serverOnlyDirectives defines the directives that execute exclusively on the Go server.
var serverOnlyDirectives = map[string]bool{
	"php":              true,
	"do":               true,
	"live":             true,
	"livewire":         true,
	"liveQuery":        true,
	"livewireQuery":    true,
	"presence":         true,
	"livePresence":     true,
	"crdt":             true,
	"liveCrdt":         true,
	"liveScripts":      true,
	"rawgoLiveScripts": true,
}

func computeLineCol(input string, offset int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(input) {
		offset = len(input)
	}
	line := 1
	col := 1
	for i := 0; i < offset; i++ {
		if input[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// ValidateBladeTemplate validates a Blade template's lexical delimiters, block directive pairing,
// expression syntax, and (when target == "browser") server-only directive boundaries.
func ValidateBladeTemplate(logicalView, src, target string) error {
	if strings.TrimSpace(logicalView) == "" {
		logicalView = "inline"
	}

	src = StripThemeStyleBlocks(src)
	// Mask fenced/inline Markdown code spans inside @markdown...@endmarkdown and <x-markdown>...</x-markdown>
	// with same-length space/newline padding so literal {{ ... }} and @directives inside code blocks are ignored
	// while preserving exact 1-based line and column offsets.
	masked := maskMarkdownRegionsPreservingLines(src)

	// 1. Check balanced comments, raw interpolations, and escaped interpolations outside @verbatim/@docscode/@php
	i := 0
	for i < len(masked) {
		if strings.HasPrefix(masked[i:], "@verbatim") {
			endIdx := strings.Index(masked[i+9:], "@endverbatim")
			if endIdx == -1 {
				line, col := computeLineCol(src, i)
				return &ViewDiagnosticError{
					Code:      DiagUnclosedDirective,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: "verbatim",
					Message:   "unclosed @verbatim block (missing @endverbatim)",
				}
			}
			i += 9 + endIdx + len("@endverbatim")
			continue
		}
		if strings.HasPrefix(masked[i:], "@docscode") {
			endIdx := strings.Index(masked[i+9:], "@enddocscode")
			if endIdx == -1 {
				line, col := computeLineCol(src, i)
				return &ViewDiagnosticError{
					Code:      DiagUnclosedDirective,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: "docscode",
					Message:   "unclosed @docscode block (missing @enddocscode)",
				}
			}
			i += 9 + endIdx + len("@enddocscode")
			continue
		}
		if strings.HasPrefix(masked[i:], "@php") && (i+4 == len(masked) || !isDirectiveIdentChar(masked[i+4])) {
			ws := i + 4
			for ws < len(masked) && (masked[ws] == ' ' || masked[ws] == '\t') {
				ws++
			}
			if ws >= len(masked) || masked[ws] != '(' {
				endIdx := strings.Index(masked[i+4:], "@endphp")
				if endIdx != -1 {
					i += 4 + endIdx + len("@endphp")
					continue
				}
			}
		}
		if strings.HasPrefix(masked[i:], "{{--") {
			endIdx := strings.Index(masked[i+4:], "--}}")
			if endIdx == -1 {
				line, col := computeLineCol(src, i)
				return &ViewDiagnosticError{
					Code:    DiagUnclosedExpression,
					View:    logicalView,
					Line:    line,
					Column:  col,
					Message: "unclosed Blade comment '{{--' (missing '--}}')",
				}
			}
			i += 4 + endIdx + 4
			continue
		}
		if strings.HasPrefix(masked[i:], "@{{") || strings.HasPrefix(masked[i:], "@@") {
			i += 2
			continue
		}
		if strings.HasPrefix(masked[i:], "{!!") {
			endIdx := findClosingDelimiterOutsideQuotes(masked, i+3, "!!}")
			if endIdx == -1 {
				line, col := computeLineCol(src, i)
				return &ViewDiagnosticError{
					Code:    DiagUnclosedExpression,
					View:    logicalView,
					Line:    line,
					Column:  col,
					Message: "unclosed raw interpolation '{!!' (missing '!!}')",
				}
			}
			rawExpr := masked[i+3 : endIdx]
			if err := validateBladeExpressionSyntax(logicalView, "", rawExpr, src, i+3); err != nil {
				return err
			}
			i = endIdx + 3
			continue
		}
		if strings.HasPrefix(masked[i:], "{{") {
			endIdx := findClosingDelimiterOutsideQuotes(masked, i+2, "}}")
			if endIdx == -1 {
				line, col := computeLineCol(src, i)
				return &ViewDiagnosticError{
					Code:    DiagUnclosedExpression,
					View:    logicalView,
					Line:    line,
					Column:  col,
					Message: "unclosed interpolation '{{' (missing '}}')",
				}
			}
			rawExpr := masked[i+2 : endIdx]
			if err := validateBladeExpressionSyntax(logicalView, "", rawExpr, src, i+2); err != nil {
				return err
			}
			i = endIdx + 2
			continue
		}
		i++
	}

	// 2. Check directive pairing and target boundaries
	type openBlock struct {
		name   string
		line   int
		column int
	}
	var stack []openBlock
	closingMap := map[string]string{
		"endif":             "if",
		"endunless":         "unless",
		"endisset":          "isset",
		"endempty":          "empty",
		"endswitch":         "switch",
		"endforeach":        "foreach",
		"endforelse":        "forelse",
		"endfor":            "for",
		"endwhile":          "while",
		"endsection":        "section",
		"show":              "section",
		"endhasSection":     "hasSection",
		"endsectionMissing": "sectionMissing",
		"endauth":           "auth",
		"endguest":          "guest",
		"enderror":          "error",
		"endpush":           "push",
		"endPushOnce":       "pushOnce",
		"endpushonce":       "pushOnce",
		"endprepend":        "prepend",
		"endonce":           "once",
		"endverbatim":       "verbatim",
		"endphp":            "php",
		"enddocscode":       "docscode",
		"endisland":         "island",
		"endfragment":       "fragment",
		"endpersist":        "persist",
		"endmacro":          "macro",
		"endcomponent":      "component",
		"endslot":           "slot",
		"endhasslot":        "hasslot",
		"endunlessslot":     "unlessslot",
		"endhasanyslot":     "hasanyslot",
		"endmarkdown":       "markdown",
	}
	openingMatchers := map[string]bool{
		"if":             true,
		"unless":         true,
		"isset":          true,
		"switch":         true,
		"foreach":        true,
		"forelse":        true,
		"for":            true,
		"while":          true,
		"hasSection":     true,
		"sectionMissing": true,
		"auth":           true,
		"guest":          true,
		"error":          true,
		"push":           true,
		"pushOnce":       true,
		"prepend":        true,
		"once":           true,
		"verbatim":       true,
		"docscode":       true,
		"fragment":       true,
		"persist":        true,
		"macro":          true,
		"component":      true,
		"slot":           true,
		"hasslot":        true,
		"slotexists":     true,
		"unlessslot":     true,
		"hasanyslot":     true,
	}

	// Scan directives with source offsets
	cursor := 0
	for cursor < len(masked) {
		if strings.HasPrefix(masked[cursor:], "{{--") {
			end := strings.Index(masked[cursor+4:], "--}}")
			if end == -1 {
				break
			}
			cursor += 4 + end + 4
			continue
		}
		if strings.HasPrefix(masked[cursor:], "@verbatim") {
			end := strings.Index(masked[cursor+9:], "@endverbatim")
			if end == -1 {
				break
			}
			cursor += 9 + end + len("@endverbatim")
			continue
		}
		if strings.HasPrefix(masked[cursor:], "@docscode") {
			end := strings.Index(masked[cursor+9:], "@enddocscode")
			if end == -1 {
				break
			}
			cursor += 9 + end + len("@enddocscode")
			continue
		}
		if strings.EqualFold(target, "browser") && strings.HasPrefix(masked[cursor:], "<x-live") {
			after := cursor + len("<x-live")
			if after < len(masked) && (isSpaceByte(masked[after]) || masked[after] == '>' || masked[after] == '/') {
				line, col := computeLineCol(src, cursor)
				return &ViewDiagnosticError{
					Code:      DiagServerOnlyDirective,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: "live",
					Message:   "component <x-live> is server-owned and cannot be evaluated in browser target",
					Cause:     ErrServerOnlyView,
				}
			}
		}
		if strings.HasPrefix(masked[cursor:], "@@") || strings.HasPrefix(masked[cursor:], "@{{") {
			cursor += 2
			continue
		}
		if masked[cursor] != '@' {
			cursor++
			continue
		}
		// Check email/word @ (e.g. alice@ops.rawgo.local)
		if cursor > 0 {
			prev := masked[cursor-1]
			isPrevWord := (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '.' || prev == '-'
			if isPrevWord {
				domIdx := cursor + 1
				for domIdx < len(masked) && isDirectiveIdentChar(masked[domIdx]) {
					domIdx++
				}
				if domIdx > cursor+1 && domIdx+1 < len(masked) && masked[domIdx] == '.' && isDirectiveIdentChar(masked[domIdx+1]) && !strings.HasPrefix(masked[domIdx:], ".fallback") {
					cursor++
					continue
				}
			}
		}
		dirOffset := cursor
		line, col := computeLineCol(src, dirOffset)
		cursor++
		nameStart := cursor
		for cursor < len(masked) && isDirectiveIdentChar(masked[cursor]) {
			cursor++
		}
		name := masked[nameStart:cursor]
		if name == "" {
			continue
		}
		if cursor < len(masked) && (masked[cursor] == '=' || (masked[cursor] == '.' && !strings.HasPrefix(masked[cursor:], ".fallback"))) {
			continue
		}
		switch strings.ToLower(name) {
		case "media", "supports", "container", "keyframes", "layer", "font-face", "charset", "property", "scope", "starting-style", "view-transition", "page", "counter-style", "font-palette-values":
			continue
		}

		ws := cursor
		for ws < len(masked) && (masked[ws] == ' ' || masked[ws] == '\t') {
			ws++
		}
		hasArgs := false
		rawInner := ""
		args := ""
		if ws < len(masked) && masked[ws] == '(' {
			// Verify balanced parens
			inner, endPos := readBalancedParensChecked(masked, ws)
			if endPos == -1 {
				return &ViewDiagnosticError{
					Code:      DiagMalformedExpression,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: name,
					Message:   fmt.Sprintf("unclosed '(' in @%s directive arguments", name),
				}
			}
			rawInner = inner
			args = strings.TrimSpace(inner)
			hasArgs = true
			cursor = endPos
		}

		// Target boundary check for browser rendering
		if strings.EqualFold(target, "browser") && serverOnlyDirectives[name] {
			return &ViewDiagnosticError{
				Code:      DiagServerOnlyDirective,
				View:      logicalView,
				Line:      line,
				Column:    col,
				Directive: name,
				Message:   fmt.Sprintf("directive @%s is server-owned and cannot be evaluated in browser target", name),
				Cause:     ErrServerOnlyView,
			}
		}

		if hasArgs {
			if err := validateBladeDirectiveArgs(logicalView, name, rawInner, src, ws+1); err != nil {
				return err
			}
		}

		if name == "php" && !hasArgs {
			end := strings.Index(masked[cursor:], "@endphp")
			if end == -1 {
				return &ViewDiagnosticError{
					Code:      DiagUnclosedDirective,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: "php",
					Message:   "unclosed @php block (missing @endphp)",
				}
			}
			cursor += end + len("@endphp")
			continue
		}

		if name == "markdown" {
			if !hasArgs || hasMatchingMarkdownEndDirective(masked, cursor) {
				stack = append(stack, openBlock{name: "markdown", line: line, column: col})
			}
			continue
		}

		if name == "island" {
			if strings.HasPrefix(masked[cursor:], ".fallback") {
				fbWs := cursor + len(".fallback")
				for fbWs < len(masked) && (masked[fbWs] == ' ' || masked[fbWs] == '\t') {
					fbWs++
				}
				if fbWs < len(masked) && masked[fbWs] == '(' {
					_, endPos := readBalancedParens(masked, fbWs)
					cursor = endPos
				}
				continue
			}
			stack = append(stack, openBlock{name: "island", line: line, column: col})
			continue
		}

		if name == "section" {
			parts := splitTopLevelCSV(args)
			if len(parts) < 2 {
				stack = append(stack, openBlock{name: "section", line: line, column: col})
			}
			continue
		}

		if name == "empty" {
			if !hasArgs && len(stack) > 0 && stack[len(stack)-1].name == "forelse" {
				// Branch inside @forelse
				continue
			}
			if hasArgs {
				stack = append(stack, openBlock{name: "empty", line: line, column: col})
			}
			continue
		}

		if openingMatchers[name] {
			normOpen := name
			if normOpen == "slotexists" {
				normOpen = "hasslot"
			}
			stack = append(stack, openBlock{name: normOpen, line: line, column: col})
			continue
		}

		if expectedOpen, isClose := closingMap[name]; isClose {
			if len(stack) == 0 {
				return &ViewDiagnosticError{
					Code:      DiagUnexpectedClosingDirective,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: name,
					Message:   fmt.Sprintf("unexpected closing directive @%s with no matching opening @%s", name, expectedOpen),
				}
			}
			top := stack[len(stack)-1]
			if !strings.EqualFold(top.name, expectedOpen) {
				return &ViewDiagnosticError{
					Code:      DiagUnexpectedClosingDirective,
					View:      logicalView,
					Line:      line,
					Column:    col,
					Directive: name,
					Message:   fmt.Sprintf("closing directive @%s does not match open @%s at line %d:%d", name, top.name, top.line, top.column),
				}
			}
			stack = stack[:len(stack)-1]
		}
	}

	if len(stack) > 0 {
		unclosed := stack[len(stack)-1]
		return &ViewDiagnosticError{
			Code:      DiagUnclosedDirective,
			View:      logicalView,
			Line:      unclosed.line,
			Column:    unclosed.column,
			Directive: unclosed.name,
			Message:   fmt.Sprintf("unclosed block directive @%s", unclosed.name),
		}
	}

	return nil
}

func readBalancedParensChecked(input string, pos int) (string, int) {
	depth := 0
	var quote byte
	esc := false
	for i := pos; i < len(input); i++ {
		ch := input[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				return input[pos+1 : i], i + 1
			}
		}
	}
	return "", -1
}

type offsetSlice struct {
	text   string
	offset int
}

func splitTopLevelDelimWithOffsets(raw string, delim byte) []offsetSlice {
	var out []offsetSlice
	start := 0
	pDepth, bDepth, cDepth := 0, 0, 0
	var quote byte
	esc := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'', '`':
			quote = ch
		case '(':
			pDepth++
		case ')':
			if pDepth > 0 {
				pDepth--
			}
		case '[':
			bDepth++
		case ']':
			if bDepth > 0 {
				bDepth--
			}
		case '{':
			cDepth++
		case '}':
			if cDepth > 0 {
				cDepth--
			}
		default:
			if ch == delim && pDepth == 0 && bDepth == 0 && cDepth == 0 {
				out = append(out, offsetSlice{text: raw[start:i], offset: start})
				start = i + 1
			}
		}
	}
	out = append(out, offsetSlice{text: raw[start:], offset: start})
	return out
}

func findTopLevelAsKeyword(raw string) int {
	pDepth, bDepth, cDepth := 0, 0, 0
	var quote byte
	esc := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'', '`':
			quote = ch
		case '(':
			pDepth++
		case ')':
			if pDepth > 0 {
				pDepth--
			}
		case '[':
			bDepth++
		case ']':
			if bDepth > 0 {
				bDepth--
			}
		case '{':
			cDepth++
		case '}':
			if cDepth > 0 {
				cDepth--
			}
		default:
			if pDepth == 0 && bDepth == 0 && cDepth == 0 && i > 0 && isSpaceByte(raw[i]) && i+4 <= len(raw) {
				if strings.EqualFold(raw[i+1:i+3], "as") && isSpaceByte(raw[i+3]) {
					return i
				}
			}
		}
	}
	return -1
}

func validateBladeDirectiveArgs(logicalView, directive, rawInner, fullSrc string, baseOffset int) error {
	trimmed := strings.TrimSpace(rawInner)
	switch directive {
	case "macro":
		return nil
	case "php", "do":
		if trimmed == "" {
			return nil
		}
		for _, stmt := range splitTopLevelDelimWithOffsets(rawInner, ';') {
			if strings.TrimSpace(stmt.text) == "" {
				continue
			}
			if err := validateBladeStatementSyntax(logicalView, directive, stmt.text, fullSrc, baseOffset+stmt.offset); err != nil {
				return err
			}
		}
		return nil
	case "for":
		clauses := splitTopLevelDelimWithOffsets(rawInner, ';')
		if len(clauses) != 3 {
			line, col := computeLineCol(fullSrc, baseOffset)
			return &ViewDiagnosticError{
				Code:      DiagMalformedExpression,
				View:      logicalView,
				Line:      line,
				Column:    col,
				Directive: directive,
				Message:   "@for requires 3 semicolon-separated clauses: init; condition; step",
			}
		}
		if strings.TrimSpace(clauses[0].text) != "" {
			if err := validateBladeStatementSyntax(logicalView, directive, clauses[0].text, fullSrc, baseOffset+clauses[0].offset); err != nil {
				return err
			}
		}
		if strings.TrimSpace(clauses[1].text) != "" {
			if err := validateBladeExpressionSyntax(logicalView, directive, clauses[1].text, fullSrc, baseOffset+clauses[1].offset); err != nil {
				return err
			}
		}
		if strings.TrimSpace(clauses[2].text) != "" {
			if err := validateBladeStatementSyntax(logicalView, directive, clauses[2].text, fullSrc, baseOffset+clauses[2].offset); err != nil {
				return err
			}
		}
		return nil
	case "foreach", "forelse":
		asIdx := findTopLevelAsKeyword(rawInner)
		if asIdx == -1 {
			line, col := computeLineCol(fullSrc, baseOffset)
			return &ViewDiagnosticError{
				Code:      DiagMalformedExpression,
				View:      logicalView,
				Line:      line,
				Column:    col,
				Directive: directive,
				Message:   fmt.Sprintf("@%s requires 'collection as $item' syntax", directive),
			}
		}
		collRaw := rawInner[:asIdx]
		if err := validateBladeExpressionSyntax(logicalView, directive, collRaw, fullSrc, baseOffset); err != nil {
			return err
		}
		rhs := strings.TrimSpace(rawInner[asIdx+4:])
		if rhs == "" {
			line, col := computeLineCol(fullSrc, baseOffset+asIdx+4)
			return &ViewDiagnosticError{
				Code:      DiagMalformedExpression,
				View:      logicalView,
				Line:      line,
				Column:    col,
				Directive: directive,
				Message:   fmt.Sprintf("@%s missing loop variable after 'as'", directive),
			}
		}
		return nil
	case "if", "elseif", "unless", "isset", "switch", "case", "while":
		return validateBladeExpressionSyntax(logicalView, directive, rawInner, fullSrc, baseOffset)
	}

	if trimmed == "" {
		return nil
	}
	parts := splitTopLevelDelimWithOffsets(rawInner, ',')
	for _, p := range parts {
		if strings.TrimSpace(p.text) == "" {
			continue
		}
		if err := validateBladeExpressionSyntax(logicalView, directive, p.text, fullSrc, baseOffset+p.offset); err != nil {
			return err
		}
	}
	return nil
}

func leadingWhitespaceLen(s string) int {
	i := 0
	for i < len(s) && isSpaceByte(s[i]) {
		i++
	}
	return i
}

func validateBladeStatementSyntax(logicalView, directive, rawExpr, fullSrc string, exprOffset int) error {
	lead := leadingWhitespaceLen(rawExpr)
	trimmed := strings.TrimSpace(rawExpr)
	if trimmed == "" {
		return nil
	}
	if _, err := ParseBladeStatement(trimmed); err != nil {
		errOff := exprOffset + lead
		var synErr *BladeExprSyntaxError
		if errors.As(err, &synErr) {
			errOff += synErr.Offset
		}
		line, col := computeLineCol(fullSrc, errOff)
		return &ViewDiagnosticError{
			Code:      DiagMalformedExpression,
			View:      logicalView,
			Line:      line,
			Column:    col,
			Directive: directive,
			Message:   err.Error(),
			Cause:     err,
		}
	}
	return nil
}

func validateBladeExpressionSyntax(logicalView, directive, rawExpr, fullSrc string, exprOffset int) error {
	lead := leadingWhitespaceLen(rawExpr)
	trimmed := strings.TrimSpace(rawExpr)
	if trimmed == "" {
		line, col := computeLineCol(fullSrc, exprOffset)
		return &ViewDiagnosticError{
			Code:      DiagMalformedExpression,
			View:      logicalView,
			Line:      line,
			Column:    col,
			Directive: directive,
			Message:   "empty Blade expression",
		}
	}
	if _, err := ParseBladeExpression(trimmed); err != nil {
		errOff := exprOffset + lead
		var synErr *BladeExprSyntaxError
		if errors.As(err, &synErr) {
			errOff += synErr.Offset
		}
		line, col := computeLineCol(fullSrc, errOff)
		return &ViewDiagnosticError{
			Code:      DiagMalformedExpression,
			View:      logicalView,
			Line:      line,
			Column:    col,
			Directive: directive,
			Message:   err.Error(),
			Cause:     err,
		}
	}
	return nil
}

// RenderBladeStringStrict validates the template against the versioned contract for target ("server" or "browser")
// and evaluates it using the Engine.
func (e *Engine) RenderBladeStringStrict(logicalView, src string, data any, target string) (string, error) {
	if err := ValidateBladeTemplate(logicalView, src, target); err != nil {
		return "", err
	}
	return e.RenderBladeString(src, data)
}

// BrowserViewArtifact represents a browser-safe, revision-locked view bundle derived from
// the canonical server view source tree.
type BrowserViewArtifact struct {
	ContractVersion string            `json:"contractVersion"`
	View            string            `json:"view"`
	Revision        string            `json:"revision"`
	Layout          string            `json:"layout,omitempty"`
	LayoutTemplate  string            `json:"layoutTemplate,omitempty"`
	Template        string            `json:"template"`
	Partials        map[string]string `json:"partials,omitempty"`
	Components      map[string]string `json:"components,omitempty"`
	State           map[string]any    `json:"state,omitempty"`
	StateSHA256     string            `json:"stateSha256,omitempty"`
	RedactedKeys    []string          `json:"redactedKeys,omitempty"`
}

var (
	extendsRefRe   = regexp.MustCompile(`@extends\s*\(\s*['"]([^'"]+)['"]\s*\)`)
	includeRefRe   = regexp.MustCompile(`@(?:include|includeIf|includeWhen|includeUnless|each)\s*\(\s*(?:[^,)]+,\s*)?['"]([^'"]+)['"]`)
	componentTagRe = regexp.MustCompile(`<x-([a-zA-Z0-9_.:-]+)`)
	componentDirRe = regexp.MustCompile(`@component\s*\(\s*['"]([^'"]+)['"]`)
)

func stripVerbatimAndCommentsForRefScan(src string) string {
	masked := maskMarkdownRegionsPreservingLines(src)
	var b strings.Builder
	b.Grow(len(masked))
	i := 0
	for i < len(masked) {
		if strings.HasPrefix(masked[i:], "{{--") {
			end := strings.Index(masked[i+4:], "--}}")
			if end == -1 {
				break
			}
			i += 4 + end + 4
			continue
		}
		if strings.HasPrefix(masked[i:], "@verbatim") {
			end := strings.Index(masked[i+9:], "@endverbatim")
			if end == -1 {
				break
			}
			i += 9 + end + len("@endverbatim")
			continue
		}
		if strings.HasPrefix(masked[i:], "@docscode") {
			end := strings.Index(masked[i+9:], "@enddocscode")
			if end == -1 {
				break
			}
			i += 9 + end + len("@enddocscode")
			continue
		}
		b.WriteByte(masked[i])
		i++
	}
	return b.String()
}

func isBuiltinInlineBladeComponent(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "slot", "markdown", "live", "dynamic-component":
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "slot:")
}

func extractTemplateReferences(src string) (layouts []string, partials []string, components []string) {
	scannable := stripVerbatimAndCommentsForRefScan(src)
	for _, m := range extendsRefRe.FindAllStringSubmatch(scannable, -1) {
		if len(m) > 1 && m[1] != "" {
			layouts = append(layouts, NormalizeLogicalViewName(m[1]))
		}
	}
	for _, m := range includeRefRe.FindAllStringSubmatch(scannable, -1) {
		if len(m) > 1 && m[1] != "" {
			partials = append(partials, NormalizeLogicalViewName(m[1]))
		}
	}
	for _, m := range componentTagRe.FindAllStringSubmatch(scannable, -1) {
		if len(m) > 1 && m[1] != "" && !isBuiltinInlineBladeComponent(m[1]) {
			components = append(components, NormalizeLogicalViewName(m[1]))
		}
	}
	for _, m := range componentDirRe.FindAllStringSubmatch(scannable, -1) {
		if len(m) > 1 && m[1] != "" && !isBuiltinInlineBladeComponent(m[1]) {
			components = append(components, NormalizeLogicalViewName(m[1]))
		}
	}
	return layouts, partials, components
}

// ViewRevision computes a deterministic composite SHA-256 revision across a view and all of its
// transitive layouts, partials, and components.
func (e *Engine) ViewRevision(viewName string) (string, error) {
	if err := ValidateLogicalViewName(viewName); err != nil {
		return "", err
	}
	src, ok := e.lookupBladeView(viewName)
	if !ok {
		return "", &ViewDiagnosticError{
			Code:    DiagViewNotFound,
			View:    viewName,
			Line:    1,
			Column:  1,
			Message: fmt.Sprintf("view %q not found", viewName),
			Cause:   ErrTemplateNotFound,
		}
	}
	visited := make(map[string]string)
	var walk func(logical, content string)
	walk = func(logical, content string) {
		norm := NormalizeLogicalViewName(logical)
		if _, seen := visited[norm]; seen {
			return
		}
		visited[norm] = content
		lRefs, pRefs, cRefs := extractTemplateReferences(content)
		for _, ref := range append(append(lRefs, pRefs...), cRefs...) {
			if depSrc, depOK := e.lookupBladeView(ref); depOK {
				walk(ref, depSrc)
			}
		}
	}
	walk(viewName, src)

	keys := make([]string, 0, len(visited))
	for k := range visited {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	h := sha256.New()
	_, _ = h.Write([]byte("contract:" + ViewContractVersion + "\n"))
	for _, k := range keys {
		_, _ = h.Write([]byte("view:" + k + "\n"))
		_, _ = h.Write([]byte(visited[k]))
		_, _ = h.Write([]byte("\n---\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var sensitiveStateKeyPatterns = []string{
	"password",
	"secret",
	"token",
	"private",
	"hash",
	"credential",
	"totp",
	"ssn",
	"api_key",
	"apikey",
	"signing_key",
	"master_key",
	"session_id",
	"cookie",
	"authorization",
}

func isSensitiveHydrationKey(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return true
	}
	if trimmed == "__proto__" || trimmed == "constructor" || trimmed == "prototype" {
		return true
	}
	if strings.HasPrefix(trimmed, "_") || strings.HasPrefix(strings.ToLower(trimmed), "internal_") {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, pat := range sensitiveStateKeyPatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// FilterBrowserHydrationState sanitizes a view state payload for browser delivery,
// stripping private, unexported, or secret-bearing keys across top-level and nested values,
// encoding unsafe 64-bit integers and PortableMoney values into lossless $rawgo_type envelopes,
// and enforcing any explicit key allowlist.
func FilterBrowserHydrationState(state any, allowedKeys []string) (map[string]any, []string) {
	allowMap := make(map[string]bool, len(allowedKeys))
	for _, k := range allowedKeys {
		allowMap[k] = true
	}
	var redacted []string
	rawMap := toExportedMap(state)
	out := make(map[string]any)

	keys := make([]string, 0, len(rawMap))
	for k := range rawMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		if len(allowMap) > 0 && !allowMap[k] {
			redacted = append(redacted, k)
			continue
		}
		if isSensitiveHydrationKey(k) {
			redacted = append(redacted, k)
			continue
		}
		sanitizedVal, childRedacted := sanitizeHydrationValue(rawMap[k], k)
		redacted = append(redacted, childRedacted...)
		out[k] = sanitizedVal
	}
	return out, redacted
}

func sanitizeHydrationValue(val any, pathPrefix string) (any, []string) {
	if val == nil {
		return nil, nil
	}
	switch v := val.(type) {
	case string, bool, float32, float64, int8, int16, int32, uint8, uint16, uint32:
		return v, nil
	case int, int64, uint, uint64, json.Number, PortableMoney, *PortableMoney:
		return PreparePortableHydrationValue(v), nil
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		rv = rv.Elem()
	}
	if pm, ok := rv.Interface().(PortableMoney); ok {
		return PreparePortableHydrationValue(pm), nil
	}
	switch rv.Kind() {
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return nil, []string{pathPrefix}
	case reflect.Slice, reflect.Array:
		out := make([]any, 0, rv.Len())
		var redacted []string
		for i := 0; i < rv.Len(); i++ {
			elem, r := sanitizeHydrationValue(rv.Index(i).Interface(), fmt.Sprintf("%s[%d]", pathPrefix, i))
			redacted = append(redacted, r...)
			out = append(out, elem)
		}
		return out, redacted
	case reflect.Map, reflect.Struct:
		mp := toExportedMap(rv.Interface())
		if rawType, ok := mp[rawgoTypeKey].(string); ok &&
			(rawType == rawgoTypeInt64 || rawType == rawgoTypeUint64 || rawType == rawgoTypeMoney) {
			return PreparePortableHydrationValue(mp), nil
		}
		keys := make([]string, 0, len(mp))
		for k := range mp {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(keys))
		var redacted []string
		for _, k := range keys {
			fullKey := k
			if pathPrefix != "" {
				fullKey = pathPrefix + "." + k
			}
			if isSensitiveHydrationKey(k) {
				redacted = append(redacted, fullKey)
				continue
			}
			cleanV, r := sanitizeHydrationValue(mp[k], fullKey)
			redacted = append(redacted, r...)
			out[k] = cleanV
		}
		return out, redacted
	default:
		return PreparePortableHydrationValue(val), nil
	}
}

func toExportedMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if mp, ok := v.(map[string]any); ok {
		return mp
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Map {
		out := make(map[string]any, rv.Len())
		for _, mk := range rv.MapKeys() {
			out[fmt.Sprint(mk.Interface())] = rv.MapIndex(mk).Interface()
		}
		return out
	}
	if rv.Kind() == reflect.Struct {
		rt := rv.Type()
		out := make(map[string]any, rv.NumField())
		for i := 0; i < rv.NumField(); i++ {
			sf := rt.Field(i)
			if !sf.IsExported() {
				continue
			}
			jsonTag := sf.Tag.Get("json")
			if jsonTag == "-" {
				continue
			}
			name := sf.Name
			if jsonTag != "" {
				parts := strings.Split(jsonTag, ",")
				if parts[0] != "" {
					name = parts[0]
				}
			}
			out[name] = rv.Field(i).Interface()
		}
		return out
	}
	return nil
}

// IsomorphicEligibilityReport summarizes whether a canonical view and its transitive dependency graph
// are eligible for browser compilation/hydration.
type IsomorphicEligibilityReport struct {
	View            string               `json:"view"`
	Eligible        bool                 `json:"eligible"`
	ServerOnly      bool                 `json:"serverOnly"`
	ShellOnlyLayout bool                 `json:"shellOnlyLayout,omitempty"`
	Reason          string               `json:"reason,omitempty"`
	Revision        string               `json:"revision,omitempty"`
	Layout          string               `json:"layout,omitempty"`
	Partials        []string             `json:"partials,omitempty"`
	Components      []string             `json:"components,omitempty"`
	Diagnostic      *ViewDiagnosticError `json:"diagnostic,omitempty"`
}

func isDocumentShellLayout(layoutRef, layoutSrc string) bool {
	norm := strings.ToLower(NormalizeLogicalViewName(layoutRef))
	if norm == "layouts/theme" || norm == "theme/layout" || strings.HasPrefix(norm, "layouts/themes/") || strings.HasPrefix(norm, "themes/") {
		return true
	}
	lowerSrc := strings.ToLower(layoutSrc)
	hasDocShell := strings.Contains(lowerSrc, "<!doctype") || strings.Contains(lowerSrc, "<html")
	hasOutlet := strings.Contains(layoutSrc, "@spaOutlet") || strings.Contains(layoutSrc, "@outlet") || strings.Contains(lowerSrc, "data-raw-spa-outlet") || strings.Contains(lowerSrc, "data-sdspa-outlet")
	return hasDocShell && hasOutlet
}

// InspectIsomorphicEligibility inspects a view and all transitive layouts, partials, and components
// against explicit MarkServerOnly flags, automatic private/server-only naming conventions,
// and serverOnlyDirectives.
func (e *Engine) InspectIsomorphicEligibility(viewName string) (*IsomorphicEligibilityReport, error) {
	if err := ValidateLogicalViewName(viewName); err != nil {
		return nil, err
	}
	normView := NormalizeLogicalViewName(viewName)
	if so, reason := e.serverOnlyReason(viewName); so {
		diag := &ViewDiagnosticError{
			Code:    DiagServerOnlyDirective,
			View:    normView,
			Line:    1,
			Column:  1,
			Message: reason,
			Cause:   ErrServerOnlyView,
		}
		return &IsomorphicEligibilityReport{
			View:       normView,
			Eligible:   false,
			ServerOnly: true,
			Reason:     reason,
			Diagnostic: diag,
		}, nil
	}

	rootSrc, ok := e.lookupBladeView(viewName)
	if !ok {
		return nil, &ViewDiagnosticError{
			Code:    DiagViewNotFound,
			View:    normView,
			Line:    1,
			Column:  1,
			Message: fmt.Sprintf("view %q not found", normView),
			Cause:   ErrTemplateNotFound,
		}
	}

	if err := ValidateBladeTemplate(normView, rootSrc, "browser"); err != nil {
		var diag *ViewDiagnosticError
		if errors.As(err, &diag) && diag.Code == DiagServerOnlyDirective {
			return &IsomorphicEligibilityReport{
				View:       normView,
				Eligible:   false,
				ServerOnly: true,
				Reason:     diag.Message,
				Diagnostic: diag,
			}, nil
		}
		return nil, err
	}

	partialSet := make(map[string]bool)
	compSet := make(map[string]bool)
	var layoutName string
	shellOnlyLayout := false
	visited := make(map[string]bool)

	var walkDeps func(curView, curSrc string) (*IsomorphicEligibilityReport, error)
	walkDeps = func(curView, curSrc string) (*IsomorphicEligibilityReport, error) {
		normCur := NormalizeLogicalViewName(curView)
		if visited[normCur] {
			return nil, nil
		}
		visited[normCur] = true

		lRefs, pRefs, cRefs := extractTemplateReferences(curSrc)
		for _, lRef := range lRefs {
			if so, reason := e.serverOnlyReason(lRef); so {
				diag := &ViewDiagnosticError{
					Code:    DiagServerOnlyDirective,
					View:    lRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive layout %q referenced by %q is server-only (%s)", lRef, normCur, reason),
					Cause:   ErrServerOnlyView,
				}
				return &IsomorphicEligibilityReport{
					View:       normView,
					Eligible:   false,
					ServerOnly: true,
					Reason:     diag.Message,
					Diagnostic: diag,
				}, nil
			}
			if lSrc, lOK := e.lookupBladeView(lRef); lOK {
				if err := ValidateBladeTemplate(lRef, lSrc, "browser"); err != nil {
					var diag *ViewDiagnosticError
					if errors.As(err, &diag) && diag.Code == DiagServerOnlyDirective {
						// Outer document-shell layouts (e.g. layouts/themes/* or shells with @spaOutlet + @liveScripts)
						// render on the server while the page's @section('content') / partials / components remain
						// eligible for browser hydration inside the outlet.
						if isDocumentShellLayout(lRef, lSrc) && (diag.Directive == "liveScripts" || diag.Directive == "rawgoLiveScripts") {
							if sErr := ValidateBladeTemplate(lRef, lSrc, "server"); sErr != nil {
								return nil, sErr
							}
							shellOnlyLayout = true
							if layoutName == "" {
								layoutName = lRef
							}
							continue
						}
						return &IsomorphicEligibilityReport{
							View:       normView,
							Eligible:   false,
							ServerOnly: true,
							Reason:     diag.Message,
							Diagnostic: diag,
						}, nil
					}
					return nil, err
				}
				if layoutName == "" {
					layoutName = lRef
				}
				if rep, err := walkDeps(lRef, lSrc); rep != nil || err != nil {
					return rep, err
				}
			} else if NormalizeLogicalViewName(lRef) == "layouts/theme" || NormalizeLogicalViewName(lRef) == "theme/layout" {
				// Dynamic active-theme alias resolved at request time via RenderOptions.DynamicThemes
				shellOnlyLayout = true
				if layoutName == "" {
					layoutName = lRef
				}
			}
		}
		for _, pRef := range pRefs {
			if so, reason := e.serverOnlyReason(pRef); so {
				diag := &ViewDiagnosticError{
					Code:    DiagServerOnlyDirective,
					View:    pRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive partial %q referenced by %q is server-only (%s)", pRef, normCur, reason),
					Cause:   ErrServerOnlyView,
				}
				return &IsomorphicEligibilityReport{
					View:       normView,
					Eligible:   false,
					ServerOnly: true,
					Reason:     diag.Message,
					Diagnostic: diag,
				}, nil
			}
			pSrc, pOK := e.lookupBladeView(pRef)
			if !pOK {
				return nil, &ViewDiagnosticError{
					Code:    DiagViewNotFound,
					View:    pRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive partial %q referenced by %q not found", pRef, normCur),
					Cause:   ErrTemplateNotFound,
				}
			}
			if err := ValidateBladeTemplate(pRef, pSrc, "browser"); err != nil {
				var diag *ViewDiagnosticError
				if errors.As(err, &diag) && diag.Code == DiagServerOnlyDirective {
					return &IsomorphicEligibilityReport{
						View:       normView,
						Eligible:   false,
						ServerOnly: true,
						Reason:     diag.Message,
						Diagnostic: diag,
					}, nil
				}
				return nil, err
			}
			partialSet[pRef] = true
			if rep, err := walkDeps(pRef, pSrc); rep != nil || err != nil {
				return rep, err
			}
		}
		for _, cRef := range cRefs {
			if so, reason := e.serverOnlyReason(cRef); so {
				diag := &ViewDiagnosticError{
					Code:    DiagServerOnlyDirective,
					View:    cRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive component %q referenced by %q is server-only (%s)", cRef, normCur, reason),
					Cause:   ErrServerOnlyView,
				}
				return &IsomorphicEligibilityReport{
					View:       normView,
					Eligible:   false,
					ServerOnly: true,
					Reason:     diag.Message,
					Diagnostic: diag,
				}, nil
			}
			cSrc, cOK := e.lookupBladeView(cRef)
			if !cOK {
				return nil, &ViewDiagnosticError{
					Code:    DiagViewNotFound,
					View:    cRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive component %q referenced by %q not found", cRef, normCur),
					Cause:   ErrTemplateNotFound,
				}
			}
			if err := ValidateBladeTemplate(cRef, cSrc, "browser"); err != nil {
				var diag *ViewDiagnosticError
				if errors.As(err, &diag) && diag.Code == DiagServerOnlyDirective {
					return &IsomorphicEligibilityReport{
						View:       normView,
						Eligible:   false,
						ServerOnly: true,
						Reason:     diag.Message,
						Diagnostic: diag,
					}, nil
				}
				return nil, err
			}
			compSet[strings.TrimPrefix(cRef, "components/")] = true
			if rep, err := walkDeps(cRef, cSrc); rep != nil || err != nil {
				return rep, err
			}
		}
		return nil, nil
	}

	if rep, err := walkDeps(normView, rootSrc); rep != nil || err != nil {
		return rep, err
	}

	rev, err := e.ViewRevision(viewName)
	if err != nil {
		return nil, err
	}

	partialList := make([]string, 0, len(partialSet))
	for k := range partialSet {
		partialList = append(partialList, k)
	}
	sort.Strings(partialList)

	compList := make([]string, 0, len(compSet))
	for k := range compSet {
		compList = append(compList, k)
	}
	sort.Strings(compList)

	return &IsomorphicEligibilityReport{
		View:            normView,
		Eligible:        true,
		ServerOnly:      false,
		ShellOnlyLayout: shellOnlyLayout,
		Revision:        rev,
		Layout:          layoutName,
		Partials:        partialList,
		Components:      compList,
	}, nil
}

// BuildBrowserViewArtifact constructs a browser-safe view artifact from the canonical view source tree,
// enforcing browser eligibility across the target view and all transitive layouts, partials, and components,
// and filtering hydration state to allowed public keys.
func (e *Engine) BuildBrowserViewArtifact(viewName string, state any, explicitAllowedKeys ...string) (*BrowserViewArtifact, error) {
	elig, err := e.InspectIsomorphicEligibility(viewName)
	if err != nil {
		return nil, err
	}
	if !elig.Eligible {
		if elig.Diagnostic != nil {
			return nil, elig.Diagnostic
		}
		return nil, &ViewDiagnosticError{
			Code:    DiagServerOnlyDirective,
			View:    elig.View,
			Line:    1,
			Column:  1,
			Message: elig.Reason,
			Cause:   ErrServerOnlyView,
		}
	}

	normView := elig.View
	rootSrc, _ := e.lookupBladeView(viewName)
	var layoutSrc string
	if elig.Layout != "" && !elig.ShellOnlyLayout {
		layoutSrc, _ = e.lookupBladeView(elig.Layout)
	}
	partials := make(map[string]string, len(elig.Partials))
	for _, pRef := range elig.Partials {
		if pSrc, ok := e.lookupBladeView(pRef); ok {
			partials[pRef] = pSrc
		}
	}
	components := make(map[string]string, len(elig.Components))
	for _, shortComp := range elig.Components {
		if cSrc, ok := e.lookupBladeView(shortComp); ok {
			components[shortComp] = cSrc
		}
	}

	allowed := explicitAllowedKeys
	if len(allowed) == 0 {
		allowed = e.AllowedHydrationKeys(normView)
	}
	filteredState, redacted := FilterBrowserHydrationState(state, allowed)
	var stateSHA string
	if filteredState != nil {
		if canonicalBytes, encErr := EncodePortableState(filteredState); encErr == nil {
			sum := sha256.Sum256(canonicalBytes)
			stateSHA = hex.EncodeToString(sum[:])
		}
	}

	return &BrowserViewArtifact{
		ContractVersion: ViewContractVersion,
		View:            normView,
		Revision:        elig.Revision,
		Layout:          elig.Layout,
		LayoutTemplate:  layoutSrc,
		Template:        rootSrc,
		Partials:        partials,
		Components:      components,
		State:           filteredState,
		StateSHA256:     stateSHA,
		RedactedKeys:    redacted,
	}, nil
}

// RenderBrowserViewArtifactScript serializes a BrowserViewArtifact into a safe <script type="application/json">
// block suitable for browser hydration or rendering by @rawgo/reactive / @rawgo/frontend/view/universal.
func RenderBrowserViewArtifactScript(id string, artifact *BrowserViewArtifact) (template.HTML, error) {
	if artifact == nil {
		return "", errors.New("view: nil BrowserViewArtifact")
	}
	scriptID := strings.TrimSpace(id)
	if scriptID == "" {
		scriptID = "__RAWGO_VIEW_ARTIFACT__"
	}
	payload := bladeSafeJSON(artifact)
	escapedID := html.EscapeString(scriptID)
	escapedView := html.EscapeString(artifact.View)
	escapedRev := html.EscapeString(artifact.Revision)
	return template.HTML(fmt.Sprintf(
		`<script id="%s" type="application/json" data-rawgo-view-artifact="%s" data-rawgo-view-revision="%s">%s</script>`,
		escapedID, escapedView, escapedRev, payload,
	)), nil
}

// RenderIsomorphicBootstrapScript serializes a BrowserViewArtifact (with portable $rawgo_type state envelopes)
// into a script-safe <script type="application/json"> tag for hydrateIsomorphicView().
func RenderIsomorphicBootstrapScript(id string, artifact *BrowserViewArtifact) (template.HTML, error) {
	return RenderBrowserViewArtifactScript(id, artifact)
}

// ViewManifestEntry describes a single browser-eligible canonical view in a published ViewManifest.
type ViewManifestEntry struct {
	View       string   `json:"view"`
	Revision   string   `json:"revision"`
	Layout     string   `json:"layout,omitempty"`
	Partials   []string `json:"partials,omitempty"`
	Components []string `json:"components,omitempty"`
}

// ViewManifest publishes the deterministic, version-locked inventory of browser-eligible views
// and their composite SHA-256 revisions, excluding private and server-only templates.
type ViewManifest struct {
	ContractVersion  string                       `json:"contractVersion"`
	ManifestRevision string                       `json:"manifestRevision"`
	Views            map[string]ViewManifestEntry `json:"views"`
}

func hasSupportedViewExtension(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, ext := range canonicalViewExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// BuildViewManifest scans the canonical view root and registered in-memory views, filters out
// private/server-only templates and transitive server-only dependencies, and returns a deterministic
// versioned manifest of browser-eligible views.
func (e *Engine) BuildViewManifest() (*ViewManifest, error) {
	candidates := make(map[string]bool)

	rootDir := e.Root()
	if rootDir != "" {
		realRoot, err := filepath.EvalSymlinks(rootDir)
		if err != nil {
			realRoot = rootDir
		}
		_ = filepath.WalkDir(rootDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") && fullPath != rootDir {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !hasSupportedViewExtension(name) {
				return nil
			}
			if evalPath, symErr := filepath.EvalSymlinks(fullPath); symErr == nil {
				if !strings.HasPrefix(filepath.Clean(evalPath), filepath.Clean(realRoot)+string(filepath.Separator)) {
					return nil
				}
			}
			rel, relErr := filepath.Rel(rootDir, fullPath)
			if relErr != nil {
				return nil
			}
			logical := NormalizeLogicalViewName(filepath.ToSlash(rel))
			if ValidateLogicalViewName(logical) == nil {
				candidates[logical] = true
			}
			return nil
		})
	}

	for _, layer := range e.ViewSources() {
		if layer.FS == nil {
			continue
		}
		_ = fs.WalkDir(layer.FS, ".", func(rel string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") && rel != "." {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || !hasSupportedViewExtension(name) {
				return nil
			}
			logical := NormalizeLogicalViewName(rel)
			if ValidateLogicalViewName(logical) == nil {
				candidates[logical] = true
			}
			return nil
		})
	}

	e.mu.RLock()
	for k := range e.bladePages {
		norm := NormalizeLogicalViewName(k)
		if ValidateLogicalViewName(norm) == nil {
			candidates[norm] = true
		}
	}
	for k := range e.partials {
		norm := NormalizeLogicalViewName(k)
		if ValidateLogicalViewName(norm) == nil {
			candidates[norm] = true
		}
	}
	for k := range e.layouts {
		if k == "layout" {
			continue
		}
		norm := NormalizeLogicalViewName(k)
		if ValidateLogicalViewName(norm) == nil {
			candidates[norm] = true
		}
	}
	for k := range e.components {
		if !strings.HasPrefix(k, "components/") {
			continue
		}
		norm := NormalizeLogicalViewName(k)
		if ValidateLogicalViewName(norm) == nil {
			candidates[norm] = true
		}
	}
	e.mu.RUnlock()

	sortedCandidates := make([]string, 0, len(candidates))
	for c := range candidates {
		sortedCandidates = append(sortedCandidates, c)
	}
	sort.Strings(sortedCandidates)

	views := make(map[string]ViewManifestEntry)
	for _, cand := range sortedCandidates {
		if so, _ := e.serverOnlyReason(cand); so {
			continue
		}
		src, ok := e.lookupBladeView(cand)
		if !ok {
			continue
		}
		// Skip pure Go html/template definitions that are not Blade/Markdown templates
		if !isBladeTemplate(src) && strings.Contains(src, "{{template ") {
			continue
		}
		elig, err := e.InspectIsomorphicEligibility(cand)
		if err != nil {
			return nil, err
		}
		if elig == nil || !elig.Eligible {
			continue
		}
		views[elig.View] = ViewManifestEntry{
			View:       elig.View,
			Revision:   elig.Revision,
			Layout:     elig.Layout,
			Partials:   elig.Partials,
			Components: elig.Components,
		}
	}

	sortedEligible := make([]string, 0, len(views))
	for k := range views {
		sortedEligible = append(sortedEligible, k)
	}
	sort.Strings(sortedEligible)

	h := sha256.New()
	_, _ = h.Write([]byte("manifest:" + ViewContractVersion + "\n"))
	for _, k := range sortedEligible {
		_, _ = h.Write([]byte(k + ":" + views[k].Revision + "\n"))
	}
	manifestRev := hex.EncodeToString(h.Sum(nil))

	return &ViewManifest{
		ContractVersion:  ViewContractVersion,
		ManifestRevision: manifestRev,
		Views:            views,
	}, nil
}

// ViewManifestHandler serves the published ViewManifest JSON with ETag caching,
// 304 Not Modified support, and X-Content-Type-Options: nosniff.
func (e *Engine) ViewManifestHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		manifest, err := e.BuildViewManifest()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": err.Error()},
			})
			return
		}

		etag := fmt.Sprintf(`"%s"`, manifest.ManifestRevision)
		w.Header().Set("ETag", etag)
		if e.DevReload() {
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=300")
		}
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(manifest)
		}
	})
}

// BrowserArtifactHandler serves browser-eligible view artifacts as JSON with ETag, Cache-Control,
// path-traversal protection, server-only boundary enforcement, and revision skew detection (?rev=...).
func (e *Engine) BrowserArtifactHandler(prefix string) http.Handler {
	if prefix == "" {
		prefix = "/_view/artifacts"
	}
	prefix = "/" + strings.Trim(prefix, "/")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		rawView := strings.TrimPrefix(r.URL.Path, prefix)
		rawView = strings.TrimPrefix(rawView, "/")
		if vQuery := strings.TrimSpace(r.URL.Query().Get("view")); vQuery != "" && rawView == "" {
			rawView = vQuery
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		artifact, err := e.BuildBrowserViewArtifact(rawView, nil)
		if err != nil {
			var diag *ViewDiagnosticError
			status := http.StatusBadRequest
			if errors.As(err, &diag) {
				switch diag.Code {
				case DiagPathTraversal, DiagServerOnlyDirective:
					status = http.StatusForbidden
				case DiagViewNotFound:
					status = http.StatusNotFound
				}
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": diag,
				})
				return
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": err.Error()},
			})
			return
		}

		wantRev := strings.TrimSpace(r.URL.Query().Get("rev"))
		if wantRev == "" {
			wantRev = strings.TrimSpace(r.URL.Query().Get("revision"))
		}
		if wantRev != "" && wantRev != artifact.Revision {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": &ViewDiagnosticError{
					Code:    DiagRevisionMismatch,
					View:    artifact.View,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("requested revision %q does not match current server revision %q", wantRev, artifact.Revision),
				},
				"currentRevision": artifact.Revision,
				"artifact":        artifact,
			})
			return
		}

		etag := fmt.Sprintf(`"%s"`, artifact.Revision)
		w.Header().Set("ETag", etag)
		if e.DevReload() {
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(artifact)
		}
	})
}

var booleanHTMLAttrs = map[string]bool{
	"allowfullscreen": true,
	"async":           true,
	"autofocus":       true,
	"autoplay":        true,
	"checked":         true,
	"controls":        true,
	"default":         true,
	"defer":           true,
	"disabled":        true,
	"formnovalidate":  true,
	"hidden":          true,
	"inert":           true,
	"ismap":           true,
	"itemscope":       true,
	"loop":            true,
	"multiple":        true,
	"muted":           true,
	"nomodule":        true,
	"novalidate":      true,
	"open":            true,
	"playsinline":     true,
	"readonly":        true,
	"required":        true,
	"reversed":        true,
	"selected":        true,
}

var preformattedTags = map[string]bool{
	"pre":      true,
	"code":     true,
	"textarea": true,
	"script":   true,
	"style":    true,
}

// NormalizeViewHTML canonicalizes HTML output from Go SSR or Browser DOM/String rendering
// so semantically equivalent markup compares equal while preserving meaningful whitespace,
// form/accessibility attributes, and context-appropriate escaping.
func NormalizeViewHTML(input string) string {
	var out strings.Builder
	inPreDepth := 0
	i := 0
	n := len(input)

	for i < n {
		// Strip HTML comments (including <!--rv:...--> hydration markers)
		if strings.HasPrefix(input[i:], "<!--") {
			end := strings.Index(input[i+4:], "-->")
			if end == -1 {
				break
			}
			i += 4 + end + 3
			continue
		}
		if input[i] == '<' {
			tagEnd := findTagClosingBracket(input, i)
			if tagEnd == -1 {
				out.WriteByte(input[i])
				i++
				continue
			}
			rawTag := input[i : tagEnd+1]
			normTag, tagName, isClose, isSelfClose := normalizeHTMLTag(rawTag)
			if preformattedTags[tagName] {
				if isClose {
					if inPreDepth > 0 {
						inPreDepth--
					}
				} else if !isSelfClose {
					inPreDepth++
				}
			}
			out.WriteString(normTag)
			i = tagEnd + 1
			continue
		}

		// Text node
		textStart := i
		for i < n && input[i] != '<' {
			i++
		}
		rawText := input[textStart:i]
		if inPreDepth > 0 {
			out.WriteString(normalizeTextEntities(rawText))
		} else {
			collapsed := collapseWhitespace(rawText)
			if collapsed != "" {
				out.WriteString(normalizeTextEntities(collapsed))
			}
		}
	}
	return strings.TrimSpace(out.String())
}

func findTagClosingBracket(s string, start int) int {
	var quote byte
	for i := start + 1; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '>' {
			return i
		}
	}
	return -1
}

func normalizeHTMLTag(rawTag string) (norm string, tagName string, isClose bool, isSelfClose bool) {
	inner := strings.TrimSpace(rawTag[1 : len(rawTag)-1])
	if strings.HasPrefix(strings.ToUpper(inner), "!DOCTYPE") {
		return "<!DOCTYPE html>", "!doctype", false, true
	}
	if strings.HasPrefix(inner, "/") {
		isClose = true
		inner = strings.TrimSpace(inner[1:])
		tagName = strings.ToLower(inner)
		return "</" + tagName + ">", tagName, true, false
	}
	if strings.HasSuffix(inner, "/") {
		isSelfClose = true
		inner = strings.TrimSpace(inner[:len(inner)-1])
	}

	// Extract tag name
	idx := 0
	for idx < len(inner) && !isSpaceByte(inner[idx]) {
		idx++
	}
	tagName = strings.ToLower(inner[:idx])
	attrPart := strings.TrimSpace(inner[idx:])
	if attrPart == "" {
		return "<" + tagName + ">", tagName, false, isSelfClose
	}

	type parsedAttr struct {
		name  string
		val   string
		isBln bool
	}
	var attrs []parsedAttr
	pos := 0
	for pos < len(attrPart) {
		for pos < len(attrPart) && isSpaceByte(attrPart[pos]) {
			pos++
		}
		if pos >= len(attrPart) {
			break
		}
		nameStart := pos
		for pos < len(attrPart) && !isSpaceByte(attrPart[pos]) && attrPart[pos] != '=' {
			pos++
		}
		aName := strings.ToLower(attrPart[nameStart:pos])
		if aName == "" {
			break
		}
		for pos < len(attrPart) && isSpaceByte(attrPart[pos]) {
			pos++
		}
		hasEq := false
		aVal := ""
		if pos < len(attrPart) && attrPart[pos] == '=' {
			hasEq = true
			pos++
			for pos < len(attrPart) && isSpaceByte(attrPart[pos]) {
				pos++
			}
			if pos < len(attrPart) && (attrPart[pos] == '"' || attrPart[pos] == '\'') {
				q := attrPart[pos]
				pos++
				vStart := pos
				for pos < len(attrPart) && attrPart[pos] != q {
					pos++
				}
				aVal = attrPart[vStart:pos]
				if pos < len(attrPart) {
					pos++
				}
			} else {
				vStart := pos
				for pos < len(attrPart) && !isSpaceByte(attrPart[pos]) {
					pos++
				}
				aVal = attrPart[vStart:pos]
			}
		}
		if booleanHTMLAttrs[aName] {
			if !hasEq || aVal == "" || strings.EqualFold(aVal, aName) || strings.EqualFold(aVal, "true") {
				attrs = append(attrs, parsedAttr{name: aName, isBln: true})
				continue
			}
		}
		if aName == "class" {
			aVal = strings.Join(strings.Fields(aVal), " ")
		} else if aName == "style" {
			var parts []string
			for _, p := range strings.Split(aVal, ";") {
				if t := strings.TrimSpace(p); t != "" {
					parts = append(parts, t)
				}
			}
			aVal = strings.Join(parts, "; ")
		}
		attrs = append(attrs, parsedAttr{
			name: aName,
			val:  normalizeAttrEntities(aVal),
		})
	}

	sort.Slice(attrs, func(i, j int) bool {
		return attrs[i].name < attrs[j].name
	})

	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(tagName)
	for _, a := range attrs {
		b.WriteByte(' ')
		b.WriteString(a.name)
		if !a.isBln {
			b.WriteString(`="`)
			b.WriteString(a.val)
			b.WriteByte('"')
		}
	}
	b.WriteByte('>')
	return b.String(), tagName, false, isSelfClose
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func collapseWhitespace(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

func normalizeTextEntities(s string) string {
	// Normalize numeric quote/apostrophe entities to canonical HTML escaped forms
	un := html.UnescapeString(s)
	var b strings.Builder
	for i := 0; i < len(un); i++ {
		switch un[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteByte(un[i])
		}
	}
	return b.String()
}

func normalizeAttrEntities(s string) string {
	return normalizeTextEntities(s)
}

// Helper for path cleaning used in URL routes.
func cleanRouteSegment(s string) string {
	return strings.Trim(path.Clean("/"+s), "/")
}
