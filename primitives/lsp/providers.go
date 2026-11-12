package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// AnalysisContext supplies document snapshot, workspace index, and open-buffer state
// to pluggable analyzers and intelligence providers.
type AnalysisContext struct {
	Document Document
	Index    *WorkspaceIndex
	Store    *DocumentStore
}

// Analyzer produces diagnostics for documents it supports.
// Standalone Go consumers can implement Analyzer to validate custom DSLs.
type Analyzer interface {
	Name() string
	Supports(doc Document) bool
	Analyze(ctx context.Context, ac AnalysisContext) ([]Diagnostic, error)
}

// CompletionProvider supplies autocomplete candidates for documents it supports.
type CompletionProvider interface {
	Supports(doc Document) bool
	Complete(ctx context.Context, ac AnalysisContext, params CompletionParams) ([]CompletionItem, error)
}

// HoverProvider supplies hover documentation for documents it supports.
type HoverProvider interface {
	Supports(doc Document) bool
	Hover(ctx context.Context, ac AnalysisContext, params HoverParams) (*Hover, error)
}

// DefinitionProvider resolves go-to-definition targets for documents it supports.
type DefinitionProvider interface {
	Supports(doc Document) bool
	Definition(ctx context.Context, ac AnalysisContext, params DefinitionParams) ([]Location, error)
}

// DocumentSymbolProvider extracts hierarchical document symbols for documents it supports.
type DocumentSymbolProvider interface {
	Supports(doc Document) bool
	DocumentSymbols(ctx context.Context, ac AnalysisContext) ([]DocumentSymbol, error)
}

// --- Built-in RawGo Providers ---

// BladeProvider implements Analyzer, CompletionProvider, HoverProvider,
// DefinitionProvider, and DocumentSymbolProvider for Blade / RawGo / HTML templates.
type BladeProvider struct{}

// NewBladeProvider returns the built-in Blade / RawGo / HTML template intelligence provider.
func NewBladeProvider() *BladeProvider {
	return &BladeProvider{}
}

func (p *BladeProvider) Name() string { return "rawgo-blade" }

func (p *BladeProvider) Supports(doc Document) bool {
	return isBladeOrHTMLDocument(doc)
}

func (p *BladeProvider) Analyze(_ context.Context, ac AnalysisContext) ([]Diagnostic, error) {
	scan := scanBladeDocument(ac)
	if scan.diagnostics == nil {
		return []Diagnostic{}, nil
	}
	return scan.diagnostics, nil
}

func (p *BladeProvider) Complete(_ context.Context, ac AnalysisContext, params CompletionParams) ([]CompletionItem, error) {
	return completeBladeDocument(ac, params), nil
}

func (p *BladeProvider) Hover(_ context.Context, ac AnalysisContext, params HoverParams) (*Hover, error) {
	return hoverBladeDocument(ac, params), nil
}

func (p *BladeProvider) Definition(_ context.Context, ac AnalysisContext, params DefinitionParams) ([]Location, error) {
	return definitionBladeDocument(ac, params), nil
}

func (p *BladeProvider) DocumentSymbols(_ context.Context, ac AnalysisContext) ([]DocumentSymbol, error) {
	scan := scanBladeDocument(ac)
	return scan.symbols, nil
}

// EnvProvider implements Analyzer, CompletionProvider, HoverProvider,
// DefinitionProvider, and DocumentSymbolProvider for `.env` and `.env.*` files.
type EnvProvider struct{}

// NewEnvProvider returns the built-in `.env` & `.env.example` schema intelligence provider.
func NewEnvProvider() *EnvProvider {
	return &EnvProvider{}
}

func (p *EnvProvider) Name() string { return "rawgo-dotenv" }

func (p *EnvProvider) Supports(doc Document) bool {
	return isEnvDocument(doc)
}

func (p *EnvProvider) Analyze(_ context.Context, ac AnalysisContext) ([]Diagnostic, error) {
	diags := analyzeEnvDocument(ac)
	if diags == nil {
		return []Diagnostic{}, nil
	}
	return diags, nil
}

func (p *EnvProvider) Complete(_ context.Context, ac AnalysisContext, params CompletionParams) ([]CompletionItem, error) {
	return completeEnvDocument(ac, params), nil
}

func (p *EnvProvider) Hover(_ context.Context, ac AnalysisContext, params HoverParams) (*Hover, error) {
	return hoverEnvDocument(ac, params), nil
}

func (p *EnvProvider) Definition(_ context.Context, ac AnalysisContext, params DefinitionParams) ([]Location, error) {
	return definitionEnvDocument(ac, params), nil
}

func (p *EnvProvider) DocumentSymbols(_ context.Context, ac AnalysisContext) ([]DocumentSymbol, error) {
	return envDocumentSymbols(ac.Document), nil
}

// GoSymbolProvider provides document symbols and hover metadata for indexed Go routes,
// Live components, and reusable operations inside `.go` files.
type GoSymbolProvider struct{}

// NewGoSymbolProvider returns the built-in Go route/Live/operation symbol & hover provider.
func NewGoSymbolProvider() *GoSymbolProvider {
	return &GoSymbolProvider{}
}

func (p *GoSymbolProvider) Supports(doc Document) bool {
	return strings.EqualFold(doc.LanguageID, "go") || strings.HasSuffix(strings.ToLower(doc.URI), ".go")
}

func (p *GoSymbolProvider) DocumentSymbols(_ context.Context, ac AnalysisContext) ([]DocumentSymbol, error) {
	return goDocumentSymbols(ac.Document, ac.Index), nil
}

func (p *GoSymbolProvider) Hover(_ context.Context, ac AnalysisContext, params HoverParams) (*Hover, error) {
	if ac.Index == nil {
		return nil, nil
	}
	pos := params.Position
	for _, rt := range ac.Index.Routes() {
		if rt.URI == ac.Document.URI && rt.Range.Contains(pos) {
			rng := rt.SelectionRange
			return &Hover{
				Contents: MarkupContent{Kind: MarkupKindMarkdown, Value: formatRouteMarkdown(rt)},
				Range:    &rng,
			}, nil
		}
	}
	for _, comp := range ac.Index.LiveComponents() {
		for _, act := range comp.Actions {
			if act.URI == ac.Document.URI && act.Range.Contains(pos) {
				rng := act.SelectionRange
				return &Hover{
					Contents: MarkupContent{Kind: MarkupKindMarkdown, Value: formatLiveActionMarkdown(act)},
					Range:    &rng,
				}, nil
			}
		}
		if comp.URI == ac.Document.URI && comp.SelectionRange.Contains(pos) {
			rng := comp.SelectionRange
			return &Hover{
				Contents: MarkupContent{Kind: MarkupKindMarkdown, Value: formatLiveComponentMarkdown(comp)},
				Range:    &rng,
			}, nil
		}
	}
	for _, op := range ac.Index.Operations() {
		if op.URI == ac.Document.URI && op.Range.Contains(pos) {
			rng := op.SelectionRange
			return &Hover{
				Contents: MarkupContent{
					Kind:  MarkupKindMarkdown,
					Value: fmt.Sprintf("**Reusable Operation** `%s`\n\nSource: `%s`", op.Name, shortLocDisplay(op.URI, op.Line)),
				},
				Range: &rng,
			}, nil
		}
	}
	return nil, nil
}

// I18nCatalogProvider validates JSON syntax and exposes document symbols for i18n JSON catalog files.
type I18nCatalogProvider struct{}

// NewI18nCatalogProvider returns the built-in i18n JSON catalog analyzer & symbol provider.
func NewI18nCatalogProvider() *I18nCatalogProvider {
	return &I18nCatalogProvider{}
}

func (p *I18nCatalogProvider) Name() string { return "rawgo-i18n-json" }

func (p *I18nCatalogProvider) Supports(doc Document) bool {
	if !strings.EqualFold(doc.LanguageID, "json") && !strings.HasSuffix(strings.ToLower(doc.URI), ".json") {
		return false
	}
	fsPath, err := URIToPath(doc.URI)
	if err != nil {
		return strings.HasSuffix(strings.ToLower(doc.URI), ".i18n.json")
	}
	return isI18nCatalogPath("", fsPath)
}

func (p *I18nCatalogProvider) Analyze(_ context.Context, ac AnalysisContext) ([]Diagnostic, error) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(ac.Document.Text), &raw); err != nil {
		pos := Position{Line: 0, Character: 0}
		if synErr, ok := err.(*json.SyntaxError); ok {
			pos = ByteOffsetToPosition(ac.Document.Text, int(synErr.Offset))
		}
		return []Diagnostic{{
			Range:    Range{Start: pos, End: pos},
			Severity: DiagnosticSeverityError,
			Code:     "RAWGO_I18N_INVALID_JSON",
			Source:   "rawgo-lsp",
			Message:  fmt.Sprintf("invalid i18n JSON catalog: %v", err),
		}}, nil
	}
	return []Diagnostic{}, nil
}

func (p *I18nCatalogProvider) DocumentSymbols(_ context.Context, ac AnalysisContext) ([]DocumentSymbol, error) {
	fsPath, _ := URIToPath(ac.Document.URI)
	root := ""
	if ac.Index != nil {
		root = ac.Index.RootDir()
	}
	entries := parseI18nCatalogFile(root, fsPath, ac.Document.URI, ac.Document.Text)
	syms := make([]DocumentSymbol, 0, len(entries))
	for _, e := range entries {
		syms = append(syms, DocumentSymbol{
			Name:           e.Key,
			Detail:         e.Value,
			Kind:           SymbolKindString,
			Range:          e.Range,
			SelectionRange: e.SelectionRange,
		})
	}
	return syms, nil
}
