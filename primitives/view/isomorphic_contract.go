package view

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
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

// ValidateLogicalViewName ensures a logical view name cannot traverse directories or escape the canonical root.
func ValidateLogicalViewName(name string) error {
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
	if strings.ContainsRune(trimmed, 0) ||
		strings.ContainsRune(trimmed, '\\') ||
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

// NormalizeLogicalViewName converts dotted or slashed view names into canonical slash form
// (e.g., "partials.incident-preview-card" -> "partials/incident-preview-card").
func NormalizeLogicalViewName(name string) string {
	clean := strings.TrimSpace(name)
	clean = strings.TrimSuffix(clean, ".blade.html")
	clean = strings.TrimSuffix(clean, ".blade.tmpl")
	clean = strings.TrimSuffix(clean, ".html")
	clean = strings.TrimSuffix(clean, ".tmpl")
	return strings.ReplaceAll(clean, ".", "/")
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

// IsServerOnly reports whether a logical view is explicitly marked server-only.
func (e *Engine) IsServerOnly(viewName string) bool {
	norm := NormalizeLogicalViewName(viewName)
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.serverOnlyViews[norm] || e.serverOnlyViews[viewName]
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

func (e *Engine) resolveCanonicalViewSource(name string) (string, bool, error) {
	if err := ValidateLogicalViewName(name); err != nil {
		return "", false, err
	}
	e.mu.RLock()
	rootDir := e.rootDir
	devReload := e.devReload
	if rootDir != "" && !devReload {
		norm := NormalizeLogicalViewName(name)
		if cached, ok := e.cachedFileRevs[norm]; ok && cached != "" {
			if src, okP := e.bladePages[norm]; okP {
				e.mu.RUnlock()
				return src, true, nil
			}
		}
	}
	e.mu.RUnlock()

	if rootDir == "" {
		return "", false, nil
	}

	norm := NormalizeLogicalViewName(name)
	compTrim := strings.TrimPrefix(strings.TrimPrefix(norm, "x-"), "components/")
	prefixes := []string{norm}
	if !strings.HasPrefix(norm, "partials/") {
		prefixes = append(prefixes, "partials/"+norm)
	}
	if !strings.HasPrefix(norm, "layouts/") {
		prefixes = append(prefixes, "layouts/"+norm)
	}
	if !strings.HasPrefix(norm, "components/") {
		prefixes = append(prefixes, "components/"+compTrim)
	}
	exts := []string{".blade.html", ".blade.tmpl", ".html", ".tmpl"}

	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		realRoot = rootDir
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
			src := string(rawBytes)
			sum := sha256.Sum256(rawBytes)
			hashHex := hex.EncodeToString(sum[:])

			e.mu.Lock()
			e.cachedFileRevs[norm] = hashHex
			e.bladePages[norm] = src
			e.bladePages[name] = src
			e.isBladePage[norm] = true
			e.isBladePage[name] = true
			if strings.HasPrefix(pref, "layouts/") {
				e.layouts[norm] = src
				e.layouts[name] = src
			} else if strings.HasPrefix(pref, "partials/") {
				e.partials[norm] = src
				e.partials[name] = src
			} else if strings.HasPrefix(pref, "components/") {
				e.components[compTrim] = src
				e.components[norm] = src
			}
			e.mu.Unlock()
			return src, true, nil
		}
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

	// 1. Check balanced comments, raw interpolations, and escaped interpolations outside @verbatim/@docscode
	i := 0
	for i < len(src) {
		if strings.HasPrefix(src[i:], "@verbatim") {
			endIdx := strings.Index(src[i+9:], "@endverbatim")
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
		if strings.HasPrefix(src[i:], "@docscode") {
			endIdx := strings.Index(src[i+9:], "@enddocscode")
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
		if strings.HasPrefix(src[i:], "{{--") {
			endIdx := strings.Index(src[i+4:], "--}}")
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
		if strings.HasPrefix(src[i:], "@{{") || strings.HasPrefix(src[i:], "@@") {
			i += 2
			continue
		}
		if strings.HasPrefix(src[i:], "{!!") {
			endIdx := findClosingDelimiterOutsideQuotes(src, i+3, "!!}")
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
			expr := strings.TrimSpace(src[i+3 : endIdx])
			if err := validateBladeExpressionSyntax(logicalView, expr, src, i+3); err != nil {
				return err
			}
			i = endIdx + 3
			continue
		}
		if strings.HasPrefix(src[i:], "{{") {
			endIdx := findClosingDelimiterOutsideQuotes(src, i+2, "}}")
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
			expr := strings.TrimSpace(src[i+2 : endIdx])
			if err := validateBladeExpressionSyntax(logicalView, expr, src, i+2); err != nil {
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
	for cursor < len(src) {
		if strings.HasPrefix(src[cursor:], "{{--") {
			end := strings.Index(src[cursor+4:], "--}}")
			if end == -1 {
				break
			}
			cursor += 4 + end + 4
			continue
		}
		if strings.HasPrefix(src[cursor:], "@verbatim") {
			end := strings.Index(src[cursor+9:], "@endverbatim")
			if end == -1 {
				break
			}
			cursor += 9 + end + len("@endverbatim")
			continue
		}
		if strings.HasPrefix(src[cursor:], "@docscode") {
			end := strings.Index(src[cursor+9:], "@enddocscode")
			if end == -1 {
				break
			}
			cursor += 9 + end + len("@enddocscode")
			continue
		}
		if strings.HasPrefix(src[cursor:], "@@") || strings.HasPrefix(src[cursor:], "@{{") {
			cursor += 2
			continue
		}
		if src[cursor] != '@' {
			cursor++
			continue
		}
		// Check email/word @ (e.g. alice@ops.rawgo.local)
		if cursor > 0 {
			prev := src[cursor-1]
			isPrevWord := (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' || prev == '.' || prev == '-'
			if isPrevWord {
				domIdx := cursor + 1
				for domIdx < len(src) && isDirectiveIdentChar(src[domIdx]) {
					domIdx++
				}
				if domIdx > cursor+1 && domIdx+1 < len(src) && src[domIdx] == '.' && isDirectiveIdentChar(src[domIdx+1]) && !strings.HasPrefix(src[domIdx:], ".fallback") {
					cursor++
					continue
				}
			}
		}
		dirOffset := cursor
		line, col := computeLineCol(src, dirOffset)
		cursor++
		nameStart := cursor
		for cursor < len(src) && isDirectiveIdentChar(src[cursor]) {
			cursor++
		}
		name := src[nameStart:cursor]
		if name == "" {
			continue
		}
		if cursor < len(src) && (src[cursor] == '=' || (src[cursor] == '.' && !strings.HasPrefix(src[cursor:], ".fallback"))) {
			continue
		}
		switch strings.ToLower(name) {
		case "media", "supports", "container", "keyframes", "layer", "font-face", "charset", "property":
			continue
		}

		ws := cursor
		for ws < len(src) && (src[ws] == ' ' || src[ws] == '\t') {
			ws++
		}
		hasArgs := false
		args := ""
		if ws < len(src) && src[ws] == '(' {
			// Verify balanced parens
			inner, endPos := readBalancedParensChecked(src, ws)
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

		if hasArgs && args != "" && name != "macro" && name != "foreach" && name != "forelse" && name != "for" {
			if err := validateBladeExpressionSyntax(logicalView, args, src, ws+1); err != nil {
				return err
			}
		}

		if name == "php" && !hasArgs {
			end := strings.Index(src[cursor:], "@endphp")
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

		if name == "island" {
			if strings.HasPrefix(src[cursor:], ".fallback") {
				fbWs := cursor + len(".fallback")
				for fbWs < len(src) && (src[fbWs] == ' ' || src[fbWs] == '\t') {
					fbWs++
				}
				if fbWs < len(src) && src[fbWs] == '(' {
					_, endPos := readBalancedParens(src, fbWs)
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

var invalidTrailingOpRe = regexp.MustCompile(`([+\-*/%]\s*[*/%]|\*\*|&&\s*$|^\s*&&|\|\|\s*$|^\s*\|\||===\s*$|!==\s*$|==\s*$|!=\s*$|\?\?\s*$|^\s*[*/%]|[*/%]\s*$)`)

func validateBladeExpressionSyntax(logicalView, expr, fullSrc string, exprOffset int) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		line, col := computeLineCol(fullSrc, exprOffset)
		return &ViewDiagnosticError{
			Code:    DiagMalformedExpression,
			View:    logicalView,
			Line:    line,
			Column:  col,
			Message: "empty Blade expression",
		}
	}
	// Check balanced quotes, parentheses, brackets, and braces inside expression
	var quote byte
	esc := false
	pDepth, bDepth, cDepth := 0, 0, 0
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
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
			pDepth--
		case '[':
			bDepth++
		case ']':
			bDepth--
		case '{':
			cDepth++
		case '}':
			cDepth--
		}
		if pDepth < 0 || bDepth < 0 || cDepth < 0 {
			line, col := computeLineCol(fullSrc, exprOffset+i)
			return &ViewDiagnosticError{
				Code:    DiagMalformedExpression,
				View:    logicalView,
				Line:    line,
				Column:  col,
				Message: fmt.Sprintf("unbalanced delimiter in expression %q", trimmed),
			}
		}
	}
	if quote != 0 || pDepth != 0 || bDepth != 0 || cDepth != 0 {
		line, col := computeLineCol(fullSrc, exprOffset)
		return &ViewDiagnosticError{
			Code:    DiagMalformedExpression,
			View:    logicalView,
			Line:    line,
			Column:  col,
			Message: fmt.Sprintf("unclosed quote or bracket in expression %q", trimmed),
		}
	}
	if invalidTrailingOpRe.MatchString(trimmed) {
		line, col := computeLineCol(fullSrc, exprOffset)
		return &ViewDiagnosticError{
			Code:    DiagMalformedExpression,
			View:    logicalView,
			Line:    line,
			Column:  col,
			Message: fmt.Sprintf("malformed operator in expression %q", trimmed),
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

func extractTemplateReferences(src string) (layouts []string, partials []string, components []string) {
	for _, m := range extendsRefRe.FindAllStringSubmatch(src, -1) {
		if len(m) > 1 && m[1] != "" {
			layouts = append(layouts, NormalizeLogicalViewName(m[1]))
		}
	}
	for _, m := range includeRefRe.FindAllStringSubmatch(src, -1) {
		if len(m) > 1 && m[1] != "" {
			partials = append(partials, NormalizeLogicalViewName(m[1]))
		}
	}
	for _, m := range componentTagRe.FindAllStringSubmatch(src, -1) {
		if len(m) > 1 && m[1] != "" && m[1] != "slot" && !strings.HasPrefix(m[1], "slot:") {
			components = append(components, NormalizeLogicalViewName(m[1]))
		}
	}
	for _, m := range componentDirRe.FindAllStringSubmatch(src, -1) {
		if len(m) > 1 && m[1] != "" {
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
// stripping private, unexported, or secret-bearing keys across top-level and nested values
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
	case string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v, nil
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		rv = rv.Elem()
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
		return val, nil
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

// BuildBrowserViewArtifact constructs a browser-safe view artifact from the canonical view source tree,
// enforcing browser eligibility across the target view and all transitive layouts, partials, and components,
// and filtering hydration state to allowed public keys.
func (e *Engine) BuildBrowserViewArtifact(viewName string, state any, explicitAllowedKeys ...string) (*BrowserViewArtifact, error) {
	if err := ValidateLogicalViewName(viewName); err != nil {
		return nil, err
	}
	normView := NormalizeLogicalViewName(viewName)
	if e.IsServerOnly(normView) {
		return nil, &ViewDiagnosticError{
			Code:    DiagServerOnlyDirective,
			View:    normView,
			Line:    1,
			Column:  1,
			Message: fmt.Sprintf("view %q is marked server-only and cannot be published to the browser", normView),
			Cause:   ErrServerOnlyView,
		}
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
		return nil, err
	}

	partials := make(map[string]string)
	components := make(map[string]string)
	var layoutName, layoutSrc string
	visited := make(map[string]bool)

	var walkDeps func(curView, curSrc string) error
	walkDeps = func(curView, curSrc string) error {
		normCur := NormalizeLogicalViewName(curView)
		if visited[normCur] {
			return nil
		}
		visited[normCur] = true

		lRefs, pRefs, cRefs := extractTemplateReferences(curSrc)
		for _, lRef := range lRefs {
			if e.IsServerOnly(lRef) {
				return &ViewDiagnosticError{
					Code:    DiagServerOnlyDirective,
					View:    lRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive layout %q referenced by %q is server-only", lRef, normCur),
					Cause:   ErrServerOnlyView,
				}
			}
			if lSrc, lOK := e.lookupBladeView(lRef); lOK {
				if err := ValidateBladeTemplate(lRef, lSrc, "browser"); err != nil {
					return err
				}
				if layoutName == "" {
					layoutName = lRef
					layoutSrc = lSrc
				}
				if err := walkDeps(lRef, lSrc); err != nil {
					return err
				}
			}
		}
		for _, pRef := range pRefs {
			if e.IsServerOnly(pRef) {
				return &ViewDiagnosticError{
					Code:    DiagServerOnlyDirective,
					View:    pRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive partial %q referenced by %q is server-only", pRef, normCur),
					Cause:   ErrServerOnlyView,
				}
			}
			pSrc, pOK := e.lookupBladeView(pRef)
			if !pOK {
				return &ViewDiagnosticError{
					Code:    DiagViewNotFound,
					View:    pRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive partial %q referenced by %q not found", pRef, normCur),
					Cause:   ErrTemplateNotFound,
				}
			}
			if err := ValidateBladeTemplate(pRef, pSrc, "browser"); err != nil {
				return err
			}
			partials[pRef] = pSrc
			if err := walkDeps(pRef, pSrc); err != nil {
				return err
			}
		}
		for _, cRef := range cRefs {
			if e.IsServerOnly(cRef) {
				return &ViewDiagnosticError{
					Code:    DiagServerOnlyDirective,
					View:    cRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive component %q referenced by %q is server-only", cRef, normCur),
					Cause:   ErrServerOnlyView,
				}
			}
			cSrc, cOK := e.lookupBladeView(cRef)
			if !cOK {
				return &ViewDiagnosticError{
					Code:    DiagViewNotFound,
					View:    cRef,
					Line:    1,
					Column:  1,
					Message: fmt.Sprintf("transitive component %q referenced by %q not found", cRef, normCur),
					Cause:   ErrTemplateNotFound,
				}
			}
			if err := ValidateBladeTemplate(cRef, cSrc, "browser"); err != nil {
				return err
			}
			shortComp := strings.TrimPrefix(cRef, "components/")
			components[shortComp] = cSrc
			if err := walkDeps(cRef, cSrc); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walkDeps(normView, rootSrc); err != nil {
		return nil, err
	}

	rev, err := e.ViewRevision(viewName)
	if err != nil {
		return nil, err
	}

	allowed := explicitAllowedKeys
	if len(allowed) == 0 {
		allowed = e.AllowedHydrationKeys(normView)
	}
	filteredState, redacted := FilterBrowserHydrationState(state, allowed)
	var stateSHA string
	if filteredState != nil {
		var sBuf bytes.Buffer
		enc := json.NewEncoder(&sBuf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(filteredState); err == nil {
			sum := sha256.Sum256(bytes.TrimSuffix(sBuf.Bytes(), []byte("\n")))
			stateSHA = hex.EncodeToString(sum[:])
		}
	}

	return &BrowserViewArtifact{
		ContractVersion: ViewContractVersion,
		View:            normView,
		Revision:        rev,
		Layout:          layoutName,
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
