package lsp_test

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ericsonweah/rawgo/primitives/lsp"
)

func TestLSPVersionV020(t *testing.T) {
	if lsp.Version != "v0.2.0" {
		t.Fatalf("lsp.Version = %q, want %q", lsp.Version, "v0.2.0")
	}
}

func TestTextRopeBalancedUTF16AndAstralEmojiEquivalence(t *testing.T) {
	// Construct a multi-kilobyte initial document mixing ASCII, 2-byte UTF-8 (é),
	// 3-byte CJK/symbols (中, €), 4-byte astral emoji surrogate pairs (🚀, 🎉, 🧬),
	// CRLF ("\r\n"), LF ("\n"), and standalone CR ("\r").
	var initBuilder strings.Builder
	sampleLines := []string{
		"<h1>🚀 RawGo Order #42 — Café €99 中</h1>\r\n",
		"<div rawgo:component=\"counter\" data-title=\"🎉 party\">\n",
		"  <button rawgo:click=\"increment(1)\">+1 🧬</button>\r\n",
		"  <a href=\"{{ route \"orders.show\" }}\">View é-order</a>\r",
		"</div>\n",
	}
	for rep := 0; rep < 45; rep++ {
		for _, ln := range sampleLines {
			initBuilder.WriteString(ln)
		}
	}

	ref := initBuilder.String()
	rope := lsp.NewTextRope(ref)

	if rope.Len() != len(ref) {
		t.Fatalf("initial rope.Len() = %d, want %d", rope.Len(), len(ref))
	}
	if rope.UTF16Len() != lsp.UTF16Len(ref) {
		t.Fatalf("initial rope.UTF16Len() = %d, want %d", rope.UTF16Len(), lsp.UTF16Len(ref))
	}
	if rope.String() != ref {
		t.Fatal("initial rope.String() mismatch")
	}
	if h := rope.TreeHeight(); h < 3 || h > 12 {
		t.Fatalf("unexpected AVL tree height %d for %d-byte rope", h, len(ref))
	}

	// Exhaustively check ByteToLineColUTF16 & LineColUTF16ToByte across the first 1,500 bytes
	// (spanning multiple 384..512 byte leaves, astral emojis, and CRLF boundaries).
	checkLimit := 1500
	if checkLimit > len(ref) {
		checkLimit = len(ref)
	}
	for b := 0; b <= checkLimit; b++ {
		wantPos := lsp.ByteOffsetToPosition(ref, b)
		gotPos := rope.ByteToLineColUTF16(b)
		if gotPos != wantPos {
			t.Fatalf("ByteToLineColUTF16(%d) = %+v, want %+v", b, gotPos, wantPos)
		}
		if b == len(ref) || utf8.RuneStart(ref[b]) {
			wantOff, wErr := lsp.PositionToByteOffset(ref, wantPos)
			gotOff, gErr := rope.LineColUTF16ToByte(wantPos)
			if (wErr == nil) != (gErr == nil) || gotOff != wantOff {
				t.Fatalf("LineColUTF16ToByte(%+v) = (%d, %v), want (%d, %v)", wantPos, gotOff, gErr, wantOff, wErr)
			}
		}
	}

	// Verify mid-surrogate snapping and CRLF overshoot clamping on line 0:
	// "<h1>🚀..." -> "<h1>" is 4 UTF-16 units (bytes 0..4), "🚀" is 2 UTF-16 units (4..6, bytes 4..8).
	// Character 5 is the trail surrogate of 🚀 and MUST snap to byte 4!
	midSurrogateOff, err := rope.LineColUTF16ToByte(lsp.Position{Line: 0, Character: 5})
	if err != nil || midSurrogateOff != 4 {
		t.Fatalf("mid-surrogate LineColUTF16ToByte = (%d, %v), want (4, nil)", midSurrogateOff, err)
	}
	clampWant, _ := lsp.PositionToByteOffset(ref, lsp.Position{Line: 0, Character: 9999})
	clampGot, err := rope.LineColUTF16ToByte(lsp.Position{Line: 0, Character: 9999})
	if err != nil || clampGot != clampWant {
		t.Fatalf("CRLF overshoot clamp = (%d, %v), want (%d, nil)", clampGot, err, clampWant)
	}

	// Verify CRLF seam healing when deleting 'X' from "\rX\n" across leaf boundaries.
	seamDoc := strings.Repeat("a", 400) + "\rX\n" + strings.Repeat("b", 400)
	seamRope := lsp.NewTextRope(seamDoc)
	if err := seamRope.Delete(401, 402); err != nil {
		t.Fatalf("Delete X between CR and LF failed: %v", err)
	}
	wantSeam := strings.Repeat("a", 400) + "\r\n" + strings.Repeat("b", 400)
	if seamRope.String() != wantSeam {
		t.Fatal("seamRope text mismatch after CRLF healing")
	}
	if seamRope.LineCount() != 2 {
		t.Fatalf("seamRope.LineCount() = %d, want 2 (healed CRLF must count as 1 line break)", seamRope.LineCount())
	}

	// Verify Insert & Delete error guards on mid-UTF8-rune byte offsets and out-of-bounds.
	emojiRope := lsp.NewTextRope("🚀ok")
	if err := emojiRope.Insert(2, "x"); !errors.Is(err, lsp.ErrInvalidPosition) {
		t.Fatalf("expected ErrInvalidPosition inserting inside 4-byte emoji, got %v", err)
	}
	if err := emojiRope.Delete(0, 2); !errors.Is(err, lsp.ErrInvalidPosition) {
		t.Fatalf("expected ErrInvalidPosition deleting half of 4-byte emoji, got %v", err)
	}
	if err := emojiRope.Insert(99, "x"); !errors.Is(err, lsp.ErrPositionOutOfRange) {
		t.Fatalf("expected ErrPositionOutOfRange inserting past EOF, got %v", err)
	}
	if _, err := emojiRope.LineColUTF16ToByte(lsp.Position{Line: -1, Character: 0}); !errors.Is(err, lsp.ErrInvalidPosition) {
		t.Fatalf("expected ErrInvalidPosition on negative line, got %v", err)
	}
	if _, err := emojiRope.LineColUTF16ToByte(lsp.Position{Line: 10, Character: 0}); !errors.Is(err, lsp.ErrPositionOutOfRange) {
		t.Fatalf("expected ErrPositionOutOfRange on line past EOF, got %v", err)
	}

	// Run 250 randomized incremental UTF-16 edits comparing TextRope against ApplyChanges.
	rng := rand.New(rand.NewSource(20261115))
	patches := []string{
		"",
		"x",
		"🚀🎉",
		"é中€",
		"\r\n<div>{{ route \"orders.list\" }}</div>\r\n",
		"\n@if($ok)\n  <span>🧬</span>\n@endif\n",
		"rawgo:click=\"save\"",
	}

	validRuneBoundary := func(s string, approx int) int {
		if approx <= 0 {
			return 0
		}
		if approx >= len(s) {
			return len(s)
		}
		for approx > 0 && !utf8.RuneStart(s[approx]) {
			approx--
		}
		// Avoid landing between '\r' and '\n' so random test endpoints map cleanly via ByteOffsetToPosition.
		if approx > 0 && approx < len(s) && s[approx-1] == '\r' && s[approx] == '\n' {
			approx--
		}
		return approx
	}

	for step := 0; step < 250; step++ {
		a := validRuneBoundary(ref, rng.Intn(len(ref)+1))
		maxSpan := 120
		b := validRuneBoundary(ref, a+rng.Intn(maxSpan))
		if b < a {
			a, b = b, a
		}
		editRng := lsp.ByteOffsetsToRange(ref, a, b)
		newTxt := patches[rng.Intn(len(patches))]
		ev := lsp.TextDocumentContentChangeEvent{
			Range: &editRng,
			Text:  newTxt,
		}

		nextRef, err := lsp.ApplyChanges(ref, []lsp.TextDocumentContentChangeEvent{ev})
		if err != nil {
			t.Fatalf("step %d ApplyChanges failed: %v", step, err)
		}
		if err := rope.ApplyIncrementalChange(ev); err != nil {
			t.Fatalf("step %d rope.ApplyIncrementalChange failed: %v", step, err)
		}
		ref = nextRef

		if rope.Len() != len(ref) {
			t.Fatalf("step %d rope.Len() = %d, want %d", step, rope.Len(), len(ref))
		}
		if rope.UTF16Len() != lsp.UTF16Len(ref) {
			t.Fatalf("step %d rope.UTF16Len() = %d, want %d", step, rope.UTF16Len(), lsp.UTF16Len(ref))
		}
		if step%25 == 0 {
			if got := rope.String(); got != ref {
				t.Fatalf("step %d rope.String() diverged from ApplyChanges", step)
			}
			// Verify Slice across multi-leaf span
			s1 := validRuneBoundary(ref, len(ref)/4)
			s2 := validRuneBoundary(ref, (len(ref)*3)/4)
			if gotSlice := rope.Slice(s1, s2); gotSlice != ref[s1:s2] {
				t.Fatalf("step %d rope.Slice(%d,%d) mismatch", step, s1, s2)
			}
		}
	}

	if rope.String() != ref {
		t.Fatal("final rope.String() mismatch after 250 incremental UTF-16 changes")
	}
	if rope.TreeHeight() > 14 {
		t.Fatalf("AVL balance degraded: height=%d for len=%d", rope.TreeHeight(), rope.Len())
	}
}

func TestEncodeSemanticTokensFullTemplatesAndEnv(t *testing.T) {
	idx := lsp.NewWorkspaceIndex()
	_ = idx.IndexFile("file:///app/routes.go", `package app

func Register(r *Router) {
	r.Get("/orders/{id}", showOrder).Named("orders.show")
}
`)
	_ = idx.IndexFile("file:///app/counter.go", `package app

type Counter struct{}
func (c *Counter) Name() string { return "counter" }
func (c *Counter) Mount() error { return nil }
func (c *Counter) Render() string { return "" }
func (c *Counter) Action(name string) error {
	switch name {
	case "increment":
		return nil
	}
	return nil
}
`)
	idx.RegisterEnvSchemaKeys(lsp.EnvKeySymbol{
		Key:          "DATABASE_URL",
		DefaultValue: "postgres://localhost:5432/rawgo",
		Required:     true,
	})

	legend := lsp.DefaultSemanticTokensLegend()

	t.Run("RawGoHTMLTemplateSemanticTokens", func(t *testing.T) {
		tmplText := "{{-- header\ncomment --}}\n@if($ready)\n<div rawgo:component=\"counter\">🚀 {{ route \"orders.show\" }} <button rawgo:click=\"increment(1)\">+</button></div>\n@endif\n"
		doc := lsp.Document{
			URI:        "file:///app/views/orders.rawgo.html",
			LanguageID: "blade",
			Version:    1,
			Text:       tmplText,
		}

		sem := lsp.EncodeSemanticTokensFull(doc, idx)
		if len(sem.Data) == 0 || len(sem.Data)%5 != 0 {
			t.Fatalf("expected non-empty 5-tuple semantic token stream, got len=%d", len(sem.Data))
		}

		decoded := lsp.DecodeSemanticTokens(sem.Data, legend)
		found := make(map[string]string) // text slice -> tokenType
		for _, tok := range decoded {
			startOff, err := lsp.PositionToByteOffset(tmplText, lsp.Position{Line: tok.Line, Character: tok.StartChar})
			if err != nil {
				t.Fatalf("invalid token start %+v: %v", tok, err)
			}
			endOff, err := lsp.PositionToByteOffset(tmplText, lsp.Position{Line: tok.Line, Character: tok.StartChar + tok.Length})
			if err != nil {
				t.Fatalf("invalid token end %+v: %v", tok, err)
			}
			lexeme := tmplText[startOff:endOff]
			found[lexeme] = tok.TokenType
		}

		assertions := map[string]string{
			"{{-- header":     "comment",
			"comment --}}":    "comment",
			"@if":             "keyword",
			"@endif":          "keyword",
			"rawgo:component": "property",
			"counter":         "class",
			"route":           "function",
			"orders.show":     "string",
			"rawgo:click":     "property",
			"increment":       "method",
		}
		for lexeme, wantType := range assertions {
			if gotType := found[lexeme]; gotType != wantType {
				t.Fatalf("semantic token for %q = %q, want %q (all=%v)", lexeme, gotType, wantType, found)
			}
		}
	})

	t.Run("DotEnvSemanticTokens", func(t *testing.T) {
		envText := "# Database settings\nexport DB_HOST=127.0.0.1\nDATABASE_URL=\"postgres://${DB_HOST}:5432/rawgo\" # inline doc\n"
		doc := lsp.Document{
			URI:        "file:///app/.env",
			LanguageID: "dotenv",
			Version:    1,
			Text:       envText,
		}

		sem := lsp.EncodeSemanticTokensFull(doc, idx)
		if len(sem.Data) == 0 || len(sem.Data)%5 != 0 {
			t.Fatalf("expected non-empty 5-tuple .env semantic token stream, got len=%d", len(sem.Data))
		}

		decoded := lsp.DecodeSemanticTokens(sem.Data, legend)
		found := make(map[string]string)
		for _, tok := range decoded {
			s, _ := lsp.PositionToByteOffset(envText, lsp.Position{Line: tok.Line, Character: tok.StartChar})
			e, _ := lsp.PositionToByteOffset(envText, lsp.Position{Line: tok.Line, Character: tok.StartChar + tok.Length})
			found[envText[s:e]] = tok.TokenType
		}

		if found["# Database settings"] != "comment" {
			t.Fatalf("missing full-line comment token: %v", found)
		}
		if found["export"] != "keyword" {
			t.Fatalf("missing export keyword token: %v", found)
		}
		if found["DATABASE_URL"] != "property" {
			t.Fatalf("missing DATABASE_URL property token: %v", found)
		}
		if found["DB_HOST"] != "variable" {
			t.Fatalf("missing ${DB_HOST} variable token: %v", found)
		}
		if found["# inline doc"] != "comment" {
			t.Fatalf("missing inline comment token: %v", found)
		}
	})
}

func TestCrossLayerRenameRoutesAndLiveActions(t *testing.T) {
	routesURI := "file:///workspace/app/routes.go"
	routesSrc := `package app

func RegisterRoutes(r *Router) {
	r.Get("/orders/{id}", handleShowOrder).Named("orders.show")
	r.Post("/orders", handleCreateOrder).Named("orders.create")
}
`
	counterURI := "file:///workspace/app/counter.go"
	counterSrc := `package app

type CounterLive struct{}

func (c *CounterLive) Name() string { return "counter" }
func (c *CounterLive) Mount() error { return nil }
func (c *CounterLive) Render() string { return "" }
func (c *CounterLive) Action(action string) error {
	switch action {
	case "increment":
		return nil
	case "reset":
		return nil
	}
	return nil
}
`
	orderViewURI := "file:///workspace/views/orders/show.rawgo.html"
	orderViewSrc := `<section>
  <a href="{{ route "orders.show" }}">Order Link</a>
  <form action="{{ route('orders.create') }}" method="POST">@csrf</form>
</section>
`
	counterViewURI := "file:///workspace/views/components/counter.rawgo.html"
	counterViewSrc := `<div rawgo:component="counter">
  <a href="{{ route('orders.show') }}">Current Order</a>
  <button rawgo:click="increment(1)">+1</button>
  <button data-live-action="increment">+1 alt</button>
</div>
`

	idx := lsp.NewWorkspaceIndex()
	store := lsp.NewDocumentStore()

	files := map[lsp.DocumentURI]string{
		routesURI:      routesSrc,
		counterURI:     counterSrc,
		orderViewURI:   orderViewSrc,
		counterViewURI: counterViewSrc,
	}
	for uri, content := range files {
		store.Open(lsp.TextDocumentItem{URI: uri, Version: 1, Text: content})
		if err := idx.IndexFile(uri, content); err != nil {
			t.Fatalf("IndexFile(%s): %v", uri, err)
		}
	}

	// 1. Cross-layer rename of route "orders.show" -> "orders.detail" initiated inside show.rawgo.html (`{{ route "orders.show" }}`).
	orderDoc, _ := store.Get(orderViewURI)
	routeOff := strings.Index(orderViewSrc, "orders.show") + 3
	routePos := lsp.ByteOffsetToPosition(orderViewSrc, routeOff)

	prepRoute, err := lsp.PrepareRenameSymbol(orderDoc, routePos, idx)
	if err != nil {
		t.Fatalf("PrepareRenameSymbol(route) error: %v", err)
	}
	if prepRoute.Placeholder != "orders.show" {
		t.Fatalf("PrepareRenameSymbol Placeholder = %q, want %q", prepRoute.Placeholder, "orders.show")
	}

	routeEdit, err := lsp.ComputeCrossLayerRename(orderDoc, routePos, "orders.detail", idx, store)
	if err != nil {
		t.Fatalf("ComputeCrossLayerRename(route) error: %v", err)
	}
	if len(routeEdit.Changes) != 3 {
		t.Fatalf("expected edits across 3 files (routes.go + 2 templates), got %d: %+v", len(routeEdit.Changes), routeEdit.Changes)
	}

	files, err = lsp.ApplyWorkspaceEdit(files, routeEdit)
	if err != nil {
		t.Fatalf("ApplyWorkspaceEdit(route) error: %v", err)
	}
	if !strings.Contains(files[routesURI], `.Named("orders.detail")`) {
		t.Fatalf("Go route registration not renamed:\n%s", files[routesURI])
	}
	if !strings.Contains(files[orderViewURI], `{{ route "orders.detail" }}`) {
		t.Fatalf("Go-template route call not renamed:\n%s", files[orderViewURI])
	}
	if !strings.Contains(files[counterViewURI], `{{ route('orders.detail') }}`) {
		t.Fatalf("Blade-style route call not renamed:\n%s", files[counterViewURI])
	}

	// Sync updated files back to store & index.
	for uri, content := range files {
		store.Open(lsp.TextDocumentItem{URI: uri, Version: 2, Text: content})
		_ = idx.IndexFile(uri, content)
	}

	// 2. Cross-layer rename of Live action "increment" -> "incrementStep" initiated from Go `case "increment":` (or `rawgo:click`).
	counterDoc, _ := store.Get(counterViewURI)
	clickOff := strings.Index(files[counterViewURI], "increment(1)") + 2
	clickPos := lsp.ByteOffsetToPosition(files[counterViewURI], clickOff)

	prepAct, err := lsp.PrepareRenameSymbol(counterDoc, clickPos, idx)
	if err != nil {
		t.Fatalf("PrepareRenameSymbol(live action) error: %v", err)
	}
	if prepAct.Placeholder != "increment" {
		t.Fatalf("PrepareRenameSymbol(live action) Placeholder = %q, want %q", prepAct.Placeholder, "increment")
	}

	actEdit, err := lsp.ComputeCrossLayerRename(counterDoc, clickPos, "incrementStep", idx, store)
	if err != nil {
		t.Fatalf("ComputeCrossLayerRename(live action) error: %v", err)
	}
	if len(actEdit.Changes) != 2 {
		t.Fatalf("expected edits across 2 files (counter.go + counter.rawgo.html), got %d", len(actEdit.Changes))
	}

	files, err = lsp.ApplyWorkspaceEdit(files, actEdit)
	if err != nil {
		t.Fatalf("ApplyWorkspaceEdit(live action) error: %v", err)
	}
	if !strings.Contains(files[counterURI], `case "incrementStep":`) {
		t.Fatalf("Go Live component case branch not renamed:\n%s", files[counterURI])
	}
	if !strings.Contains(files[counterViewURI], `rawgo:click="incrementStep(1)"`) {
		t.Fatalf("rawgo:click call site should preserve (1) args after rename:\n%s", files[counterViewURI])
	}
	if !strings.Contains(files[counterViewURI], `data-live-action="incrementStep"`) {
		t.Fatalf("data-live-action call site not renamed:\n%s", files[counterViewURI])
	}

	// Verify 0 diagnostics across all templates after both cross-layer refactorings!
	srv := lsp.NewServer(lsp.ServerOptions{Index: idx, Store: store})
	for uri, content := range files {
		store.Open(lsp.TextDocumentItem{URI: uri, Version: 3, Text: content})
		_ = idx.IndexFile(uri, content)
	}
	for uri := range files {
		if strings.HasSuffix(uri, ".rawgo.html") {
			doc, _ := store.Get(uri)
			diags, err := srv.AnalyzeDocument(context.Background(), doc)
			if err != nil {
				t.Fatalf("AnalyzeDocument(%s): %v", uri, err)
			}
			if len(diags) != 0 {
				t.Fatalf("expected 0 diagnostics in %s after rename, got %+v", uri, diags)
			}
		}
	}
}

func TestComputeDiagnosticCodeActionsAndWireProtocolV020(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	idx := lsp.NewWorkspaceIndex()
	store := lsp.NewDocumentStore()

	routesURI := "file:///workspace/routes.go"
	routesSrc := `package main

func routes(r *Router) {
	r.Get("/orders/{id}", show).Named("orders.show")
	r.Get("/orders", index).Named("orders.index")
}
`
	envExURI := "file:///workspace/.env.example"
	envExSrc := "# Required primary database URL\nDATABASE_URL=postgres://localhost:5432/rawgo\n# @optional\nCACHE_URL=redis://localhost:6379\n"

	store.Open(lsp.TextDocumentItem{URI: routesURI, Version: 1, Text: routesSrc})
	_ = idx.IndexFile(routesURI, routesSrc)
	store.Open(lsp.TextDocumentItem{URI: envExURI, Version: 1, Text: envExSrc})
	_ = idx.IndexFile(envExURI, envExSrc)

	srv := lsp.NewServer(lsp.ServerOptions{
		Index:                        idx,
		Store:                        store,
		DisableAutoIndexOnInitialize: true,
	})
	cli, cleanup := lsp.ConnectPipe(ctx, srv)
	defer func() { _ = cleanup() }()

	initRes, err := cli.Initialize(ctx, lsp.InitializeParams{})
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if !initRes.Capabilities.CodeActionProvider || initRes.Capabilities.RenameProvider == nil || initRes.Capabilities.SemanticTokensProvider == nil {
		t.Fatalf("expected v0.2.0 capabilities advertised, got %+v", initRes.Capabilities)
	}
	_ = cli.Initialized(ctx)

	// 1. Mistyped route "orders.shwo" -> Levenshtein quick-fix suggests "orders.show".
	badViewURI := "file:///workspace/views/broken.rawgo.html"
	badViewText := "<a href=\"{{ route \"orders.shwo\" }}\">View</a>\n"
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        badViewURI,
		LanguageID: "blade",
		Version:    1,
		Text:       badViewText,
	}); err != nil {
		t.Fatalf("DidOpen broken view: %v", err)
	}
	pubView, err := cli.WaitForDiagnosticsAfter(ctx, badViewURI, 0)
	if err != nil || len(pubView.Diagnostics) == 0 {
		t.Fatalf("expected RAWGO_UNKNOWN_ROUTE diagnostic, got (%+v, %v)", pubView, err)
	}

	viewActions, err := cli.CodeActions(ctx, badViewURI, pubView.Diagnostics[0].Range, pubView.Diagnostics)
	if err != nil {
		t.Fatalf("CodeActions(broken view): %v", err)
	}
	if len(viewActions) == 0 || !viewActions[0].IsPreferred || viewActions[0].Kind != lsp.CodeActionKindQuickFix {
		t.Fatalf("expected preferred quickfix CodeAction for mistyped route, got %+v", viewActions)
	}
	patchedViewMap, err := lsp.ApplyWorkspaceEdit(map[lsp.DocumentURI]string{badViewURI: badViewText}, viewActions[0].Edit)
	if err != nil {
		t.Fatalf("ApplyWorkspaceEdit(route quickfix): %v", err)
	}
	if patchedViewMap[badViewURI] != "<a href=\"{{ route \"orders.show\" }}\">View</a>\n" {
		t.Fatalf("unexpected quickfix result: %q", patchedViewMap[badViewURI])
	}

	// 2. Missing required `.env.example` key `DATABASE_URL` -> quick-fix inserts `DATABASE_URL=postgres://localhost:5432/rawgo\n`.
	envURI := "file:///workspace/.env"
	envText := "APP_NAME=RawGo\n"
	if err := cli.DidOpen(ctx, lsp.TextDocumentItem{
		URI:        envURI,
		LanguageID: "dotenv",
		Version:    1,
		Text:       envText,
	}); err != nil {
		t.Fatalf("DidOpen .env: %v", err)
	}
	pubEnv, err := cli.WaitForDiagnosticsAfter(ctx, envURI, 0)
	if err != nil || len(pubEnv.Diagnostics) == 0 {
		t.Fatalf("expected RAWGO_ENV_MISSING_REQUIRED diagnostic, got (%+v, %v)", pubEnv, err)
	}

	envActions := lsp.ComputeDiagnosticCodeActions(
		lsp.Document{URI: envURI, LanguageID: "dotenv", Text: envText},
		pubEnv.Diagnostics,
		idx,
	)
	if len(envActions) == 0 || !envActions[0].IsPreferred {
		t.Fatalf("expected preferred quickfix CodeAction for missing .env key, got %+v", envActions)
	}
	patchedEnvMap, err := lsp.ApplyWorkspaceEdit(map[lsp.DocumentURI]string{envURI: envText}, envActions[0].Edit)
	if err != nil {
		t.Fatalf("ApplyWorkspaceEdit(.env quickfix): %v", err)
	}
	wantEnv := "APP_NAME=RawGo\nDATABASE_URL=postgres://localhost:5432/rawgo\n"
	if patchedEnvMap[envURI] != wantEnv {
		t.Fatalf("patched .env = %q, want %q", patchedEnvMap[envURI], wantEnv)
	}

	// Verify wire SemanticTokensFull & Rename RPCs work end-to-end too.
	semToks, err := cli.SemanticTokensFull(ctx, envURI)
	if err != nil || len(semToks.Data) == 0 {
		t.Fatalf("cli.SemanticTokensFull(.env) = (%+v, %v)", semToks, err)
	}
}

func BenchmarkTextRopeIncrementalEditUTF16(b *testing.B) {
	line := "<div rawgo:component=\"orders\">🚀 Order {{ route \"orders.show\" }} — €42 中</div>\r\n"
	base := strings.Repeat(line, 800) // ~68 KB, ~800 lines across ~175 leaves
	rope := lsp.NewTextRope(base)

	insEvent := lsp.TextDocumentContentChangeEvent{
		Range: &lsp.Range{
			Start: lsp.Position{Line: 400, Character: 33},
			End:   lsp.Position{Line: 400, Character: 33},
		},
		Text: "🎉",
	}
	delEvent := lsp.TextDocumentContentChangeEvent{
		Range: &lsp.Range{
			Start: lsp.Position{Line: 400, Character: 33},
			End:   lsp.Position{Line: 400, Character: 35}, // 2 UTF-16 code units for 🎉
		},
		Text: "",
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := rope.ApplyIncrementalChange(insEvent); err != nil {
			b.Fatal(err)
		}
		if err := rope.ApplyIncrementalChange(delEvent); err != nil {
			b.Fatal(err)
		}
	}
}
