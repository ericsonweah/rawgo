package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/lsp"
)

func TestZeroGoroutinesOnConstruction(t *testing.T) {
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	idx := lsp.NewWorkspaceIndex()
	store := lsp.NewDocumentStore()
	srv := lsp.NewServer(lsp.ServerOptions{Index: idx, Store: store})
	cli := lsp.NewClient(bytes.NewReader(nil), io.Discard)
	_ = srv
	_ = cli

	after := runtime.NumGoroutine()
	if after > before {
		t.Fatalf("expected zero background goroutines started by constructors: before=%d after=%d", before, after)
	}
}

func TestFrameReaderAndWriter(t *testing.T) {
	var wire bytes.Buffer
	fw := lsp.NewFrameWriter(&wire)

	msg1 := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	msg2 := []byte(`{"jsonrpc":"2.0","method":"initialized","params":{}}`)
	if err := fw.WriteFrame(msg1); err != nil {
		t.Fatalf("WriteFrame msg1: %v", err)
	}
	// Also test optional Content-Type header interoperability
	wire.WriteString(fmt.Sprintf("Content-Type: application/vscode-jsonrpc; charset=utf-8\r\nContent-Length: %d\r\n\r\n%s", len(msg2), msg2))

	fr := lsp.NewFrameReader(&wire)
	got1, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if !bytes.Equal(got1, msg1) {
		t.Fatalf("frame 1 mismatch: got %q want %q", got1, msg1)
	}

	got2, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if !bytes.Equal(got2, msg2) {
		t.Fatalf("frame 2 mismatch: got %q want %q", got2, msg2)
	}

	if _, err := fr.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected clean io.EOF at stream end, got %v", err)
	}

	t.Run("MaxContentLengthBound", func(t *testing.T) {
		smallWriter := lsp.NewFrameWriter(io.Discard)
		smallWriter.MaxContentLength = 16
		if err := smallWriter.WriteFrame(bytes.Repeat([]byte("a"), 17)); !errors.Is(err, lsp.ErrContentLengthExceeded) {
			t.Fatalf("expected ErrContentLengthExceeded on write, got %v", err)
		}

		raw := "Content-Length: 999999999\r\n\r\n{}"
		smallReader := lsp.NewFrameReader(strings.NewReader(raw))
		smallReader.MaxContentLength = 1024
		if _, err := smallReader.ReadFrame(); !errors.Is(err, lsp.ErrContentLengthExceeded) {
			t.Fatalf("expected ErrContentLengthExceeded on read, got %v", err)
		}
	})

	t.Run("MalformedHeaders", func(t *testing.T) {
		cases := []struct {
			name    string
			raw     string
			wantErr error
		}{
			{"MissingContentLength", "Content-Type: text/plain\r\n\r\n{}", lsp.ErrMissingContentLength},
			{"NegativeLength", "Content-Length: -5\r\n\r\n{}", lsp.ErrInvalidHeader},
			{"ConflictingLengths", "Content-Length: 2\r\nContent-Length: 4\r\n\r\n{}", lsp.ErrInvalidHeader},
			{"LFOnlyNoCR", "Content-Length: 2\n\n{}", lsp.ErrInvalidHeader},
			{"TruncatedBody", "Content-Length: 10\r\n\r\n{}", io.ErrUnexpectedEOF},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := lsp.NewFrameReader(strings.NewReader(tc.raw))
				_, err := r.ReadFrame()
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got err %v, want %v", err, tc.wantErr)
				}
			})
		}
	})
}

func TestUTF16PositionMath(t *testing.T) {
	// Line 0: "aé中🚀b"
	//   'a' (1 byte, 1 UTF-16 unit): byte 0 -> {0, 0}
	//   'é' (2 bytes, 1 UTF-16 unit): byte 1 -> {0, 1}
	//   '中' (3 bytes, 1 UTF-16 unit): byte 3 -> {0, 2}
	//   '🚀' (4 bytes, 2 UTF-16 units!): byte 6 -> {0, 3}
	//   'b' (1 byte, 1 UTF-16 unit): byte 10 -> {0, 5}
	//   "\r\n" (2 bytes): byte 11..13
	// Line 1: "🎉ok"
	//   '🎉' (4 bytes, 2 UTF-16 units): byte 13 -> {1, 0}
	//   'o' (1 byte, 1 UTF-16 unit): byte 17 -> {1, 2}
	//   'k' (1 byte, 1 UTF-16 unit): byte 18 -> {1, 3}
	text := "aé中🚀b\r\n🎉ok"

	checks := []struct {
		byteOff int
		pos     lsp.Position
	}{
		{0, lsp.Position{Line: 0, Character: 0}},
		{1, lsp.Position{Line: 0, Character: 1}},
		{3, lsp.Position{Line: 0, Character: 2}},
		{6, lsp.Position{Line: 0, Character: 3}},
		{10, lsp.Position{Line: 0, Character: 5}},
		{11, lsp.Position{Line: 0, Character: 6}},
		{13, lsp.Position{Line: 1, Character: 0}},
		{17, lsp.Position{Line: 1, Character: 2}},
		{18, lsp.Position{Line: 1, Character: 3}},
		{19, lsp.Position{Line: 1, Character: 4}},
	}

	for _, tc := range checks {
		gotPos := lsp.ByteOffsetToPosition(text, tc.byteOff)
		if gotPos != tc.pos {
			t.Fatalf("ByteOffsetToPosition(%d) = %+v, want %+v", tc.byteOff, gotPos, tc.pos)
		}
		gotOff, err := lsp.PositionToByteOffset(text, tc.pos)
		if err != nil {
			t.Fatalf("PositionToByteOffset(%+v) error: %v", tc.pos, err)
		}
		if gotOff != tc.byteOff {
			t.Fatalf("PositionToByteOffset(%+v) = %d, want %d", tc.pos, gotOff, tc.byteOff)
		}
	}

	// Mid-surrogate character (Character=4 on Line 0 is trail surrogate of 🚀) snaps to start of 🚀 (byte 6)
	midOff, err := lsp.PositionToByteOffset(text, lsp.Position{Line: 0, Character: 4})
	if err != nil || midOff != 6 {
		t.Fatalf("mid-surrogate PositionToByteOffset = (%d, %v), want (6, nil)", midOff, err)
	}

	// Overshoot character on CRLF line clamps right before '\r\n' (byte 11)
	clampOff, err := lsp.PositionToByteOffset(text, lsp.Position{Line: 0, Character: 99})
	if err != nil || clampOff != 11 {
		t.Fatalf("overshoot CRLF PositionToByteOffset = (%d, %v), want (11, nil)", clampOff, err)
	}

	// Out-of-bounds and negative positions
	if _, err := lsp.PositionToByteOffset(text, lsp.Position{Line: -1, Character: 0}); !errors.Is(err, lsp.ErrInvalidPosition) {
		t.Fatalf("expected ErrInvalidPosition for negative line, got %v", err)
	}
	if _, err := lsp.PositionToByteOffset(text, lsp.Position{Line: 5, Character: 0}); !errors.Is(err, lsp.ErrPositionOutOfRange) {
		t.Fatalf("expected ErrPositionOutOfRange for line past EOF, got %v", err)
	}

	// File URI conversion with spaces
	tmpPath := filepath.Join(t.TempDir(), "sub dir", "view.blade.html")
	uri := lsp.PathToURI(tmpPath)
	roundTripPath, err := lsp.URIToPath(uri)
	if err != nil {
		t.Fatalf("URIToPath(%q) error: %v", uri, err)
	}
	if roundTripPath != filepath.Clean(tmpPath) {
		t.Fatalf("URIToPath = %q, want %q", roundTripPath, filepath.Clean(tmpPath))
	}
}

func TestDocumentStoreIncrementalUTF16Edits(t *testing.T) {
	store := lsp.NewDocumentStore()
	uri := "file:///app/views/emoji.blade.html"

	store.Open(lsp.TextDocumentItem{
		URI:        uri,
		LanguageID: "blade",
		Version:    1,
		Text:       "<h1>🚀 {{ route('old.name') }}</h1>\n",
	})

	// On line 0:
	//   "<h1>" = 4 UTF-16 units (0..4)
	//   "🚀"  = 2 UTF-16 units (4..6)
	//   " {{ route('" = 11 UTF-16 units (6..17)
	//   "old.name" = 8 UTF-16 units (17..25)
	doc, err := store.Change(uri, 2, []lsp.TextDocumentContentChangeEvent{
		{
			Range: &lsp.Range{
				Start: lsp.Position{Line: 0, Character: 17},
				End:   lsp.Position{Line: 0, Character: 25},
			},
			Text: "orders.show",
		},
	})
	if err != nil {
		t.Fatalf("incremental Change failed: %v", err)
	}

	want := "<h1>🚀 {{ route('orders.show') }}</h1>\n"
	if doc.Text != want {
		t.Fatalf("patched text = %q, want %q", doc.Text, want)
	}
	if doc.Version != 2 {
		t.Fatalf("version = %d, want 2", doc.Version)
	}
}

func TestLSPLifecycleAndCancelRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv := lsp.NewServer()
	startedCh := make(chan struct{})
	cancelledCh := make(chan error, 1)

	srv.RegisterRequestHandler("custom/slowOperation", func(reqCtx context.Context, _ json.RawMessage) (any, error) {
		close(startedCh)
		<-reqCtx.Done()
		cancelledCh <- reqCtx.Err()
		return nil, reqCtx.Err()
	})

	cli, cleanup := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = cleanup() }()

	// 1. Request before initialize must fail with CodeServerNotInitialized (-32002)
	if _, err := cli.WorkspaceSymbols(ctx, "test"); err == nil {
		t.Fatal("expected error calling workspace/symbol before initialize")
	} else {
		var rpcErr *lsp.ResponseError
		if !errors.As(err, &rpcErr) || rpcErr.Code != lsp.CodeServerNotInitialized {
			t.Fatalf("expected CodeServerNotInitialized (%d), got %v", lsp.CodeServerNotInitialized, err)
		}
	}

	// 2. Initialize & Initialized
	initRes, err := cli.Initialize(ctx, lsp.InitializeParams{})
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if initRes.Capabilities.PositionEncoding != lsp.PositionEncodingUTF16 {
		t.Fatalf("PositionEncoding = %q, want %q", initRes.Capabilities.PositionEncoding, lsp.PositionEncodingUTF16)
	}
	if err := cli.Initialized(ctx); err != nil {
		t.Fatalf("Initialized failed: %v", err)
	}

	// 3. Test $/cancelRequest cancelling in-flight request context
	reqID := lsp.StringID("slow-req-42")
	respCh, err := cli.CallAsync(ctx, reqID, "custom/slowOperation", map[string]any{"work": true})
	if err != nil {
		t.Fatalf("CallAsync failed: %v", err)
	}
	select {
	case <-startedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for custom/slowOperation handler to start")
	}

	if err := cli.CancelRequest(ctx, reqID); err != nil {
		t.Fatalf("CancelRequest failed: %v", err)
	}

	select {
	case asyncResp := <-respCh:
		var rpcErr *lsp.ResponseError
		if !errors.As(asyncResp.Err, &rpcErr) || rpcErr.Code != lsp.CodeRequestCancelled {
			t.Fatalf("expected CodeRequestCancelled (%d), got %v", lsp.CodeRequestCancelled, asyncResp.Err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for cancelled response")
	}

	select {
	case cErr := <-cancelledCh:
		if !errors.Is(cErr, context.Canceled) {
			t.Fatalf("expected handler context.Canceled, got %v", cErr)
		}
	case <-ctx.Done():
		t.Fatal("handler context did not observe cancellation")
	}

	// 4. Shutdown + post-shutdown rejection + clean Exit(0)
	if err := cli.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if _, err := cli.WorkspaceSymbols(ctx, "after-shutdown"); err == nil {
		t.Fatal("expected error calling request after shutdown")
	} else {
		var rpcErr *lsp.ResponseError
		if !errors.As(err, &rpcErr) || rpcErr.Code != lsp.CodeInvalidRequest {
			t.Fatalf("expected CodeInvalidRequest (%d), got %v", lsp.CodeInvalidRequest, err)
		}
	}
	if err := cli.Exit(ctx); err != nil {
		t.Fatalf("Exit failed: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup returned error: %v", err)
	}
	if srv.ExitCode() != 0 {
		t.Fatalf("ExitCode = %d, want 0", srv.ExitCode())
	}
}

func TestFullStackWorkspaceIntelligenceEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	wsDir := t.TempDir()
	mustWrite := func(rel, content string) string {
		t.Helper()
		full := filepath.Join(wsDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		return full
	}

	routesGoSrc := `package app

import "net/http"

type Router struct{}
func (r *Router) Get(p string, h http.HandlerFunc) *Router { return r }
func (r *Router) Named(n string) *Router { return r }
func RegisterRoute(method, path, name string, h http.HandlerFunc) {}
func RegisterOperation(name string, fn func()) {}

func SetupRoutes(r *Router, mux *http.ServeMux) {
	r.Get("/orders/{id}", handleShowOrder).Named("orders.show")
	mux.Handle("POST /orders", http.HandlerFunc(handleCreateOrder))
	RegisterRoute("DELETE", "/orders/{id}", "orders.destroy", handleDeleteOrder)
	RegisterOperation("incident.create", func() {})
}

func handleShowOrder(w http.ResponseWriter, r *http.Request) {}
func handleCreateOrder(w http.ResponseWriter, r *http.Request) {}
func handleDeleteOrder(w http.ResponseWriter, r *http.Request) {}
`
	routesPath := mustWrite("app/routes.go", routesGoSrc)
	routesURI := lsp.PathToURI(routesPath)

	counterGoSrc := `package app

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
	case "reset":
		c.Count = 0
	}
	return nil
}

func (c *OrderCounter) Render(ctx context.Context) (string, error) {
	return "<div></div>", nil
}
`
	counterPath := mustWrite("app/counter.go", counterGoSrc)
	counterURI := lsp.PathToURI(counterPath)

	headerPath := mustWrite("resources/views/partials/header.blade.html", `<header>{{ t('orders.heading') }}</header>`)
	headerURI := lsp.PathToURI(headerPath)
	_ = mustWrite("resources/views/layouts/base.blade.html", `<!doctype html><html><body>@yield('content')</body></html>`)

	enJSONPath := mustWrite("locales/en.json", "{\n  \"orders\": {\n    \"heading\": \"Order Dashboard\"\n  }\n}\n")
	_ = enJSONPath
	_ = mustWrite("locales/fr.json", "{\n  \"orders\": {\n    \"heading\": \"Tableau des commandes\"\n  }\n}\n")

	_ = mustWrite(".env.example", "# Application name\nAPP_NAME=RawGo\n# Primary database DSN\nDATABASE_URL=postgres://localhost:5432/rawgo\n# @optional debug toggle\nDEBUG_TRACE=false\n")

	srv := lsp.NewServer()
	cli, cleanup := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = cleanup() }()

	if _, err := cli.Initialize(ctx, lsp.InitializeParams{RootURI: lsp.PathToURI(wsDir)}); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if err := cli.Initialized(ctx); err != nil {
		t.Fatalf("Initialized failed: %v", err)
	}

	// Open a Blade template exercising both valid and invalid full-stack references
	bladeSrc := `@extends('layouts.base')
@section('content')
  @include('partials.header')
  @include('partials.missing_card')
  <h1>{{ t('orders.heading') }} / {{ t('orders.missing_key') }}</h1>
  <a href="{{ route('orders.show') }}">View</a>
  <a href="{{ route('orders.broken') }}">Broken</a>
  <div>{!! $rawSummary !!}</div>
  @iff($bad)
  <div data-live-component="order-counter">
    <button data-live-action="increment">+</button>
    <button data-live-action="bogusAction">?</button>
  </div>
  @if($unclosed)
@endsection
`
	bladePath := filepath.Join(wsDir, "resources", "views", "orders", "index.blade.html")
	bladeURI := lsp.PathToURI(bladePath)

	seq := cli.DiagnosticsSeq(bladeURI)
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        bladeURI,
		LanguageID: "blade",
		Version:    1,
		Text:       bladeSrc,
	}); err != nil {
		t.Fatalf("DidOpen blade: %v", err)
	}

	pub, err := cli.WaitForDiagnosticsAfter(ctx, bladeURI, seq)
	if err != nil {
		t.Fatalf("WaitForDiagnosticsAfter: %v", err)
	}

	wantCodes := []string{
		"RAWGO_MISSING_VIEW",
		"RAWGO_MISSING_I18N_KEY",
		"RAWGO_UNKNOWN_ROUTE",
		"RAWGO_UNESCAPED_OUTPUT",
		"RAWGO_UNKNOWN_DIRECTIVE",
		"RAWGO_UNKNOWN_LIVE_ACTION",
		"RAWGO_UNCLOSED_DIRECTIVE",
	}
	for _, want := range wantCodes {
		if !hasDiagCode(pub.Diagnostics, want) {
			t.Fatalf("missing expected Blade diagnostic code %q in %+v", want, pub.Diagnostics)
		}
	}

	// Pull diagnostics (`textDocument/diagnostic`) must match push diagnostics
	pullRep, err := cli.PullDiagnostics(ctx, bladeURI)
	if err != nil {
		t.Fatalf("PullDiagnostics failed: %v", err)
	}
	if pullRep.Kind != "full" || len(pullRep.Items) != len(pub.Diagnostics) {
		t.Fatalf("PullDiagnostics mismatch: kind=%q count=%d vs push=%d", pullRep.Kind, len(pullRep.Items), len(pub.Diagnostics))
	}

	// Verify Go-to-Definition:
	// 1) `route('orders.show')` -> exact `.go` file & line/col
	routeIdx := strings.Index(bladeSrc, "orders.show")
	routePos := lsp.ByteOffsetToPosition(bladeSrc, routeIdx+2)
	locs, err := cli.Definition(ctx, bladeURI, routePos)
	if err != nil || len(locs) != 1 {
		t.Fatalf("Definition on route('orders.show') = (%+v, %v), want 1 location", locs, err)
	}
	wantRouteByte := strings.Index(routesGoSrc, `"orders.show"`)
	wantRoutePos := lsp.ByteOffsetToPosition(routesGoSrc, wantRouteByte)
	if locs[0].URI != routesURI || locs[0].Range.Start != wantRoutePos {
		t.Fatalf("route definition = %+v, want URI=%s Start=%+v", locs[0], routesURI, wantRoutePos)
	}

	// 2) `@include('partials.header')` -> header.blade.html
	incIdx := strings.Index(bladeSrc, "partials.header")
	incLocs, err := cli.Definition(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeSrc, incIdx+3))
	if err != nil || len(incLocs) != 1 || incLocs[0].URI != headerURI {
		t.Fatalf("Definition on @include('partials.header') = (%+v, %v), want %s", incLocs, err, headerURI)
	}

	// 3) `data-live-action="increment"` -> exact `case "increment":` line/col in counter.go!
	actIdx := strings.Index(bladeSrc, `data-live-action="increment"`) + len(`data-live-action="`)
	actLocs, err := cli.Definition(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeSrc, actIdx+2))
	if err != nil || len(actLocs) != 1 {
		t.Fatalf("Definition on data-live-action=\"increment\" = (%+v, %v)", actLocs, err)
	}
	wantCaseByte := strings.Index(counterGoSrc, `"increment"`)
	wantCasePos := lsp.ByteOffsetToPosition(counterGoSrc, wantCaseByte)
	if actLocs[0].URI != counterURI || actLocs[0].Range.Start != wantCasePos {
		t.Fatalf("live action definition = %+v, want URI=%s Start=%+v", actLocs[0], counterURI, wantCasePos)
	}

	// Verify Hover Markdown:
	// 1) Route hover shows HTTP method + URL pattern + Go file:line
	hovRoute, err := cli.Hover(ctx, bladeURI, routePos)
	if err != nil || hovRoute == nil {
		t.Fatalf("Hover on route failed: (%+v, %v)", hovRoute, err)
	}
	if !strings.Contains(hovRoute.Contents.Value, "GET /orders/{id}") || !strings.Contains(hovRoute.Contents.Value, "routes.go:") {
		t.Fatalf("unexpected route hover markdown: %s", hovRoute.Contents.Value)
	}

	// 2) Live component hover shows struct + actions
	compIdx := strings.Index(bladeSrc, "order-counter")
	hovComp, err := cli.Hover(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeSrc, compIdx+2))
	if err != nil || hovComp == nil {
		t.Fatalf("Hover on live component failed: (%+v, %v)", hovComp, err)
	}
	if !strings.Contains(hovComp.Contents.Value, "struct OrderCounter") || !strings.Contains(hovComp.Contents.Value, "`increment`") {
		t.Fatalf("unexpected component hover markdown: %s", hovComp.Contents.Value)
	}

	// 3) i18n hover shows both en and fr locale translations
	i18nIdx := strings.Index(bladeSrc, "orders.heading")
	hovI18n, err := cli.Hover(ctx, bladeURI, lsp.ByteOffsetToPosition(bladeSrc, i18nIdx+2))
	if err != nil || hovI18n == nil {
		t.Fatalf("Hover on i18n key failed: (%+v, %v)", hovI18n, err)
	}
	if !strings.Contains(hovI18n.Contents.Value, "Order Dashboard") || !strings.Contains(hovI18n.Contents.Value, "Tableau des commandes") {
		t.Fatalf("unexpected i18n hover markdown: %s", hovI18n.Contents.Value)
	}

	// Verify `.env` analyzer & completions
	envURI := lsp.PathToURI(filepath.Join(wsDir, ".env"))
	envSeq := cli.DiagnosticsSeq(envURI)
	envSrc := "APP_NAME=Demo\nAPP_NAME=Duplicate\nMALFORMED_NO_EQUALS\nAPI_ENDPOINT=https://${UNSET_HOST}/v1\n\n"
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        envURI,
		LanguageID: "dotenv",
		Version:    1,
		Text:       envSrc,
	}); err != nil {
		t.Fatalf("DidOpen .env: %v", err)
	}
	envPub, err := cli.WaitForDiagnosticsAfter(ctx, envURI, envSeq)
	if err != nil {
		t.Fatalf("WaitForDiagnosticsAfter .env: %v", err)
	}
	for _, want := range []string{
		"RAWGO_ENV_DUPLICATE_KEY",
		"RAWGO_ENV_MALFORMED_LINE",
		"RAWGO_ENV_UNRESOLVED_REF",
		"RAWGO_ENV_MISSING_REQUIRED",
	} {
		if !hasDiagCode(envPub.Diagnostics, want) {
			t.Fatalf("missing expected .env diagnostic %q in %+v", want, envPub.Diagnostics)
		}
	}
	// Ensure optional key DEBUG_TRACE is NOT flagged as missing required!
	for _, d := range envPub.Diagnostics {
		if d.Code == "RAWGO_ENV_MISSING_REQUIRED" && strings.Contains(d.Message, "DEBUG_TRACE") {
			t.Fatalf("optional key DEBUG_TRACE should not be flagged as missing required: %+v", d)
		}
	}

	// Autocomplete in `.env` on empty last line should suggest DATABASE_URL from `.env.example`
	envComp, err := cli.Completion(ctx, envURI, lsp.Position{Line: 4, Character: 0})
	if err != nil {
		t.Fatalf("Completion .env failed: %v", err)
	}
	if !hasCompletionLabel(envComp.Items, "DATABASE_URL") {
		t.Fatalf("expected DATABASE_URL in .env completions, got %+v", envComp.Items)
	}

	// Autocomplete in Blade for directives, routes, live actions, and i18n keys
	compScratchURI := lsp.PathToURI(filepath.Join(wsDir, "resources", "views", "scratch.blade.html"))
	compScratch := "@fo\n{{ route('orders.\n<div data-live-component=\"order-counter\">\n<button data-live-action=\"\n{{ t('\n"
	_ = cli.DidOpen(ctx, lsp.TextDocumentItem{URI: compScratchURI, LanguageID: "blade", Version: 1, Text: compScratch})

	dirList, err := cli.Completion(ctx, compScratchURI, lsp.Position{Line: 0, Character: 3})
	if err != nil || !hasCompletionLabel(dirList.Items, "@foreach") {
		t.Fatalf("expected @foreach in directive completion, got (%+v, %v)", dirList.Items, err)
	}
	rtList, err := cli.Completion(ctx, compScratchURI, lsp.Position{Line: 1, Character: 17})
	if err != nil || !hasCompletionLabel(rtList.Items, "orders.show") {
		t.Fatalf("expected orders.show in route completion, got (%+v, %v)", rtList.Items, err)
	}
	actList, err := cli.Completion(ctx, compScratchURI, lsp.Position{Line: 3, Character: 26})
	if err != nil || !hasCompletionLabel(actList.Items, "increment") {
		t.Fatalf("expected increment in live-action completion, got (%+v, %v)", actList.Items, err)
	}
	tList, err := cli.Completion(ctx, compScratchURI, lsp.Position{Line: 4, Character: 6})
	if err != nil || !hasCompletionLabel(tList.Items, "orders.heading") {
		t.Fatalf("expected orders.heading in i18n completion, got (%+v, %v)", tList.Items, err)
	}

	// Symbols: documentSymbol and workspace/symbol
	goSyms, err := cli.DocumentSymbols(ctx, counterURI)
	if err != nil || len(goSyms) == 0 || len(goSyms[0].Children) != 2 {
		t.Fatalf("unexpected Go DocumentSymbols for counter.go: (%+v, %v)", goSyms, err)
	}
	wsSyms, err := cli.WorkspaceSymbols(ctx, "incident.create")
	if err != nil || len(wsSyms) != 1 {
		t.Fatalf("expected workspace/symbol to find reusable operation incident.create, got (%+v, %v)", wsSyms, err)
	}

	// Live cross-file incremental re-index: edit counter.go in-memory to add `case "bogusAction":`
	// and verify open `bladeURI` automatically re-publishes without `RAWGO_UNKNOWN_LIVE_ACTION`!
	seqBeforeOpenGo := cli.DiagnosticsSeq(bladeURI)
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        counterURI,
		LanguageID: "go",
		Version:    1,
		Text:       counterGoSrc,
	}); err != nil {
		t.Fatalf("DidOpen counter.go: %v", err)
	}
	if _, err := cli.WaitForDiagnosticsAfter(ctx, bladeURI, seqBeforeOpenGo); err != nil {
		t.Fatalf("WaitForDiagnosticsAfter DidOpen counter.go: %v", err)
	}

	updatedCounterGo := strings.Replace(counterGoSrc, `case "reset":`, "case \"bogusAction\":\n\tcase \"reset\":", 1)
	bladeSeqBeforeGoEdit := cli.DiagnosticsSeq(bladeURI)
	if err := cli.DidChange(ctx, lsp.DidChangeTextDocumentParams{
		TextDocument: lsp.VersionedTextDocumentIdentifier{URI: counterURI, Version: 2},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{
			{Text: updatedCounterGo},
		},
	}); err != nil {
		t.Fatalf("DidChange counter.go: %v", err)
	}
	republished, err := cli.WaitForDiagnosticsAfter(ctx, bladeURI, bladeSeqBeforeGoEdit)
	if err != nil {
		t.Fatalf("WaitForDiagnosticsAfter cross-file Go edit: %v", err)
	}
	if hasDiagCode(republished.Diagnostics, "RAWGO_UNKNOWN_LIVE_ACTION") {
		t.Fatalf("expected RAWGO_UNKNOWN_LIVE_ACTION to clear after adding case \"bogusAction\":, got %+v", republished.Diagnostics)
	}
}

type customRuleDSLProvider struct{}

func (p *customRuleDSLProvider) Name() string { return "custom-dsl" }
func (p *customRuleDSLProvider) Supports(doc lsp.Document) bool {
	return doc.LanguageID == "rule-dsl"
}
func (p *customRuleDSLProvider) Analyze(_ context.Context, ac lsp.AnalysisContext) ([]lsp.Diagnostic, error) {
	if strings.Contains(ac.Document.Text, "FORBID") {
		idx := strings.Index(ac.Document.Text, "FORBID")
		return []lsp.Diagnostic{{
			Range:    lsp.ByteOffsetsToRange(ac.Document.Text, idx, idx+6),
			Severity: lsp.DiagnosticSeverityError,
			Code:     "DSL_FORBIDDEN_TOKEN",
			Source:   "custom-dsl",
			Message:  "FORBID keyword is disallowed",
		}}, nil
	}
	return nil, nil
}
func (p *customRuleDSLProvider) Complete(_ context.Context, _ lsp.AnalysisContext, _ lsp.CompletionParams) ([]lsp.CompletionItem, error) {
	return []lsp.CompletionItem{{Label: "ALLOW", Kind: lsp.CompletionItemKindKeyword}}, nil
}
func (p *customRuleDSLProvider) Hover(_ context.Context, _ lsp.AnalysisContext, _ lsp.HoverParams) (*lsp.Hover, error) {
	return &lsp.Hover{Contents: lsp.MarkupContent{Kind: lsp.MarkupKindMarkdown, Value: "**ALLOW** grants policy access"}}, nil
}
func (p *customRuleDSLProvider) Definition(_ context.Context, ac lsp.AnalysisContext, _ lsp.DefinitionParams) ([]lsp.Location, error) {
	return []lsp.Location{{URI: ac.Document.URI, Range: lsp.Range{}}}, nil
}

func TestCustomDSLPluggableProviders(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv := lsp.NewServer(lsp.ServerOptions{
		Name:                    "rule-dsl-lsp",
		DisableBuiltinProviders: true,
	})
	dsl := &customRuleDSLProvider{}
	srv.RegisterAnalyzer(dsl)
	srv.RegisterCompletionProvider(dsl)
	srv.RegisterHoverProvider(dsl)
	srv.RegisterDefinitionProvider(dsl)

	cli, cleanup := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = cleanup() }()

	if _, err := cli.Initialize(ctx, lsp.InitializeParams{}); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	_ = cli.Initialized(ctx)

	uri := "file:///policy/main.rule"
	seq := cli.DiagnosticsSeq(uri)
	_ = cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        uri,
		LanguageID: "rule-dsl",
		Version:    1,
		Text:       "RULE main { FORBID }",
	})
	pub, err := cli.WaitForDiagnosticsAfter(ctx, uri, seq)
	if err != nil || !hasDiagCode(pub.Diagnostics, "DSL_FORBIDDEN_TOKEN") {
		t.Fatalf("expected custom DSL diagnostic, got (%+v, %v)", pub.Diagnostics, err)
	}
	comps, err := cli.Completion(ctx, uri, lsp.Position{Line: 0, Character: 0})
	if err != nil || !hasCompletionLabel(comps.Items, "ALLOW") {
		t.Fatalf("expected custom DSL completion ALLOW, got (%+v, %v)", comps.Items, err)
	}
	hov, err := cli.Hover(ctx, uri, lsp.Position{Line: 0, Character: 0})
	if err != nil || hov == nil || !strings.Contains(hov.Contents.Value, "ALLOW") {
		t.Fatalf("expected custom DSL hover, got (%+v, %v)", hov, err)
	}
	defs, err := cli.Definition(ctx, uri, lsp.Position{Line: 0, Character: 0})
	if err != nil || len(defs) != 1 || defs[0].URI != uri {
		t.Fatalf("expected custom DSL definition, got (%+v, %v)", defs, err)
	}
}

func hasDiagCode(diags []lsp.Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

func hasCompletionLabel(items []lsp.CompletionItem, label string) bool {
	for _, it := range items {
		if it.Label == label {
			return true
		}
	}
	return false
}
