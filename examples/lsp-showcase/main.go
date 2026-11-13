package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/lsp"
)

// ShowcaseReport captures the end-to-end artifacts produced by a live Content-Length
// LSP 3.17 session over a temporary full-stack workspace.
type ShowcaseReport struct {
	ServerName              string
	PositionEncoding        string
	IndexedRoutes           []lsp.RouteSymbol
	IndexedComponents       []lsp.LiveComponentSymbol
	IndexedOperations       []lsp.OperationSymbol
	BladeDiagnostics        []lsp.Diagnostic
	FixedBladeDiagnostics   []lsp.Diagnostic
	EnvDiagnostics          []lsp.Diagnostic
	RouteCompletions        []string
	ActionCompletions       []string
	EnvCompletions          []string
	RouteHoverMarkdown      string
	ComponentHoverMarkdown  string
	I18nHoverMarkdown       string
	RouteDefinition         lsp.Location
	ExpectedRouteFileURI    string
	ExpectedRoutePos        lsp.Position
	ActionDefinition        lsp.Location
	ExpectedActionFileURI   string
	ExpectedActionPos       lsp.Position
	PartialDefinition       lsp.Location
	ExpectedPartialFileURI  string
	WorkspaceSymbolsMatched int
	ExitCode                int
}

// RunShowcase creates a temporary full-stack mini workspace, runs a real Content-Length
// framed LSP Client <-> Server session, and exercises diagnostics, completions, hover,
// incremental UTF-16 edits, and cross-language Go-to-Definition.
func RunShowcase(ctx context.Context) (*ShowcaseReport, error) {
	wsDir, err := os.MkdirTemp("", "rawgo-lsp-showcase-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(wsDir) }()

	writeFile := func(rel, content string) (string, error) {
		full := filepath.Join(wsDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return "", err
		}
		return full, nil
	}

	routesGo := `package app

import "net/http"

type Router struct{}
func (r *Router) Get(pattern string, h http.HandlerFunc) *Router { return r }
func (r *Router) Post(pattern string, h http.HandlerFunc) *Router { return r }
func (r *Router) Named(name string) *Router { return r }
func RegisterOperation(name string, fn func()) {}

func RegisterRoutes(r *Router, mux *http.ServeMux) {
	r.Get("/orders", listOrders).Named("orders.index")
	r.Get("/orders/{id}", showOrder).Named("orders.show")
	mux.Handle("POST /orders/{id}/refund", http.HandlerFunc(refundOrder))
	RegisterOperation("orders.archive", func() {})
}

func listOrders(w http.ResponseWriter, r *http.Request) {}
func showOrder(w http.ResponseWriter, r *http.Request) {}
func refundOrder(w http.ResponseWriter, r *http.Request) {}
`
	routesPath, err := writeFile("app/routes.go", routesGo)
	if err != nil {
		return nil, err
	}
	routesURI := lsp.PathToURI(routesPath)

	liveGo := `package app

import "context"

type OrderCounter struct {
	Count int
}

func (c *OrderCounter) Name() string { return "order-counter" }

func (c *OrderCounter) Mount(ctx context.Context, params map[string]any) error {
	return nil
}

func (c *OrderCounter) Action(ctx context.Context, action string, payload map[string]any) error {
	switch action {
	case "increment":
		c.Count++
	case "decrement":
		c.Count--
	case "reset":
		c.Count = 0
	}
	return nil
}

func (c *OrderCounter) Render(ctx context.Context) (string, error) {
	return "<div data-live-component=\"order-counter\"></div>", nil
}
`
	livePath, err := writeFile("app/order_counter.go", liveGo)
	if err != nil {
		return nil, err
	}
	liveURI := lsp.PathToURI(livePath)

	partialPath, err := writeFile("resources/views/partials/header.blade.html", `<header class="topbar">{{ t('orders.title') }}</header>`)
	if err != nil {
		return nil, err
	}
	partialURI := lsp.PathToURI(partialPath)

	if _, err := writeFile("resources/views/layouts/app.blade.html", `<!doctype html><html><body>@yield('content')</body></html>`); err != nil {
		return nil, err
	}
	if _, err := writeFile("locales/en.json", "{\n  \"orders\": {\n    \"title\": \"Orders Control Center\"\n  }\n}\n"); err != nil {
		return nil, err
	}
	if _, err := writeFile("locales/fr.json", "{\n  \"orders\": {\n    \"title\": \"Centre de commandes\"\n  }\n}\n"); err != nil {
		return nil, err
	}
	if _, err := writeFile(".env.example", "# Service listen port\nAPP_PORT=8080\n# Required PostgreSQL DSN\nDATABASE_URL=postgres://localhost:5432/orders\n"); err != nil {
		return nil, err
	}

	srv := lsp.NewServer()
	cli, cleanup := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = cleanup() }()

	initRes, err := cli.Initialize(ctx, lsp.InitializeParams{
		RootURI: lsp.PathToURI(wsDir),
	})
	if err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if err := cli.Initialized(ctx); err != nil {
		return nil, fmt.Errorf("initialized: %w", err)
	}

	// Open a Blade template containing emoji (UTF-16 surrogate pairs), valid references,
	// and broken route + Live action references.
	bladeTemplate := `@extends('layouts.app')
@section('content')
  @include('partials.header')
  <h1>🚀 {{ t('orders.title') }} — <a href="{{ route('orders.show') }}">Inspect</a></h1>
  <a href="{{ route('orders.missing_route') }}">Broken Link</a>
  <section data-live-component="order-counter">
    <button data-live-action="increment">+1</button>
    <button data-live-action="nonExistentAction">Oops</button>
  </section>
@endsection
`
	bladePath := filepath.Join(wsDir, "resources", "views", "orders", "show.blade.html")
	bladeURI := lsp.PathToURI(bladePath)

	seq := cli.DiagnosticsSeq(bladeURI)
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        bladeURI,
		LanguageID: "blade",
		Version:    1,
		Text:       bladeTemplate,
	}); err != nil {
		return nil, err
	}
	bladePub, err := cli.WaitForDiagnosticsAfter(ctx, bladeURI, seq)
	if err != nil {
		return nil, err
	}

	// Open `.env` with duplicate key, unresolved ${VAR}, and missing required DATABASE_URL.
	envURI := lsp.PathToURI(filepath.Join(wsDir, ".env"))
	envSeq := cli.DiagnosticsSeq(envURI)
	envText := "APP_PORT=8080\nAPP_PORT=9090\nWEBHOOK_URL=https://${MISSING_DOMAIN}/hook\n\n"
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        envURI,
		LanguageID: "dotenv",
		Version:    1,
		Text:       envText,
	}); err != nil {
		return nil, err
	}
	envPub, err := cli.WaitForDiagnosticsAfter(ctx, envURI, envSeq)
	if err != nil {
		return nil, err
	}

	// Hover checks on Blade template (note 🚀 on line 3 shifts UTF-16 columns by +2 code units!)
	routeOff := strings.Index(bladeTemplate, "orders.show")
	routePos := lsp.ByteOffsetToPosition(bladeTemplate, routeOff+2)
	routeHov, err := cli.Hover(ctx, bladeURI, routePos)
	if err != nil || routeHov == nil {
		return nil, fmt.Errorf("hover route: %w", err)
	}

	compOff := strings.Index(bladeTemplate, "order-counter")
	compHov, err := cli.Hover(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeTemplate, compOff+2))
	if err != nil || compHov == nil {
		return nil, fmt.Errorf("hover component: %w", err)
	}

	i18nOff := strings.Index(bladeTemplate, "orders.title")
	i18nHov, err := cli.Hover(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeTemplate, i18nOff+2))
	if err != nil || i18nHov == nil {
		return nil, fmt.Errorf("hover i18n: %w", err)
	}

	// Cross-language Go-to-Definition from .blade.html -> .go and partial view
	routeDefs, err := cli.Definition(ctx, bladeURI, routePos)
	if err != nil || len(routeDefs) == 0 {
		return nil, fmt.Errorf("definition route: %w", err)
	}

	actOff := strings.Index(bladeTemplate, `data-live-action="increment"`) + len(`data-live-action="`)
	actDefs, err := cli.Definition(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeTemplate, actOff+2))
	if err != nil || len(actDefs) == 0 {
		return nil, fmt.Errorf("definition live action: %w", err)
	}

	incOff := strings.Index(bladeTemplate, "partials.header")
	incDefs, err := cli.Definition(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeTemplate, incOff+2))
	if err != nil || len(incDefs) == 0 {
		return nil, fmt.Errorf("definition partial: %w", err)
	}

	// Autocomplete checks
	scratchURI := lsp.PathToURI(filepath.Join(wsDir, "resources", "views", "orders", "edit.blade.html"))
	scratchText := "{{ route('orders.\n<div data-live-component=\"order-counter\">\n<button data-live-action=\"\n"
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{URI: scratchURI, LanguageID: "blade", Version: 1, Text: scratchText}); err != nil {
		return nil, err
	}
	rtComp, err := cli.Completion(ctx, scratchURI, lsp.Position{Line: 0, Character: 17})
	if err != nil {
		return nil, err
	}
	actComp, err := cli.Completion(ctx, scratchURI, lsp.Position{Line: 2, Character: 26})
	if err != nil {
		return nil, err
	}
	envComp, err := cli.Completion(ctx, envURI, lsp.Position{Line: 3, Character: 0})
	if err != nil {
		return nil, err
	}

	// Incremental UTF-16 DidChange: fix both broken references in `show.blade.html` and verify 0 diagnostics!
	missRouteStart := strings.Index(bladeTemplate, "orders.missing_route")
	missRouteRng := lsp.ByteOffsetsToRange(bladeTemplate, missRouteStart, missRouteStart+len("orders.missing_route"))

	patchedOnce, err := lsp.ApplyChanges(bladeTemplate, []lsp.TextDocumentContentChangeEvent{
		{Range: &missRouteRng, Text: "orders.index"},
	})
	if err != nil {
		return nil, err
	}
	missActStart := strings.Index(patchedOnce, "nonExistentAction")
	missActRng := lsp.ByteOffsetsToRange(patchedOnce, missActStart, missActStart+len("nonExistentAction"))

	fixSeq := cli.DiagnosticsSeq(bladeURI)
	if err := cli.DidChange(ctx, lsp.DidChangeTextDocumentParams{
		TextDocument: lsp.VersionedTextDocumentIdentifier{URI: bladeURI, Version: 2},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{
			{Range: &missRouteRng, Text: "orders.index"},
			{Range: &missActRng, Text: "reset"},
		},
	}); err != nil {
		return nil, err
	}
	fixedPub, err := cli.WaitForDiagnosticsAfter(ctx, bladeURI, fixSeq)
	if err != nil {
		return nil, err
	}

	wsSyms, err := cli.WorkspaceSymbols(ctx, "orders")
	if err != nil {
		return nil, err
	}

	if err := cli.Shutdown(ctx); err != nil {
		return nil, err
	}
	if err := cli.Exit(ctx); err != nil {
		return nil, err
	}
	if err := cleanup(); err != nil {
		return nil, err
	}

	return &ShowcaseReport{
		ServerName:              initRes.ServerInfo.Name,
		PositionEncoding:        initRes.Capabilities.PositionEncoding,
		IndexedRoutes:           srv.Index().Routes(),
		IndexedComponents:       srv.Index().LiveComponents(),
		IndexedOperations:       srv.Index().Operations(),
		BladeDiagnostics:        bladePub.Diagnostics,
		FixedBladeDiagnostics:   fixedPub.Diagnostics,
		EnvDiagnostics:          envPub.Diagnostics,
		RouteCompletions:        labelsOf(rtComp.Items),
		ActionCompletions:       labelsOf(actComp.Items),
		EnvCompletions:          labelsOf(envComp.Items),
		RouteHoverMarkdown:      routeHov.Contents.Value,
		ComponentHoverMarkdown:  compHov.Contents.Value,
		I18nHoverMarkdown:       i18nHov.Contents.Value,
		RouteDefinition:         routeDefs[0],
		ExpectedRouteFileURI:    routesURI,
		ExpectedRoutePos:        lsp.ByteOffsetToPosition(routesGo, strings.Index(routesGo, `"orders.show"`)),
		ActionDefinition:        actDefs[0],
		ExpectedActionFileURI:   liveURI,
		ExpectedActionPos:       lsp.ByteOffsetToPosition(liveGo, strings.Index(liveGo, `"increment"`)),
		PartialDefinition:       incDefs[0],
		ExpectedPartialFileURI:  partialURI,
		WorkspaceSymbolsMatched: len(wsSyms),
		ExitCode:                srv.ExitCode(),
	}, nil
}

func labelsOf(items []lsp.CompletionItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Label)
	}
	return out
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rep, err := RunShowcase(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lsp-showcase failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("=== RawGo Standalone LSP 3.17 Showcase (%s, encoding=%s) ===\n", rep.ServerName, rep.PositionEncoding)
	fmt.Printf("Indexed Go Routes: %d | Live Components: %d | Operations: %d\n",
		len(rep.IndexedRoutes), len(rep.IndexedComponents), len(rep.IndexedOperations))
	fmt.Printf("Initial Blade Diagnostics: %d -> After Incremental UTF-16 Fix: %d\n",
		len(rep.BladeDiagnostics), len(rep.FixedBladeDiagnostics))
	fmt.Printf(".env Diagnostics: %d | .env Schema Completions: %v\n",
		len(rep.EnvDiagnostics), rep.EnvCompletions)
	fmt.Printf("Route Completions: %v | Live Action Completions: %v\n",
		rep.RouteCompletions, rep.ActionCompletions)
	fmt.Printf("Jump route('orders.show') -> %s (line %d, col %d)\n",
		filepath.Base(rep.RouteDefinition.URI), rep.RouteDefinition.Range.Start.Line+1, rep.RouteDefinition.Range.Start.Character+1)
	fmt.Printf("Jump data-live-action=\"increment\" -> %s (line %d, col %d)\n",
		filepath.Base(rep.ActionDefinition.URI), rep.ActionDefinition.Range.Start.Line+1, rep.ActionDefinition.Range.Start.Character+1)
	fmt.Printf("Workspace Symbols matching 'orders': %d | Clean ExitCode: %d\n",
		rep.WorkspaceSymbolsMatched, rep.ExitCode)
}
