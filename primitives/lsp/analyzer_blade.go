package lsp

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Known Blade and RawGo isomorphic template directives.
var knownBladeDirectives = map[string]string{
	"if":               "Conditional block (`@if(cond) ... @endif`)",
	"elseif":           "Else-if branch inside `@if`",
	"else":             "Fallback branch inside `@if`, `@unless`, or `@forelse`",
	"endif":            "Closes `@if` block",
	"unless":           "Negated conditional block (`@unless(cond) ... @endunless`)",
	"endunless":        "Closes `@unless` block",
	"foreach":          "Collection loop (`@foreach($items as $item) ... @endforeach`)",
	"endforeach":       "Closes `@foreach` block",
	"forelse":          "Loop with empty fallback (`@forelse($items as $item) ... @empty ... @endforelse`)",
	"empty":            "Empty fallback in `@forelse` or block `@empty($var) ... @endempty`",
	"endforelse":       "Closes `@forelse` block",
	"endempty":         "Closes `@empty(...)` block",
	"for":              "Numeric loop (`@for(...) ... @endfor`)",
	"endfor":           "Closes `@for` block",
	"while":            "Condition loop (`@while(cond) ... @endwhile`)",
	"endwhile":         "Closes `@while` block",
	"switch":           "Multi-way branch (`@switch($val) ... @endswitch`)",
	"case":             "Branch clause inside `@switch`",
	"break":            "Break statement inside loop or `@switch`",
	"continue":         "Continue statement inside loop",
	"default":          "Default branch inside `@switch`",
	"endswitch":        "Closes `@switch` block",
	"extends":          "Inherits a parent layout template (`@extends('layouts.app')`)",
	"section":          "Defines a named layout section (`@section('content') ... @endsection`)",
	"endsection":       "Closes `@section` block",
	"stop":             "Closes `@section` block",
	"show":             "Closes and immediately yields `@section` block",
	"yield":            "Renders a named layout section (`@yield('content')`)",
	"parent":           "Appends to parent layout section content",
	"include":          "Includes a partial view (`@include('partials.header')`)",
	"includeIf":        "Includes a partial view if it exists",
	"includeWhen":      "Conditionally includes a partial view",
	"includeUnless":    "Includes a partial view unless condition holds",
	"includeFirst":     "Includes the first existing view from a candidate list",
	"each":             "Renders a partial for each item in a collection",
	"push":             "Appends content onto a named stack (`@push('scripts') ... @endpush`)",
	"endpush":          "Closes `@push` block",
	"prepend":          "Prepends content onto a named stack (`@prepend('scripts') ... @endprepend`)",
	"endprepend":       "Closes `@prepend` block",
	"stack":            "Renders a named `@push` stack (`@stack('scripts')`)",
	"once":             "Renders block once per request cycle (`@once ... @endonce`)",
	"endonce":          "Closes `@once` block",
	"verbatim":         "Suppresses Blade interpolation (`@verbatim ... @endverbatim`)",
	"endverbatim":      "Closes `@verbatim` block",
	"csrf":             "Outputs a hidden CSRF protection `<input>` field",
	"method":           "Outputs a hidden HTTP method spoofing `<input>` field",
	"error":            "Validation error block (`@error('field') ... @enderror`)",
	"enderror":         "Closes `@error` block",
	"auth":             "Authenticated user block (`@auth ... @endauth`)",
	"endauth":          "Closes `@auth` block",
	"guest":            "Unauthenticated visitor block (`@guest ... @endguest`)",
	"endguest":         "Closes `@guest` block",
	"can":              "Authorization policy check (`@can('update', $post) ... @endcan`)",
	"endcan":           "Closes `@can` block",
	"cannot":           "Negated authorization policy check (`@cannot(...) ... @endcannot`)",
	"endcannot":        "Closes `@cannot` block",
	"canany":           "Checks any of multiple abilities (`@canany(...) ... @endcanany`)",
	"endcanany":        "Closes `@canany` block",
	"isset":            "Defined variable block (`@isset($x) ... @endisset`)",
	"endisset":         "Closes `@isset` block",
	"env":              "Environment match block (`@env('local') ... @endenv`)",
	"endenv":           "Closes `@env` block",
	"production":       "Production environment block (`@production ... @endproduction`)",
	"endproduction":    "Closes `@production` block",
	"props":            "Declares component props (`@props(['type' => 'info'])`)",
	"aware":            "Inherits parent component props",
	"class":            "Conditionally compiles CSS class string (`@class([...])`)",
	"style":            "Conditionally compiles inline CSS style string (`@style([...])`)",
	"checked":          "Emits `checked` attribute when truthy",
	"selected":         "Emits `selected` attribute when truthy",
	"disabled":         "Emits `disabled` attribute when truthy",
	"readonly":         "Emits `readonly` attribute when truthy",
	"required":         "Emits `required` attribute when truthy",
	"json":             "Safely serializes data as JSON (`@json($data)`)",
	"js":               "Safely encodes JavaScript data",
	"lang":             "Translates an i18n message key (`@lang('messages.welcome')`)",
	"choice":           "Pluralized i18n translation",
	"php":              "Server-only inline statement or block (`@php ... @endphp`)",
	"endphp":           "Closes `@php` block",
	"do":               "Server-only expression evaluation (`@do(...)`)",
	"live":             "Mounts a RawGo Live interactive component (`@live('counter')`)",
	"livewire":         "Mounts a Live interactive component",
	"liveQuery":        "Server-pushed reactive Live query binding",
	"livewireQuery":    "Server-pushed reactive Live query binding",
	"presence":         "Mounts a Live presence channel binding",
	"livePresence":     "Mounts a Live presence channel binding",
	"crdt":             "Mounts a collaborative CRDT state boundary",
	"liveCrdt":         "Mounts a collaborative CRDT state boundary",
	"liveScripts":      "Injects RawGo Live client runtime script tags",
	"rawgoLiveScripts": "Injects RawGo Live client runtime script tags",
	"assets":           "Includes fingerprinted static asset tags",
	"vite":             "Asset entry helper",
	"fragment":         "Named partial render fragment (`@fragment('card') ... @endfragment`)",
	"endfragment":      "Closes `@fragment` block",
	"component":        "Component block (`@component(...) ... @endcomponent`)",
	"endcomponent":     "Closes `@component` block",
	"slot":             "Named component slot (`@slot('header') ... @endslot`)",
	"endslot":          "Closes `@slot` block",
}

var bladeBlockOpeners = map[string][]string{
	"if":         {"endif"},
	"unless":     {"endunless"},
	"foreach":    {"endforeach"},
	"forelse":    {"endforelse"},
	"for":        {"endfor"},
	"while":      {"endwhile"},
	"switch":     {"endswitch"},
	"section":    {"endsection", "stop", "show"},
	"push":       {"endpush"},
	"prepend":    {"endprepend"},
	"once":       {"endonce"},
	"auth":       {"endauth"},
	"guest":      {"endguest"},
	"can":        {"endcan"},
	"cannot":     {"endcannot"},
	"canany":     {"endcanany"},
	"isset":      {"endisset"},
	"env":        {"endenv"},
	"production": {"endproduction"},
	"error":      {"enderror"},
	"fragment":   {"endfragment"},
	"component":  {"endcomponent"},
	"slot":       {"endslot"},
}

var bladeClosingToOpener = map[string]string{
	"endif":         "if",
	"endunless":     "unless",
	"endforeach":    "foreach",
	"endforelse":    "forelse",
	"endfor":        "for",
	"endwhile":      "while",
	"endswitch":     "switch",
	"endsection":    "section",
	"stop":          "section",
	"show":          "section",
	"endpush":       "push",
	"endprepend":    "prepend",
	"endonce":       "once",
	"endauth":       "auth",
	"endguest":      "guest",
	"endcan":        "can",
	"endcannot":     "cannot",
	"endcanany":     "canany",
	"endisset":      "isset",
	"endempty":      "empty",
	"endenv":        "env",
	"endproduction": "production",
	"enderror":      "error",
	"endphp":        "php",
	"endfragment":   "fragment",
	"endcomponent":  "component",
	"endslot":       "slot",
	"endlive":       "live",
}

type bladeRefKind int

const (
	refRoute bladeRefKind = iota + 1
	refURL
	refViewInclude
	refViewIncludeOptional
	refViewExtends
	refLiveComponent
	refLiveAction
	refI18nKey
	refDirective
)

type bladeRef struct {
	kind          bladeRefKind
	value         string
	enclosingComp string // for refLiveAction
	valueStart    int
	valueEnd      int
	tokenStart    int
	tokenEnd      int
}

type bladeBlockFrame struct {
	name       string
	detail     string
	startOff   int
	endNameOff int
}

type bladeScanResult struct {
	diagnostics []Diagnostic
	refs        []bladeRef
	symbols     []DocumentSymbol
	compScopes  []liveCompScope
}

type liveCompScope struct {
	compName string
	startOff int
	endOff   int // len(text) if unclosed
}

func isBladeOrHTMLDocument(doc Document) bool {
	switch strings.ToLower(doc.LanguageID) {
	case "blade", "rawgo-html", "html", "tmpl", "gohtml":
		return true
	}
	return isTemplateFilename(doc.URI)
}

func scanBladeDocument(ac AnalysisContext) bladeScanResult {
	text := ac.Document.Text
	var res bladeScanResult

	// 1. Scan HTML elements for `data-live-component` scopes and `data-live-action` attributes.
	res.compScopes, _ = scanHTMLLiveAttributes(text, &res)

	// 2. Identify <script>...</script> and <style>...</style> interior ranges so CSS `@media`
	// and JS import specifiers are not mistaken for unknown Blade `@directives`.
	rawTagRanges := findScriptAndStyleRanges(text)

	// 3. Scan Blade comments, verbatim blocks, interpolations, and `@directives`.
	var stack []bladeBlockFrame
	i := 0
	for i < len(text) {
		// Escaped Blade `@{{` or `@@`
		if text[i] == '@' && i+1 < len(text) {
			if strings.HasPrefix(text[i+1:], "{{") {
				i += 3
				continue
			}
			if strings.HasPrefix(text[i+1:], "{!!") {
				i += 4
				continue
			}
			if text[i+1] == '@' {
				i += 2
				continue
			}
		}

		// Blade comment `{{-- ... --}}`
		if strings.HasPrefix(text[i:], "{{--") {
			closeRel := strings.Index(text[i+4:], "--}}")
			if closeRel < 0 {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, i+4),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNCLOSED_COMMENT",
					Source:   "rawgo-lsp",
					Message:  "unclosed Blade comment `{{--` (missing `--}}`)",
				})
				break
			}
			i += 4 + closeRel + 4
			continue
		}

		// HTML comment `<!-- ... -->`
		if strings.HasPrefix(text[i:], "<!--") {
			closeRel := strings.Index(text[i+4:], "-->")
			if closeRel < 0 {
				break
			}
			i += 4 + closeRel + 3
			continue
		}

		// Raw unescaped interpolation `{!! ... !!}`
		if strings.HasPrefix(text[i:], "{!!") {
			closeRel := findClosingDelimiterOutsideQuotes(text[i+3:], "!!}")
			if closeRel < 0 {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, i+3),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNCLOSED_EXPRESSION",
					Source:   "rawgo-lsp",
					Message:  "unclosed raw output `{!!` (missing `!!}`)",
				})
				break
			}
			exprStart := i + 3
			exprEnd := exprStart + closeRel
			fullEnd := exprEnd + 3

			res.diagnostics = append(res.diagnostics, Diagnostic{
				Range:    ByteOffsetsToRange(text, i, fullEnd),
				Severity: DiagnosticSeverityWarning,
				Code:     "RAWGO_UNESCAPED_OUTPUT",
				Source:   "rawgo-lsp",
				Message:  "unescaped output `{!! ... !!}` bypasses HTML auto-escaping; ensure expression is trusted against XSS",
			})
			if strings.TrimSpace(text[exprStart:exprEnd]) == "" {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, fullEnd),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_EMPTY_EXPRESSION",
					Source:   "rawgo-lsp",
					Message:  "empty raw interpolation `{!! !!}`",
				})
			} else {
				scanExpressionCalls(text, exprStart, exprEnd, &res)
			}
			i = fullEnd
			continue
		}

		// Escaped interpolation `{{ ... }}`
		if strings.HasPrefix(text[i:], "{{") {
			// Inside <script>/<style>, ignore JS double braces like `{{a:1}}` unless non-object expression,
			// or parse normally with quote-aware scan.
			closeRel := findClosingDelimiterOutsideQuotes(text[i+2:], "}}")
			if closeRel < 0 {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, i+2),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNCLOSED_EXPRESSION",
					Source:   "rawgo-lsp",
					Message:  "unclosed template expression `{{` (missing `}}`)",
				})
				break
			}
			exprStart := i + 2
			exprEnd := exprStart + closeRel
			fullEnd := exprEnd + 2

			if strings.TrimSpace(text[exprStart:exprEnd]) == "" {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, fullEnd),
					Severity: DiagnosticSeverityWarning,
					Code:     "RAWGO_EMPTY_EXPRESSION",
					Source:   "rawgo-lsp",
					Message:  "empty template expression `{{ }}`",
				})
			} else {
				scanExpressionCalls(text, exprStart, exprEnd, &res)
			}
			i = fullEnd
			continue
		}

		// Unexpected stray `!!}` or `}}` outside `<script>`/`<style>`
		if !inByteIntervals(i, rawTagRanges) {
			if strings.HasPrefix(text[i:], "!!}") {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, i+3),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNEXPECTED_CLOSING_BRACES",
					Source:   "rawgo-lsp",
					Message:  "unexpected closing `!!}` without matching `{!!`",
				})
				i += 3
				continue
			}
			if strings.HasPrefix(text[i:], "}}") {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    ByteOffsetsToRange(text, i, i+2),
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNEXPECTED_CLOSING_BRACES",
					Source:   "rawgo-lsp",
					Message:  "unexpected closing `}}` without matching `{{`",
				})
				i += 2
				continue
			}
		}

		// Blade `@directive`
		if text[i] == '@' && !inByteIntervals(i, rawTagRanges) && !isPrecededByWordOrEmailChar(text, i) {
			nameStart := i + 1
			nameEnd := nameStart
			for nameEnd < len(text) && isIdentChar(text[nameEnd], nameEnd == nameStart) {
				nameEnd++
			}
			if nameEnd > nameStart {
				dirName := text[nameStart:nameEnd]
				res.refs = append(res.refs, bladeRef{
					kind:       refDirective,
					value:      dirName,
					valueStart: nameStart,
					valueEnd:   nameEnd,
					tokenStart: i,
					tokenEnd:   nameEnd,
				})

				// Handle `@verbatim ... @endverbatim` immediately
				if dirName == "verbatim" {
					endVerb := findDirectiveToken(text, nameEnd, "endverbatim")
					if endVerb < 0 {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Range:    ByteOffsetsToRange(text, i, nameEnd),
							Severity: DiagnosticSeverityError,
							Code:     "RAWGO_UNCLOSED_DIRECTIVE",
							Source:   "rawgo-lsp",
							Message:  "unclosed `@verbatim` directive (missing `@endverbatim`)",
						})
						break
					}
					i = endVerb + len("@endverbatim")
					continue
				}

				// Check optional parenthesized argument list `@dir(...)`
				hasParens := false
				argsStart, argsEnd := 0, 0
				nextPos := nameEnd
				ws := nameEnd
				for ws < len(text) && (text[ws] == ' ' || text[ws] == '\t') {
					ws++
				}
				if ws < len(text) && text[ws] == '(' {
					closeParen := findMatchingParen(text, ws)
					if closeParen < 0 {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Range:    ByteOffsetsToRange(text, i, ws+1),
							Severity: DiagnosticSeverityError,
							Code:     "RAWGO_UNCLOSED_DIRECTIVE_ARGS",
							Source:   "rawgo-lsp",
							Message:  fmt.Sprintf("unclosed `(` in `@%s(...)` directive", dirName),
						})
						i = ws + 1
						continue
					}
					hasParens = true
					argsStart = ws + 1
					argsEnd = closeParen
					nextPos = closeParen + 1
				}

				if _, known := knownBladeDirectives[dirName]; !known {
					if expectedOpen, isClose := bladeClosingToOpener[dirName]; isClose {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Range:    ByteOffsetsToRange(text, i, nameEnd),
							Severity: DiagnosticSeverityError,
							Code:     "RAWGO_UNEXPECTED_CLOSING_DIRECTIVE",
							Source:   "rawgo-lsp",
							Message:  fmt.Sprintf("unexpected `@%s` without matching `@%s`", dirName, expectedOpen),
						})
					} else {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Range:    ByteOffsetsToRange(text, i, nameEnd),
							Severity: DiagnosticSeverityError,
							Code:     "RAWGO_UNKNOWN_DIRECTIVE",
							Source:   "rawgo-lsp",
							Message:  fmt.Sprintf("unknown Blade/RawGo directive `@%s`", dirName),
						})
					}
					i = nextPos
					continue
				}

				// Scan directive arguments for references (`@include`, `@extends`, `@live`, `@lang`, `route(...)`, etc.)
				var firstArgVal string
				if hasParens {
					firstArgVal = scanDirectiveArgs(dirName, text, argsStart, argsEnd, i, nextPos, &res)
				} else if dirName == "live" || dirName == "include" || dirName == "extends" || dirName == "lang" {
					res.diagnostics = append(res.diagnostics, Diagnostic{
						Range:    ByteOffsetsToRange(text, i, nameEnd),
						Severity: DiagnosticSeverityError,
						Code:     "RAWGO_MALFORMED_DIRECTIVE",
						Source:   "rawgo-lsp",
						Message:  fmt.Sprintf("directive `@%s` requires arguments, e.g. `@%s('...')`", dirName, dirName),
					})
				}

				// Block stack management
				if expectedOpener, isCloser := bladeClosingToOpener[dirName]; isCloser {
					if len(stack) == 0 || stack[len(stack)-1].name != expectedOpener {
						msg := fmt.Sprintf("unexpected closing directive `@%s` (expected matching `@%s`)", dirName, expectedOpener)
						if len(stack) > 0 {
							top := stack[len(stack)-1]
							msg = fmt.Sprintf("unexpected `@%s`: innermost open block is `@%s`", dirName, top.name)
						}
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Range:    ByteOffsetsToRange(text, i, nameEnd),
							Severity: DiagnosticSeverityError,
							Code:     "RAWGO_UNEXPECTED_CLOSING_DIRECTIVE",
							Source:   "rawgo-lsp",
							Message:  msg,
						})
					} else {
						popped := stack[len(stack)-1]
						stack = stack[:len(stack)-1]
						if popped.name == "section" {
							symName := "@section"
							if popped.detail != "" {
								symName = "@section(" + popped.detail + ")"
							}
							res.symbols = append(res.symbols, DocumentSymbol{
								Name:           symName,
								Detail:         "section block",
								Kind:           SymbolKindNamespace,
								Range:          ByteOffsetsToRange(text, popped.startOff, nextPos),
								SelectionRange: ByteOffsetsToRange(text, popped.startOff, popped.endNameOff),
							})
						}
					}
				} else if isBlockOpeningInstance(dirName, hasParens, text, argsStart, argsEnd) {
					stack = append(stack, bladeBlockFrame{
						name:       dirName,
						detail:     firstArgVal,
						startOff:   i,
						endNameOff: nameEnd,
					})
				}

				i = nextPos
				continue
			}
		}

		i++
	}

	// Report any unclosed block directives remaining on stack
	for idx := len(stack) - 1; idx >= 0; idx-- {
		frame := stack[idx]
		closers := bladeBlockOpeners[frame.name]
		expectedCloser := "@end" + frame.name
		if len(closers) > 0 {
			expectedCloser = "@" + closers[0]
		}
		res.diagnostics = append(res.diagnostics, Diagnostic{
			Range:    ByteOffsetsToRange(text, frame.startOff, frame.endNameOff),
			Severity: DiagnosticSeverityError,
			Code:     "RAWGO_UNCLOSED_DIRECTIVE",
			Source:   "rawgo-lsp",
			Message:  fmt.Sprintf("unclosed `@%s` directive (missing `%s`)", frame.name, expectedCloser),
		})
	}

	// 4. Validate extracted references against WorkspaceIndex & DocumentStore
	validateBladeRefs(ac, &res)

	return res
}

func isBlockOpeningInstance(dirName string, hasParens bool, text string, argsStart, argsEnd int) bool {
	if dirName == "php" {
		// `@php($x = 1)` is inline; `@php` without parens opens a block closed by `@endphp`.
		return !hasParens
	}
	if dirName == "empty" {
		// `@empty($var)` with parens opens a block closed by `@endempty`;
		// `@empty` without parens is a branch clause inside `@forelse`.
		return hasParens
	}
	if dirName == "section" && hasParens {
		// `@section('title', 'Home')` with >=2 top-level arguments is inline self-closing!
		if countTopLevelCommaArgs(text[argsStart:argsEnd]) >= 2 {
			return false
		}
		return true
	}
	_, ok := bladeBlockOpeners[dirName]
	return ok
}

func countTopLevelCommaArgs(s string) int {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0
	}
	count := 1
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				count++
			}
		}
	}
	return count
}

func scanDirectiveArgs(
	dirName, text string,
	argsStart, argsEnd int,
	dirTokenStart, dirTokenEnd int,
	res *bladeScanResult,
) string {
	firstLit, litValStart, litValEnd, litQuoteStart, litQuoteEnd, hasFirstLit := extractNthTopLevelStringArg(text, argsStart, argsEnd, 0)

	switch dirName {
	case "include", "each":
		if hasFirstLit {
			res.refs = append(res.refs, bladeRef{
				kind:       refViewInclude,
				value:      firstLit,
				valueStart: litValStart,
				valueEnd:   litValEnd,
				tokenStart: litQuoteStart,
				tokenEnd:   litQuoteEnd,
			})
			res.symbols = append(res.symbols, DocumentSymbol{
				Name:           "@include(" + firstLit + ")",
				Detail:         "partial include",
				Kind:           SymbolKindFile,
				Range:          ByteOffsetsToRange(text, dirTokenStart, dirTokenEnd),
				SelectionRange: ByteOffsetsToRange(text, litValStart, litValEnd),
			})
		}
	case "includeIf":
		if hasFirstLit {
			res.refs = append(res.refs, bladeRef{
				kind:       refViewIncludeOptional,
				value:      firstLit,
				valueStart: litValStart,
				valueEnd:   litValEnd,
				tokenStart: litQuoteStart,
				tokenEnd:   litQuoteEnd,
			})
		}
	case "includeWhen", "includeUnless":
		if v2, vs2, ve2, qs2, qe2, ok2 := extractNthTopLevelStringArg(text, argsStart, argsEnd, 1); ok2 {
			res.refs = append(res.refs, bladeRef{
				kind:       refViewInclude,
				value:      v2,
				valueStart: vs2,
				valueEnd:   ve2,
				tokenStart: qs2,
				tokenEnd:   qe2,
			})
		}
	case "extends":
		if hasFirstLit {
			res.refs = append(res.refs, bladeRef{
				kind:       refViewExtends,
				value:      firstLit,
				valueStart: litValStart,
				valueEnd:   litValEnd,
				tokenStart: litQuoteStart,
				tokenEnd:   litQuoteEnd,
			})
			res.symbols = append(res.symbols, DocumentSymbol{
				Name:           "@extends(" + firstLit + ")",
				Detail:         "layout inheritance",
				Kind:           SymbolKindModule,
				Range:          ByteOffsetsToRange(text, dirTokenStart, dirTokenEnd),
				SelectionRange: ByteOffsetsToRange(text, litValStart, litValEnd),
			})
		}
	case "live", "livewire":
		if hasFirstLit {
			res.refs = append(res.refs, bladeRef{
				kind:       refLiveComponent,
				value:      firstLit,
				valueStart: litValStart,
				valueEnd:   litValEnd,
				tokenStart: litQuoteStart,
				tokenEnd:   litQuoteEnd,
			})
			res.symbols = append(res.symbols, DocumentSymbol{
				Name:           "@live(" + firstLit + ")",
				Detail:         "live component",
				Kind:           SymbolKindStruct,
				Range:          ByteOffsetsToRange(text, dirTokenStart, dirTokenEnd),
				SelectionRange: ByteOffsetsToRange(text, litValStart, litValEnd),
			})
		} else {
			res.diagnostics = append(res.diagnostics, Diagnostic{
				Range:    ByteOffsetsToRange(text, dirTokenStart, dirTokenEnd),
				Severity: DiagnosticSeverityError,
				Code:     "RAWGO_MALFORMED_DIRECTIVE",
				Source:   "rawgo-lsp",
				Message:  "`@live(...)` requires a non-empty component name string literal",
			})
		}
	case "lang", "choice":
		if hasFirstLit {
			res.refs = append(res.refs, bladeRef{
				kind:       refI18nKey,
				value:      firstLit,
				valueStart: litValStart,
				valueEnd:   litValEnd,
				tokenStart: litQuoteStart,
				tokenEnd:   litQuoteEnd,
			})
		}
	case "section":
		if countTopLevelCommaArgs(text[argsStart:argsEnd]) >= 2 && hasFirstLit {
			res.symbols = append(res.symbols, DocumentSymbol{
				Name:           "@section(" + firstLit + ")",
				Detail:         "inline section",
				Kind:           SymbolKindProperty,
				Range:          ByteOffsetsToRange(text, dirTokenStart, dirTokenEnd),
				SelectionRange: ByteOffsetsToRange(text, litValStart, litValEnd),
			})
		}
	}

	// Also scan inside directive argument expressions for nested `route('...')`, `url('...')`, `t('...')`!
	scanExpressionCalls(text, argsStart, argsEnd, res)
	return firstLit
}

func scanExpressionCalls(text string, start, end int, res *bladeScanResult) {
	i := start
	var quote byte
	for i < end {
		c := text[i]
		if quote != 0 {
			if c == '\\' && i+1 < end {
				i += 2
				continue
			}
			if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			i++
			continue
		}
		if isIdentChar(c, true) && (i == start || (!isIdentChar(text[i-1], false) && text[i-1] != '.' && text[i-1] != '>')) {
			idEnd := i + 1
			for idEnd < end && isIdentChar(text[idEnd], false) {
				idEnd++
			}
			fnName := text[i:idEnd]
			ws := idEnd
			for ws < end && (text[ws] == ' ' || text[ws] == '\t' || text[ws] == '\r' || text[ws] == '\n') {
				ws++
			}
			if ws < end && text[ws] == '(' {
				closeP := findMatchingParenBounded(text, ws, end)
				if closeP > ws {
					switch fnName {
					case "route":
						if val, vs, ve, qs, qe, ok := extractNthTopLevelStringArg(text, ws+1, closeP, 0); ok {
							res.refs = append(res.refs, bladeRef{
								kind:       refRoute,
								value:      val,
								valueStart: vs,
								valueEnd:   ve,
								tokenStart: qs,
								tokenEnd:   qe,
							})
						}
					case "url":
						if val, vs, ve, qs, qe, ok := extractNthTopLevelStringArg(text, ws+1, closeP, 0); ok {
							res.refs = append(res.refs, bladeRef{
								kind:       refURL,
								value:      val,
								valueStart: vs,
								valueEnd:   ve,
								tokenStart: qs,
								tokenEnd:   qe,
							})
						}
					case "t", "trans", "__":
						if val, vs, ve, qs, qe, ok := extractNthTopLevelStringArg(text, ws+1, closeP, 0); ok {
							res.refs = append(res.refs, bladeRef{
								kind:       refI18nKey,
								value:      val,
								valueStart: vs,
								valueEnd:   ve,
								tokenStart: qs,
								tokenEnd:   qe,
							})
						}
					}
				}
			} else if ws > idEnd && ws < end && (text[ws] == '"' || text[ws] == '\'') {
				// Support Go html/template space-separated syntax: {{ route "orders.show" "id" "42" }}
				q := text[ws]
				qs := ws
				vs := ws + 1
				ve := vs
				for ve < end && text[ve] != q {
					if text[ve] == '\\' && ve+1 < end {
						ve += 2
						continue
					}
					ve++
				}
				if ve < end && text[ve] == q {
					qe := ve + 1
					val := text[vs:ve]
					switch fnName {
					case "route":
						res.refs = append(res.refs, bladeRef{
							kind:       refRoute,
							value:      val,
							valueStart: vs,
							valueEnd:   ve,
							tokenStart: qs,
							tokenEnd:   qe,
						})
					case "url":
						res.refs = append(res.refs, bladeRef{
							kind:       refURL,
							value:      val,
							valueStart: vs,
							valueEnd:   ve,
							tokenStart: qs,
							tokenEnd:   qe,
						})
					case "t", "trans", "__":
						res.refs = append(res.refs, bladeRef{
							kind:       refI18nKey,
							value:      val,
							valueStart: vs,
							valueEnd:   ve,
							tokenStart: qs,
							tokenEnd:   qe,
						})
					}
					i = qe
					continue
				}
			}
			i = idEnd
			continue
		}
		i++
	}
}

type htmlElemFrame struct {
	tag      string
	compName string
	startOff int
}

func scanHTMLLiveAttributes(text string, res *bladeScanResult) ([]liveCompScope, string) {
	var scopes []liveCompScope
	var elemStack []htmlElemFrame
	var pendingActions []int // indices into res.refs needing fallback if component appears on same tag

	voidTags := map[string]bool{
		"area": true, "base": true, "br": true, "col": true, "embed": true,
		"hr": true, "img": true, "input": true, "link": true, "meta": true,
		"param": true, "source": true, "track": true, "wbr": true,
	}

	var firstComp string
	compCount := 0

	i := 0
	for i < len(text) {
		if strings.HasPrefix(text[i:], "<!--") {
			if end := strings.Index(text[i+4:], "-->"); end >= 0 {
				i += 4 + end + 3
				continue
			}
			break
		}
		if strings.HasPrefix(text[i:], "{{--") {
			if end := strings.Index(text[i+4:], "--}}"); end >= 0 {
				i += 4 + end + 4
				continue
			}
			break
		}
		if text[i] != '<' || i+1 >= len(text) {
			i++
			continue
		}

		// Closing HTML tag `</div ...>`
		if text[i+1] == '/' {
			nameStart := i + 2
			nameEnd := nameStart
			for nameEnd < len(text) && (unicode.IsLetter(rune(text[nameEnd])) || unicode.IsDigit(rune(text[nameEnd])) || text[nameEnd] == '-' || text[nameEnd] == ':') {
				nameEnd++
			}
			closeTag := strings.ToLower(text[nameStart:nameEnd])
			gt := strings.IndexByte(text[nameEnd:], '>')
			tagEnd := len(text)
			if gt >= 0 {
				tagEnd = nameEnd + gt + 1
			}
			if closeTag != "" {
				for idx := len(elemStack) - 1; idx >= 0; idx-- {
					if elemStack[idx].tag == closeTag {
						for k := len(elemStack) - 1; k >= idx; k-- {
							if elemStack[k].compName != "" {
								scopes = append(scopes, liveCompScope{
									compName: elemStack[k].compName,
									startOff: elemStack[k].startOff,
									endOff:   tagEnd,
								})
							}
						}
						elemStack = elemStack[:idx]
						break
					}
				}
			}
			i = tagEnd
			continue
		}

		// Opening HTML tag `<tag ...>`
		if !unicode.IsLetter(rune(text[i+1])) {
			i++
			continue
		}
		tagStart := i
		nameStart := i + 1
		nameEnd := nameStart
		for nameEnd < len(text) && (unicode.IsLetter(rune(text[nameEnd])) || unicode.IsDigit(rune(text[nameEnd])) || text[nameEnd] == '-' || text[nameEnd] == ':') {
			nameEnd++
		}
		tagName := strings.ToLower(text[nameStart:nameEnd])
		tagEnd, selfClosing := findHTMLTagEnd(text, nameEnd)
		if tagEnd < 0 {
			i = nameEnd
			continue
		}

		// Parse attributes inside text[nameEnd:tagEnd]
		attrs := parseHTMLTagAttributes(text, nameEnd, tagEnd)
		var thisTagComp string
		pendingActions = pendingActions[:0]

		for _, attr := range attrs {
			lowerAttr := strings.ToLower(attr.name)
			switch {
			case lowerAttr == "data-live-component" || lowerAttr == "rawgo:component" || lowerAttr == "rawgo:live":
				thisTagComp = attr.value
				if firstComp == "" {
					firstComp = attr.value
				}
				compCount++
				res.refs = append(res.refs, bladeRef{
					kind:       refLiveComponent,
					value:      attr.value,
					valueStart: attr.valStart,
					valueEnd:   attr.valEnd,
					tokenStart: attr.quoteStart,
					tokenEnd:   attr.quoteEnd,
				})
				res.symbols = append(res.symbols, DocumentSymbol{
					Name:           fmt.Sprintf("<%s %s=%q>", tagName, attr.name, attr.value),
					Detail:         "live component boundary",
					Kind:           SymbolKindStruct,
					Range:          ByteOffsetsToRange(text, tagStart, tagEnd),
					SelectionRange: ByteOffsetsToRange(text, attr.valStart, attr.valEnd),
				})
			case isLiveActionAttrName(lowerAttr):
				actName, idRelStart, idRelEnd := parseActionIdentifierSpan(attr.value)
				enclosing := currentStackLiveComponent(elemStack)
				refIdx := len(res.refs)
				res.refs = append(res.refs, bladeRef{
					kind:          refLiveAction,
					value:         actName,
					enclosingComp: enclosing,
					valueStart:    attr.valStart + idRelStart,
					valueEnd:      attr.valStart + idRelEnd,
					tokenStart:    attr.quoteStart,
					tokenEnd:      attr.quoteEnd,
				})
				pendingActions = append(pendingActions, refIdx)
			}
		}

		// If `data-live-component` and `data-live-action` are on the SAME element, bind to `thisTagComp`!
		if thisTagComp != "" {
			for _, refIdx := range pendingActions {
				res.refs[refIdx].enclosingComp = thisTagComp
			}
		}

		if selfClosing || voidTags[tagName] {
			if thisTagComp != "" {
				scopes = append(scopes, liveCompScope{
					compName: thisTagComp,
					startOff: tagStart,
					endOff:   tagEnd,
				})
			}
		} else {
			elemStack = append(elemStack, htmlElemFrame{
				tag:      tagName,
				compName: thisTagComp,
				startOff: tagStart,
			})
		}

		// Skip interior of <script>/<style> when tracking HTML structure
		if (tagName == "script" || tagName == "style") && !selfClosing {
			if closeIdx := findCaseInsensitiveCloseTag(text, tagEnd, tagName); closeIdx >= 0 {
				elemStack = elemStack[:len(elemStack)-1]
				i = closeIdx
				continue
			}
		}

		i = tagEnd
	}

	// Any still-open element scopes extend to EOF
	for k := len(elemStack) - 1; k >= 0; k-- {
		if elemStack[k].compName != "" {
			scopes = append(scopes, liveCompScope{
				compName: elemStack[k].compName,
				startOff: elemStack[k].startOff,
				endOff:   len(text),
			})
		}
	}

	// If a template has exactly one Live component (e.g. partial fragment rendered inside it),
	// bind unscoped `data-live-action` attributes to that single component.
	if compCount == 1 && firstComp != "" {
		for idx := range res.refs {
			if res.refs[idx].kind == refLiveAction && res.refs[idx].enclosingComp == "" {
				res.refs[idx].enclosingComp = firstComp
			}
		}
	}

	return scopes, firstComp
}

func currentStackLiveComponent(stack []htmlElemFrame) string {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].compName != "" {
			return stack[i].compName
		}
	}
	return ""
}

func enclosingLiveComponentAtOffset(scopes []liveCompScope, offset int) string {
	best := ""
	bestSpan := int(^uint(0) >> 1)
	for _, sc := range scopes {
		if offset >= sc.startOff && offset <= sc.endOff {
			span := sc.endOff - sc.startOff
			if span <= bestSpan {
				bestSpan = span
				best = sc.compName
			}
		}
	}
	return best
}

func isLiveActionAttrName(lowerAttr string) bool {
	switch lowerAttr {
	case "data-live-action", "rawgo:action", "rawgo:click", "rawgo:submit",
		"rawgo:change", "rawgo:input", "rawgo:keydown", "rawgo:keyup", "rawgo:blur", "rawgo:focus":
		return true
	}
	return false
}

func parseActionIdentifierSpan(raw string) (name string, start, end int) {
	start = 0
	for start < len(raw) && unicode.IsSpace(rune(raw[start])) {
		start++
	}
	end = len(raw)
	if paren := strings.IndexByte(raw[start:], '('); paren > 0 {
		end = start + paren
	}
	for end > start && unicode.IsSpace(rune(raw[end-1])) {
		end--
	}
	return raw[start:end], start, end
}

func cleanActionIdentifier(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if paren := strings.IndexByte(trimmed, '('); paren > 0 {
		trimmed = strings.TrimSpace(trimmed[:paren])
	}
	return trimmed
}

type htmlAttrSpan struct {
	name       string
	value      string
	valStart   int
	valEnd     int
	quoteStart int
	quoteEnd   int
}

func findHTMLTagEnd(text string, from int) (int, bool) {
	i := from
	var quote byte
	for i < len(text) {
		// Skip Blade `{{ ... }}` inside HTML opening tags
		if quote == 0 && strings.HasPrefix(text[i:], "{{") {
			if rel := findClosingDelimiterOutsideQuotes(text[i+2:], "}}"); rel >= 0 {
				i += 2 + rel + 2
				continue
			}
		}
		c := text[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			i++
			continue
		}
		if c == '>' {
			selfClosing := i > from && text[i-1] == '/'
			return i + 1, selfClosing
		}
		i++
	}
	return -1, false
}

func parseHTMLTagAttributes(text string, from, tagEnd int) []htmlAttrSpan {
	var attrs []htmlAttrSpan
	limit := tagEnd - 1 // exclude '>'
	i := from
	for i < limit {
		for i < limit && (unicode.IsSpace(rune(text[i])) || text[i] == '/') {
			i++
		}
		if i >= limit {
			break
		}
		// Skip Blade directives/interpolations inside tag attributes
		if strings.HasPrefix(text[i:], "{{") {
			if rel := findClosingDelimiterOutsideQuotes(text[i+2:], "}}"); rel >= 0 {
				i += 2 + rel + 2
				continue
			}
			break
		}
		if text[i] == '@' {
			i++
			for i < limit && isIdentChar(text[i], false) {
				i++
			}
			if i < limit && text[i] == '(' {
				if cp := findMatchingParenBounded(text, i, limit); cp > i {
					i = cp + 1
				}
			}
			continue
		}

		nameStart := i
		for i < limit && !unicode.IsSpace(rune(text[i])) && text[i] != '=' && text[i] != '>' && text[i] != '/' {
			i++
		}
		if i == nameStart {
			i++
			continue
		}
		attrName := text[nameStart:i]
		for i < limit && unicode.IsSpace(rune(text[i])) {
			i++
		}
		if i >= limit || text[i] != '=' {
			continue
		}
		i++ // skip '='
		for i < limit && unicode.IsSpace(rune(text[i])) {
			i++
		}
		if i >= limit {
			break
		}
		if text[i] == '"' || text[i] == '\'' {
			q := text[i]
			qStart := i
			i++
			vStart := i
			for i < limit && text[i] != q {
				i++
			}
			vEnd := i
			qEnd := i
			if i < limit && text[i] == q {
				i++
				qEnd = i
			}
			attrs = append(attrs, htmlAttrSpan{
				name:       attrName,
				value:      text[vStart:vEnd],
				valStart:   vStart,
				valEnd:     vEnd,
				quoteStart: qStart,
				quoteEnd:   qEnd,
			})
		} else {
			vStart := i
			for i < limit && !unicode.IsSpace(rune(text[i])) && text[i] != '>' {
				i++
			}
			vEnd := i
			attrs = append(attrs, htmlAttrSpan{
				name:       attrName,
				value:      text[vStart:vEnd],
				valStart:   vStart,
				valEnd:     vEnd,
				quoteStart: vStart,
				quoteEnd:   vEnd,
			})
		}
	}
	return attrs
}

func validateBladeRefs(ac AnalysisContext, res *bladeScanResult) {
	idx := ac.Index
	if idx == nil {
		return
	}
	text := ac.Document.Text
	indexed := idx.IsIndexed()
	hasRoutes := indexed || len(idx.Routes()) > 0
	hasLive := indexed || len(idx.LiveComponents()) > 0
	hasViews := indexed || len(idx.Views()) > 0
	hasI18n := idx.HasTranslations()

	for _, ref := range res.refs {
		valRng := ByteOffsetsToRange(text, ref.valueStart, ref.valueEnd)
		// Skip dynamic Blade interpolations inside HTML attributes such as `{{ $action }}`
		if strings.Contains(ref.value, "{{") || strings.Contains(ref.value, "$") {
			continue
		}

		switch ref.kind {
		case refRoute:
			if !hasRoutes {
				continue
			}
			if _, ok := idx.LookupRoute(ref.value); !ok {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    valRng,
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNKNOWN_ROUTE",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("unknown HTTP route %q (no matching registered Go route)", ref.value),
				})
			}

		case refURL:
			if !hasRoutes {
				continue
			}
			v := strings.TrimSpace(ref.value)
			if v == "" || strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") ||
				strings.HasPrefix(v, "mailto:") || strings.HasPrefix(v, "tel:") ||
				strings.HasPrefix(v, "#") || strings.HasPrefix(v, "//") {
				continue
			}
			if strings.HasPrefix(v, "/") {
				if len(idx.Routes()) > 0 {
					if _, ok := idx.MatchRoutePath(v); !ok {
						res.diagnostics = append(res.diagnostics, Diagnostic{
							Range:    valRng,
							Severity: DiagnosticSeverityWarning,
							Code:     "RAWGO_UNKNOWN_URL",
							Source:   "rawgo-lsp",
							Message:  fmt.Sprintf("URL %q does not match any indexed Go HTTP route pattern", v),
						})
					}
				}
			} else {
				if _, ok := idx.LookupRoute(v); !ok {
					res.diagnostics = append(res.diagnostics, Diagnostic{
						Range:    valRng,
						Severity: DiagnosticSeverityWarning,
						Code:     "RAWGO_UNKNOWN_ROUTE",
						Source:   "rawgo-lsp",
						Message:  fmt.Sprintf("unknown route or URL target %q", v),
					})
				}
			}

		case refViewInclude, refViewExtends:
			if !hasViews {
				continue
			}
			if _, ok := resolveTemplateTarget(ref.value, ac); !ok {
				kindLabel := "partial view"
				if ref.kind == refViewExtends {
					kindLabel = "layout view"
				}
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    valRng,
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_MISSING_VIEW",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("%s %q does not exist in workspace", kindLabel, ref.value),
				})
			}

		case refLiveComponent:
			if !hasLive {
				continue
			}
			if _, ok := idx.LookupLiveComponent(ref.value); !ok {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    valRng,
					Severity: DiagnosticSeverityError,
					Code:     "RAWGO_UNKNOWN_LIVE_COMPONENT",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("unknown Live component %q (no Go struct implementing Mount/Action/Render matches)", ref.value),
				})
			}

		case refLiveAction:
			if !hasLive || strings.TrimSpace(ref.value) == "" {
				continue
			}
			if ref.enclosingComp != "" {
				comp, okC := idx.LookupLiveComponent(ref.enclosingComp)
				if !okC {
					// Enclosing component already reported RAWGO_UNKNOWN_LIVE_COMPONENT.
					continue
				}
				if _, okA := idx.LookupLiveAction(ref.enclosingComp, ref.value); !okA {
					res.diagnostics = append(res.diagnostics, Diagnostic{
						Range:    valRng,
						Severity: DiagnosticSeverityError,
						Code:     "RAWGO_UNKNOWN_LIVE_ACTION",
						Source:   "rawgo-lsp",
						Message:  fmt.Sprintf("Live component %q (%s) has no action %q", comp.Name, comp.StructName, ref.value),
					})
				}
			} else if len(idx.LiveComponents()) > 0 {
				if matches := idx.FindLiveActionsByName(ref.value); len(matches) == 0 {
					res.diagnostics = append(res.diagnostics, Diagnostic{
						Range:    valRng,
						Severity: DiagnosticSeverityError,
						Code:     "RAWGO_UNKNOWN_LIVE_ACTION",
						Source:   "rawgo-lsp",
						Message:  fmt.Sprintf("unknown Live action %q across indexed Live components", ref.value),
					})
				}
			}

		case refI18nKey:
			if !hasI18n {
				continue
			}
			if _, ok := idx.LookupTranslation(ref.value); !ok {
				res.diagnostics = append(res.diagnostics, Diagnostic{
					Range:    valRng,
					Severity: DiagnosticSeverityWarning,
					Code:     "RAWGO_MISSING_I18N_KEY",
					Source:   "rawgo-lsp",
					Message:  fmt.Sprintf("missing i18n translation key %q", ref.value),
				})
			}
		}
	}
}

func resolveTemplateTarget(logicalName string, ac AnalysisContext) (DocumentURI, bool) {
	if ac.Index != nil {
		if v, ok := ac.Index.ResolveView(logicalName); ok {
			return v.URI, true
		}
	}
	norm := normalizeLogicalViewRef(logicalName)
	if norm == "" {
		return "", false
	}
	if ac.Store != nil {
		for _, openDoc := range ac.Store.All() {
			if !isBladeOrHTMLDocument(openDoc) {
				continue
			}
			root := ""
			if ac.Index != nil {
				root = ac.Index.RootDir()
			}
			if p, err := URIToPath(openDoc.URI); err == nil {
				vs := buildViewSymbol(root, p, openDoc.URI)
				for _, alias := range viewAliases(vs) {
					if alias == norm || alias == "partials/"+norm || alias == "layouts/"+norm {
						return openDoc.URI, true
					}
				}
			}
		}
	}
	return "", false
}

// --- Completion, Hover, Definition for Blade / RawGo Templates ---

func completeBladeDocument(ac AnalysisContext, params CompletionParams) []CompletionItem {
	text := ac.Document.Text
	offset, err := PositionToByteOffset(text, params.Position)
	if err != nil {
		return nil
	}

	idx := ac.Index
	ctxKind, prefix, compScope := detectBladeCompletionContext(text, offset)

	switch ctxKind {
	case "route":
		if idx == nil {
			return nil
		}
		var items []CompletionItem
		for _, rt := range idx.Routes() {
			if rt.Name == "" || !strings.HasPrefix(rt.Name, prefix) {
				continue
			}
			items = append(items, CompletionItem{
				Label:      rt.Name,
				Kind:       CompletionItemKindReference,
				Detail:     fmt.Sprintf("%s %s", rt.Method, rt.Path),
				InsertText: rt.Name,
				Documentation: &MarkupContent{
					Kind:  MarkupKindMarkdown,
					Value: formatRouteMarkdown(rt),
				},
			})
		}
		return items

	case "view":
		if idx == nil {
			return nil
		}
		var items []CompletionItem
		for _, v := range idx.Views() {
			if !strings.HasPrefix(v.DotName, prefix) && !strings.HasPrefix(v.LogicalName, prefix) {
				continue
			}
			items = append(items, CompletionItem{
				Label:      v.DotName,
				Kind:       CompletionItemKindFile,
				Detail:     v.RelPath,
				InsertText: v.DotName,
			})
		}
		return items

	case "live-component":
		if idx == nil {
			return nil
		}
		var items []CompletionItem
		for _, comp := range idx.LiveComponents() {
			if strings.HasPrefix(comp.Name, prefix) {
				items = append(items, CompletionItem{
					Label:      comp.Name,
					Kind:       CompletionItemKindClass,
					Detail:     fmt.Sprintf("struct %s (%d actions)", comp.StructName, len(comp.Actions)),
					InsertText: comp.Name,
					Documentation: &MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: formatLiveComponentMarkdown(comp),
					},
				})
			}
			if comp.StructName != comp.Name && strings.HasPrefix(comp.StructName, prefix) {
				items = append(items, CompletionItem{
					Label:      comp.StructName,
					Kind:       CompletionItemKindStruct,
					Detail:     fmt.Sprintf("live component (%s)", comp.Name),
					InsertText: comp.StructName,
					Documentation: &MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: formatLiveComponentMarkdown(comp),
					},
				})
			}
		}
		return items

	case "live-action":
		if idx == nil {
			return nil
		}
		var items []CompletionItem
		var candidates []LiveActionSymbol
		if compScope != "" {
			if comp, ok := idx.LookupLiveComponent(compScope); ok {
				candidates = comp.Actions
			}
		}
		if len(candidates) == 0 {
			for _, comp := range idx.LiveComponents() {
				candidates = append(candidates, comp.Actions...)
			}
		}
		seen := make(map[string]bool)
		for _, act := range candidates {
			if seen[act.Name] || !strings.HasPrefix(act.Name, prefix) {
				continue
			}
			seen[act.Name] = true
			items = append(items, CompletionItem{
				Label:      act.Name,
				Kind:       CompletionItemKindEvent,
				Detail:     fmt.Sprintf("%s action (%s)", act.StructName, shortLocDisplay(act.URI, act.Line)),
				InsertText: act.Name,
				Documentation: &MarkupContent{
					Kind:  MarkupKindMarkdown,
					Value: formatLiveActionMarkdown(act),
				},
			})
		}
		return items

	case "i18n":
		if idx == nil {
			return nil
		}
		var items []CompletionItem
		for _, key := range idx.TranslationKeys() {
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			entries, _ := idx.LookupTranslation(key)
			preview := ""
			if len(entries) > 0 {
				preview = fmt.Sprintf("[%s] %s", entries[0].Locale, entries[0].Value)
			}
			items = append(items, CompletionItem{
				Label:      key,
				Kind:       CompletionItemKindValue,
				Detail:     preview,
				InsertText: key,
				Documentation: &MarkupContent{
					Kind:  MarkupKindMarkdown,
					Value: formatTranslationMarkdown(key, entries),
				},
			})
		}
		return items

	case "directive":
		names := make([]string, 0, len(knownBladeDirectives))
		for name := range knownBladeDirectives {
			if strings.HasPrefix(name, prefix) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		items := make([]CompletionItem, 0, len(names))
		for _, name := range names {
			doc := knownBladeDirectives[name]
			// Note: `@` was already typed right before `prefix`, so InsertText inserts `name`
			// when replacing after `@`, while Label displays `@name` clearly!
			startPos := ByteOffsetToPosition(text, offset-len(prefix)-1)
			endPos := params.Position
			label := "@" + name
			items = append(items, CompletionItem{
				Label:      label,
				Kind:       CompletionItemKindKeyword,
				Detail:     "Blade / RawGo directive",
				FilterText: label,
				InsertText: name,
				TextEdit: &TextEdit{
					Range:   Range{Start: startPos, End: endPos},
					NewText: label,
				},
				Documentation: &MarkupContent{
					Kind:  MarkupKindMarkdown,
					Value: doc,
				},
			})
		}
		return items
	}

	return nil
}

func detectBladeCompletionContext(text string, offset int) (ctxKind, prefix, compScope string) {
	lineStart := offset
	for lineStart > 0 && text[lineStart-1] != '\n' && text[lineStart-1] != '\r' {
		lineStart--
	}
	before := text[lineStart:offset]

	// 1. Check HTML attributes: data-live-component="..., rawgo:component="..., data-live-action="..., rawgo:click="...
	for _, compAttr := range []string{"data-live-component", "rawgo:component", "rawgo:live"} {
		if pfx, ok := matchOpenAttributePrefix(before, compAttr); ok {
			return "live-component", pfx, ""
		}
	}
	for _, actAttr := range []string{"data-live-action", "rawgo:action", "rawgo:click", "rawgo:submit", "rawgo:change", "rawgo:input", "rawgo:keydown"} {
		if pfx, ok := matchOpenAttributePrefix(before, actAttr); ok {
			var dummy bladeScanResult
			scopes, _ := scanHTMLLiveAttributes(text, &dummy)
			enclosing := enclosingLiveComponentAtOffset(scopes, offset)
			return "live-action", pfx, enclosing
		}
	}

	// 2. Check function/directive string call prefixes: route('..., url('..., t('..., @lang('..., @include('..., @extends('..., @live('...
	if callName, pfx, ok := matchOpenCallStringPrefix(before); ok {
		switch callName {
		case "route", "url":
			return "route", pfx, ""
		case "t", "trans", "__", "@lang", "@choice":
			return "i18n", pfx, ""
		case "@include", "@includeIf", "@extends", "@each":
			return "view", pfx, ""
		case "@live", "@livewire":
			return "live-component", pfx, ""
		}
	}

	// 3. Check `@directive` prefix
	idx := len(before)
	for idx > 0 && isIdentChar(before[idx-1], false) {
		idx--
	}
	if idx > 0 && before[idx-1] == '@' {
		atPos := lineStart + idx - 1
		if !isPrecededByWordOrEmailChar(text, atPos) && !(atPos > 0 && text[atPos-1] == '@') {
			return "directive", before[idx:], ""
		}
	}

	return "", "", ""
}

func matchOpenAttributePrefix(before, attrName string) (string, bool) {
	lower := strings.ToLower(before)
	target := strings.ToLower(attrName)
	pos := strings.LastIndex(lower, target)
	if pos < 0 {
		return "", false
	}
	rest := before[pos+len(target):]
	rest = strings.TrimLeft(rest, " \t")
	if len(rest) == 0 || rest[0] != '=' {
		return "", false
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	if len(rest) == 0 || (rest[0] != '"' && rest[0] != '\'') {
		return "", false
	}
	q := rest[0]
	inside := rest[1:]
	if strings.IndexByte(inside, q) >= 0 {
		// Quote already closed before cursor
		return "", false
	}
	return inside, true
}

func matchOpenCallStringPrefix(before string) (callName, prefix string, ok bool) {
	// Walk backwards from end of `before` looking for an unclosed `'` or `"` preceded by `(` and an identifier/`@ident`.
	for qIdx := len(before) - 1; qIdx >= 0; qIdx-- {
		ch := before[qIdx]
		if ch != '\'' && ch != '"' {
			continue
		}
		prefix = before[qIdx+1:]
		// Ensure `prefix` has no unescaped matching quote
		if strings.IndexByte(prefix, ch) >= 0 {
			return "", "", false
		}
		p := qIdx - 1
		for p >= 0 && (before[p] == ' ' || before[p] == '\t') {
			p--
		}
		if p < 0 || before[p] != '(' {
			continue
		}
		p--
		for p >= 0 && (before[p] == ' ' || before[p] == '\t') {
			p--
		}
		idEnd := p + 1
		for p >= 0 && isIdentChar(before[p], false) {
			p--
		}
		if p+1 == idEnd {
			continue
		}
		name := before[p+1 : idEnd]
		if p >= 0 && before[p] == '@' {
			name = "@" + name
		}
		return name, prefix, true
	}
	return "", "", false
}

func hoverBladeDocument(ac AnalysisContext, params HoverParams) *Hover {
	if ac.Index == nil {
		return nil
	}
	scan := scanBladeDocument(ac)
	text := ac.Document.Text
	pos := params.Position

	for _, ref := range scan.refs {
		tokRng := ByteOffsetsToRange(text, ref.tokenStart, ref.tokenEnd)
		if !tokRng.Contains(pos) {
			continue
		}
		valRng := ByteOffsetsToRange(text, ref.valueStart, ref.valueEnd)

		switch ref.kind {
		case refRoute, refURL:
			if rt, ok := ac.Index.LookupRoute(ref.value); ok {
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: formatRouteMarkdown(rt),
					},
					Range: &valRng,
				}
			}
			if strings.HasPrefix(ref.value, "/") {
				if rt, ok := ac.Index.MatchRoutePath(ref.value); ok {
					return &Hover{
						Contents: MarkupContent{
							Kind:  MarkupKindMarkdown,
							Value: formatRouteMarkdown(rt),
						},
						Range: &valRng,
					}
				}
			}

		case refLiveComponent:
			if comp, ok := ac.Index.LookupLiveComponent(ref.value); ok {
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: formatLiveComponentMarkdown(comp),
					},
					Range: &valRng,
				}
			}

		case refLiveAction:
			if act, ok := ac.Index.LookupLiveAction(ref.enclosingComp, ref.value); ok {
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: formatLiveActionMarkdown(act),
					},
					Range: &valRng,
				}
			}

		case refI18nKey:
			if entries, ok := ac.Index.LookupTranslation(ref.value); ok {
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: formatTranslationMarkdown(ref.value, entries),
					},
					Range: &valRng,
				}
			}

		case refViewInclude, refViewIncludeOptional, refViewExtends:
			if uri, ok := resolveTemplateTarget(ref.value, ac); ok {
				p, err := URIToPath(uri)
				if err != nil {
					p = uri
				}
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: fmt.Sprintf("**Template View** `%s`\n\nFile: `%s`", ref.value, filepath.Base(p)),
					},
					Range: &valRng,
				}
			}

		case refDirective:
			if doc, ok := knownBladeDirectives[ref.value]; ok {
				return &Hover{
					Contents: MarkupContent{
						Kind:  MarkupKindMarkdown,
						Value: fmt.Sprintf("**Directive** `@%s`\n\n%s", ref.value, doc),
					},
					Range: &tokRng,
				}
			}
		}
	}
	return nil
}

func definitionBladeDocument(ac AnalysisContext, params DefinitionParams) []Location {
	if ac.Index == nil {
		return nil
	}
	scan := scanBladeDocument(ac)
	text := ac.Document.Text
	pos := params.Position

	for _, ref := range scan.refs {
		tokRng := ByteOffsetsToRange(text, ref.tokenStart, ref.tokenEnd)
		if !tokRng.Contains(pos) {
			continue
		}

		switch ref.kind {
		case refRoute, refURL:
			if rt, ok := ac.Index.LookupRoute(ref.value); ok {
				return []Location{{URI: rt.URI, Range: rt.SelectionRange}}
			}
			if strings.HasPrefix(ref.value, "/") {
				if rt, ok := ac.Index.MatchRoutePath(ref.value); ok {
					return []Location{{URI: rt.URI, Range: rt.SelectionRange}}
				}
			}

		case refViewInclude, refViewIncludeOptional, refViewExtends:
			if uri, ok := resolveTemplateTarget(ref.value, ac); ok {
				return []Location{{
					URI:   uri,
					Range: Range{Start: Position{Line: 0, Character: 0}, End: Position{Line: 0, Character: 0}},
				}}
			}

		case refLiveComponent:
			if comp, ok := ac.Index.LookupLiveComponent(ref.value); ok {
				return []Location{{URI: comp.URI, Range: comp.SelectionRange}}
			}

		case refLiveAction:
			if act, ok := ac.Index.LookupLiveAction(ref.enclosingComp, ref.value); ok {
				return []Location{{URI: act.URI, Range: act.SelectionRange}}
			}

		case refI18nKey:
			if entries, ok := ac.Index.LookupTranslation(ref.value); ok {
				var locs []Location
				for _, e := range entries {
					if e.URI != "" {
						locs = append(locs, Location{URI: e.URI, Range: e.SelectionRange})
					}
				}
				return locs
			}
		}
	}
	return nil
}

// --- Markdown Formatters ---

func shortLocDisplay(uri DocumentURI, line int) string {
	p, err := URIToPath(uri)
	if err != nil {
		return fmt.Sprintf("%s:%d", uri, line)
	}
	return fmt.Sprintf("%s:%d", filepath.Base(p), line)
}

func formatRouteMarkdown(rt RouteSymbol) string {
	var b strings.Builder
	if rt.Name != "" {
		fmt.Fprintf(&b, "**HTTP Route** `%s`\n\n", rt.Name)
	} else {
		b.WriteString("**HTTP Route**\n\n")
	}
	fmt.Fprintf(&b, "- **Endpoint**: `%s %s`\n", rt.Method, rt.Path)
	if rt.Handler != "" {
		fmt.Fprintf(&b, "- **Handler**: `%s`\n", rt.Handler)
	}
	fmt.Fprintf(&b, "- **Source**: `%s` (line %d, col %d)", shortLocDisplay(rt.URI, rt.Line), rt.Line, rt.Column)
	return b.String()
}

func formatLiveComponentMarkdown(comp LiveComponentSymbol) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Live Component** `%s` (`struct %s`)\n\n", comp.Name, comp.StructName)
	var hooks []string
	if comp.HasMount {
		hooks = append(hooks, "`Mount`")
	}
	if comp.HasAction {
		hooks = append(hooks, "`Action`")
	}
	if comp.HasRender {
		hooks = append(hooks, "`Render`")
	}
	if len(hooks) > 0 {
		fmt.Fprintf(&b, "- **Lifecycle**: %s\n", strings.Join(hooks, ", "))
	}
	fmt.Fprintf(&b, "- **Source**: `%s`\n", shortLocDisplay(comp.URI, comp.Line))
	if len(comp.Actions) > 0 {
		b.WriteString("- **Actions**:\n")
		for _, act := range comp.Actions {
			fmt.Fprintf(&b, "  - `%s` (`%s`)\n", act.Name, shortLocDisplay(act.URI, act.Line))
		}
	} else {
		b.WriteString("- **Actions**: *(none declared)*\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatLiveActionMarkdown(act LiveActionSymbol) string {
	return fmt.Sprintf("**Live Action** `%s`\n\n- **Component**: `%s` (`struct %s`)\n- **Switch Case**: `%s` (line %d, col %d)",
		act.Name, act.Component, act.StructName, shortLocDisplay(act.URI, act.Line), act.Line, act.Column)
}

func formatTranslationMarkdown(key string, entries []TranslationEntry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**i18n Key** `%s`\n\n", key)
	for _, e := range entries {
		fmt.Fprintf(&b, "- **`%s`**: %q\n", e.Locale, e.Value)
	}
	return strings.TrimRight(b.String(), "\n")
}

// --- Low-level Scanner Helpers ---

type byteInterval struct {
	start int
	end   int
}

func inByteIntervals(pos int, intervals []byteInterval) bool {
	for _, iv := range intervals {
		if pos >= iv.start && pos < iv.end {
			return true
		}
	}
	return false
}

func findScriptAndStyleRanges(text string) []byteInterval {
	var out []byteInterval
	lower := strings.ToLower(text)
	i := 0
	for i < len(lower) {
		var tag string
		if strings.HasPrefix(lower[i:], "<script") && (i+7 == len(lower) || unicode.IsSpace(rune(lower[i+7])) || lower[i+7] == '>' || lower[i+7] == '/') {
			tag = "script"
		} else if strings.HasPrefix(lower[i:], "<style") && (i+6 == len(lower) || unicode.IsSpace(rune(lower[i+6])) || lower[i+6] == '>' || lower[i+6] == '/') {
			tag = "style"
		}
		if tag == "" {
			i++
			continue
		}
		openEnd, selfClose := findHTMLTagEnd(text, i+1+len(tag))
		if openEnd < 0 {
			break
		}
		if selfClose {
			i = openEnd
			continue
		}
		closeNeedle := "</" + tag
		rel := strings.Index(lower[openEnd:], closeNeedle)
		if rel < 0 {
			out = append(out, byteInterval{start: openEnd, end: len(text)})
			break
		}
		closeStart := openEnd + rel
		out = append(out, byteInterval{start: openEnd, end: closeStart})
		gt := strings.IndexByte(lower[closeStart:], '>')
		if gt < 0 {
			break
		}
		i = closeStart + gt + 1
	}
	return out
}

func findCaseInsensitiveCloseTag(text string, from int, tag string) int {
	needle := "</" + strings.ToLower(tag)
	lower := strings.ToLower(text[from:])
	rel := strings.Index(lower, needle)
	if rel < 0 {
		return -1
	}
	gt := strings.IndexByte(lower[rel:], '>')
	if gt < 0 {
		return -1
	}
	return from + rel + gt + 1
}

func findClosingDelimiterOutsideQuotes(s, delim string) int {
	var quote byte
	for i := 0; i <= len(s)-len(delim); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if strings.HasPrefix(s[i:], delim) {
			return i
		}
	}
	return -1
}

func findMatchingParen(text string, openIdx int) int {
	return findMatchingParenBounded(text, openIdx, len(text))
}

func findMatchingParenBounded(text string, openIdx, limit int) int {
	if openIdx >= limit || text[openIdx] != '(' {
		return -1
	}
	depth := 1
	var quote byte
	for i := openIdx + 1; i < limit; i++ {
		c := text[i]
		if quote != 0 {
			if c == '\\' && i+1 < limit {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findDirectiveToken(text string, from int, name string) int {
	needle := "@" + name
	i := from
	for i <= len(text)-len(needle) {
		rel := strings.Index(text[i:], needle)
		if rel < 0 {
			return -1
		}
		pos := i + rel
		after := pos + len(needle)
		if !isPrecededByWordOrEmailChar(text, pos) && (after == len(text) || !isIdentChar(text[after], false)) {
			return pos
		}
		i = pos + 1
	}
	return -1
}

func isPrecededByWordOrEmailChar(text string, atIdx int) bool {
	if atIdx <= 0 {
		return false
	}
	prev := text[atIdx-1]
	return (prev >= 'a' && prev <= 'z') ||
		(prev >= 'A' && prev <= 'Z') ||
		(prev >= '0' && prev <= '9') ||
		prev == '_' || prev == '.' || prev == '-'
}

func isIdentChar(b byte, first bool) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' {
		return true
	}
	if !first && b >= '0' && b <= '9' {
		return true
	}
	return false
}

func extractNthTopLevelStringArg(text string, start, end, targetIdx int) (val string, valStart, valEnd, quoteStart, quoteEnd int, ok bool) {
	argIdx := 0
	depth := 0
	i := start
	for i < end {
		for i < end && unicode.IsSpace(rune(text[i])) {
			i++
		}
		if i >= end {
			break
		}
		if depth == 0 && argIdx == targetIdx && (text[i] == '\'' || text[i] == '"') {
			q := text[i]
			qStart := i
			i++
			vStart := i
			var unescaped strings.Builder
			closed := false
			for i < end {
				if text[i] == '\\' && i+1 < end {
					unescaped.WriteByte(text[i+1])
					i += 2
					continue
				}
				if text[i] == q {
					vEnd := i
					qEnd := i + 1
					return unescaped.String(), vStart, vEnd, qStart, qEnd, true
				}
				unescaped.WriteByte(text[i])
				i++
			}
			if !closed {
				return "", 0, 0, 0, 0, false
			}
		}

		// Advance past current token/nested group until top-level comma
		if text[i] == '\'' || text[i] == '"' {
			q := text[i]
			i++
			for i < end {
				if text[i] == '\\' && i+1 < end {
					i += 2
					continue
				}
				if text[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		switch text[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				argIdx++
			}
		}
		i++
	}
	return "", 0, 0, 0, 0, false
}
