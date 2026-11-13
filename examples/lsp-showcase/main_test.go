package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/lsp"
)

func TestLSPShowcaseEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rep, err := RunShowcase(ctx)
	if err != nil {
		t.Fatalf("RunShowcase returned error: %v", err)
	}

	if rep.PositionEncoding != lsp.PositionEncodingUTF16 {
		t.Fatalf("PositionEncoding = %q, want %q", rep.PositionEncoding, lsp.PositionEncodingUTF16)
	}
	if len(rep.IndexedRoutes) != 3 {
		t.Fatalf("IndexedRoutes count = %d, want 3", len(rep.IndexedRoutes))
	}
	if len(rep.IndexedComponents) != 1 || rep.IndexedComponents[0].Name != "order-counter" {
		t.Fatalf("unexpected IndexedComponents: %+v", rep.IndexedComponents)
	}
	if len(rep.IndexedOperations) != 1 || rep.IndexedOperations[0].Name != "orders.archive" {
		t.Fatalf("unexpected IndexedOperations: %+v", rep.IndexedOperations)
	}

	// Verify initial Blade diagnostics caught broken route & broken Live action
	if len(rep.BladeDiagnostics) != 2 {
		t.Fatalf("expected 2 initial Blade diagnostics, got %+v", rep.BladeDiagnostics)
	}
	var sawUnknownRoute, sawUnknownAction bool
	for _, d := range rep.BladeDiagnostics {
		if d.Code == "RAWGO_UNKNOWN_ROUTE" {
			sawUnknownRoute = true
		}
		if d.Code == "RAWGO_UNKNOWN_LIVE_ACTION" {
			sawUnknownAction = true
		}
	}
	if !sawUnknownRoute || !sawUnknownAction {
		t.Fatalf("expected both RAWGO_UNKNOWN_ROUTE and RAWGO_UNKNOWN_LIVE_ACTION, got %+v", rep.BladeDiagnostics)
	}

	// Verify incremental UTF-16 ranged DidChange cleared all Blade diagnostics
	if len(rep.FixedBladeDiagnostics) != 0 {
		t.Fatalf("expected 0 Blade diagnostics after incremental fix, got %+v", rep.FixedBladeDiagnostics)
	}

	// Verify .env diagnostics caught duplicate key, unresolved ${MISSING_DOMAIN}, and missing DATABASE_URL
	if len(rep.EnvDiagnostics) != 3 {
		t.Fatalf("expected 3 .env diagnostics, got %+v", rep.EnvDiagnostics)
	}

	// Verify completions
	if !slices.Contains(rep.RouteCompletions, "orders.show") || !slices.Contains(rep.RouteCompletions, "orders.index") {
		t.Fatalf("unexpected RouteCompletions: %v", rep.RouteCompletions)
	}
	for _, wantAct := range []string{"increment", "decrement", "reset"} {
		if !slices.Contains(rep.ActionCompletions, wantAct) {
			t.Fatalf("missing %q in ActionCompletions: %v", wantAct, rep.ActionCompletions)
		}
	}
	if !slices.Contains(rep.EnvCompletions, "DATABASE_URL") {
		t.Fatalf("missing DATABASE_URL in EnvCompletions: %v", rep.EnvCompletions)
	}

	// Verify Hover markdown
	if !strings.Contains(rep.RouteHoverMarkdown, "GET /orders/{id}") {
		t.Fatalf("unexpected RouteHoverMarkdown: %s", rep.RouteHoverMarkdown)
	}
	if !strings.Contains(rep.ComponentHoverMarkdown, "struct OrderCounter") {
		t.Fatalf("unexpected ComponentHoverMarkdown: %s", rep.ComponentHoverMarkdown)
	}
	if !strings.Contains(rep.I18nHoverMarkdown, "Orders Control Center") || !strings.Contains(rep.I18nHoverMarkdown, "Centre de commandes") {
		t.Fatalf("unexpected I18nHoverMarkdown: %s", rep.I18nHoverMarkdown)
	}

	// Verify exact Go-to-Definition from .blade.html -> .go line & column!
	if rep.RouteDefinition.URI != rep.ExpectedRouteFileURI || rep.RouteDefinition.Range.Start != rep.ExpectedRoutePos {
		t.Fatalf("RouteDefinition = %+v, want URI=%s Start=%+v",
			rep.RouteDefinition, rep.ExpectedRouteFileURI, rep.ExpectedRoutePos)
	}
	if rep.ActionDefinition.URI != rep.ExpectedActionFileURI || rep.ActionDefinition.Range.Start != rep.ExpectedActionPos {
		t.Fatalf("ActionDefinition = %+v, want URI=%s Start=%+v",
			rep.ActionDefinition, rep.ExpectedActionFileURI, rep.ExpectedActionPos)
	}
	if rep.PartialDefinition.URI != rep.ExpectedPartialFileURI {
		t.Fatalf("PartialDefinition = %+v, want URI=%s", rep.PartialDefinition, rep.ExpectedPartialFileURI)
	}

	if rep.WorkspaceSymbolsMatched < 3 {
		t.Fatalf("expected >= 3 WorkspaceSymbols matching 'orders', got %d", rep.WorkspaceSymbolsMatched)
	}
	if rep.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", rep.ExitCode)
	}
}
