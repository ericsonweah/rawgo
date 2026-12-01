package editor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTextBufferEditingSelectionAndUnicode(t *testing.T) {
	buf, err := NewTextBuffer(BufferConfig{
		InitialContent: "Hello\r\nWorld\r🚀בְּרֵאשִׁית",
		Mode:           ModeCode,
		Language:       "go",
		GroupWindow:    10 * time.Millisecond,
		InsertSpaces:   true,
	})
	if err != nil {
		t.Fatalf("NewTextBuffer failed: %v", err)
	}

	// Verify CRLF and CR normalization
	wantInitial := "Hello\nWorld\n🚀בְּרֵאשִׁית"
	if got := buf.Content(); got != wantInitial {
		t.Fatalf("normalized content = %q, want %q", got, wantInitial)
	}
	if buf.LineCount() != 3 {
		t.Fatalf("LineCount = %d, want 3", buf.LineCount())
	}

	// Verify UTF-16 surrogate pair mapping around 🚀 (2 UTF-16 code units, 1 rune)
	// "Hello\nWorld\n" is 12 runes / 12 UTF-16 units. 🚀 is at rune 12 (UTF-16 12..14).
	posRocket := buf.PositionAtRune(12)
	if posRocket.Line != 3 || posRocket.Column != 1 || posRocket.UTF16Offset != 12 {
		t.Fatalf("posRocket = %+v, want Line=3 Col=1 UTF16=12", posRocket)
	}
	posAfterRocket := buf.PositionAtRune(13)
	if posAfterRocket.Line != 3 || posAfterRocket.Column != 2 || posAfterRocket.UTF16Offset != 14 {
		t.Fatalf("posAfterRocket = %+v, want Line=3 Col=2 UTF16=14", posAfterRocket)
	}
	// Mid-surrogate UTF-16 offset 13 must snap safely to rune 12 without corrupting surrogate pair
	if rOff := buf.RuneOffsetFromUTF16(13); rOff != 12 {
		t.Fatalf("RuneOffsetFromUTF16(13) = %d, want 12", rOff)
	}
	if rOff := buf.RuneOffsetFromUTF16(14); rOff != 13 {
		t.Fatalf("RuneOffsetFromUTF16(14) = %d, want 13", rOff)
	}

	// Verify reentrancy protection inside OnChange
	var reentrantErr error
	unsub := buf.OnChange(func(ev ChangeEvent) {
		_, reentrantErr = buf.ApplyTransaction(EditTransaction{
			Operations: []EditOperation{{From: 0, To: 0, Insert: "reentrant"}},
		})
	})
	_, err = buf.ApplyTransaction(EditTransaction{
		Operations:    []EditOperation{{From: 5, To: 5, Insert: " RawGo"}},
		Origin:        "input",
		AddToHistory:  true,
		ForceNewGroup: true,
	})
	unsub()
	if err != nil {
		t.Fatalf("ApplyTransaction failed: %v", err)
	}
	if reentrantErr == nil {
		t.Fatalf("expected reentrant ApplyTransaction inside OnChange to return an error")
	}
	if !buf.Dirty() {
		t.Fatalf("expected buffer to be dirty after edit")
	}

	// Verify Undo and Redo
	if _, err := buf.Undo(); err != nil {
		t.Fatalf("Undo failed: %v", err)
	}
	if buf.Content() != wantInitial {
		t.Fatalf("after Undo content = %q, want %q", buf.Content(), wantInitial)
	}
	if buf.Dirty() {
		t.Fatalf("expected buffer to be clean after undoing back to initial state")
	}
	if _, err := buf.Redo(); err != nil {
		t.Fatalf("Redo failed: %v", err)
	}
	if !strings.HasPrefix(buf.Content(), "Hello RawGo\n") {
		t.Fatalf("after Redo content = %q", buf.Content())
	}

	// Verify programmatic edit with AddToHistory: false does not pollute undo stack
	undoBefore, _ := buf.UndoDepth()
	_, err = buf.ApplyTransaction(EditTransaction{
		Operations:   []EditOperation{{From: 0, To: 0, Insert: "// header\n"}},
		Origin:       "api",
		AddToHistory: false,
	})
	if err != nil {
		t.Fatalf("programmatic ApplyTransaction failed: %v", err)
	}
	undoAfter, _ := buf.UndoDepth()
	if undoAfter != undoBefore {
		t.Fatalf("undo depth changed on AddToHistory=false: got %d, want %d", undoAfter, undoBefore)
	}

	// Verify ReadOnly enforcement
	buf.SetReadOnly(true)
	if _, err := buf.ApplyTransaction(EditTransaction{
		Operations: []EditOperation{{From: 0, To: 1, Insert: "X"}},
	}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}
	buf.SetReadOnly(false)

	// Verify FindLiteral & ReplaceLiteral
	matches := buf.FindLiteral("rawgo", false)
	if len(matches) != 1 {
		t.Fatalf("FindLiteral case-insensitive count = %d, want 1", len(matches))
	}
	replaced, err := buf.ReplaceLiteral("RawGo", "GoExtended", true, true)
	if err != nil || replaced != 1 {
		t.Fatalf("ReplaceLiteral = (%d, %v), want (1, nil)", replaced, err)
	}
	if !strings.Contains(buf.Content(), "Hello GoExtended\n") {
		t.Fatalf("expected replaced text in buffer, got %q", buf.Content())
	}

	// Verify IndentSelection & OutdentSelection
	buf.SetSelection(Selection{Anchor: 0, Focus: buf.RuneCount()})
	if _, err := buf.IndentSelection(false); err != nil {
		t.Fatalf("IndentSelection failed: %v", err)
	}
	line1, _ := buf.LineText(1)
	if !strings.HasPrefix(line1, "    ") {
		t.Fatalf("expected indented line 1, got %q", line1)
	}
	if _, err := buf.IndentSelection(true); err != nil {
		t.Fatalf("OutdentSelection failed: %v", err)
	}
	line1After, _ := buf.LineText(1)
	if strings.HasPrefix(line1After, "    ") {
		t.Fatalf("expected outdented line 1, got %q", line1After)
	}
}

func TestHighlightAndDiagnosticsAcrossLanguages(t *testing.T) {
	reg := NewExtensionRegistry()
	langs := reg.SupportedLanguages()
	wantLangs := []string{"css", "go", "html", "javascript", "json", "markdown", "shell", "sql"}
	if len(langs) != len(wantLangs) {
		t.Fatalf("SupportedLanguages = %v, want %v", langs, wantLangs)
	}

	goCode := "package main\nfunc main() {\n\tmsg := \"hello <world>\"\n\tprintln(msg)\n}\n"
	highlighted := HighlightCode("go", goCode)
	if !strings.Contains(highlighted, `class="rge-tok-keyword">package</span>`) {
		t.Fatalf("expected keyword span in highlighted Go code: %s", highlighted)
	}
	if !strings.Contains(highlighted, "&lt;world&gt;") {
		t.Fatalf("expected HTML escaping inside highlighted string: %s", highlighted)
	}

	// Verify JSON syntax diagnostics and bracket diagnostics
	badJSON := `{"name": "rawgo", "count": }`
	diags := AnalyzeDiagnostics("json", badJSON)
	if len(diags) == 0 || diags[0].Source != "json-syntax" {
		t.Fatalf("expected json-syntax diagnostic for invalid JSON, got %+v", diags)
	}

	unclosedCode := "func test() {\n\tif (true {\n\t}\n}"
	bDiags := AnalyzeDiagnostics("go", unclosedCode)
	if len(bDiags) == 0 {
		t.Fatalf("expected lexical-brackets diagnostic for unclosed '('")
	}

	// Verify custom diagnostic provider registration & cleanup
	cleanup := reg.RegisterDiagnosticProvider("custom-lint", func(language, content string) []Diagnostic {
		if strings.Contains(content, "FIXME") {
			return []Diagnostic{{Line: 1, Column: 1, Message: "FIXME found", Severity: SeverityWarning}}
		}
		return nil
	})
	customDiags := AnalyzeDiagnosticsWithRegistry(reg, "go", "// FIXME: check")
	if len(customDiags) != 1 || customDiags[0].Source != "custom-lint" {
		t.Fatalf("expected custom-lint diagnostic, got %+v", customDiags)
	}
	cleanup()
	if got := AnalyzeDiagnosticsWithRegistry(reg, "go", "// FIXME: check"); len(got) != 0 {
		t.Fatalf("expected 0 diagnostics after provider cleanup, got %+v", got)
	}
}

func TestMarkdownRenderingAndXSSResistance(t *testing.T) {
	md := strings.Join([]string{
		"# RawGo Editor Heading",
		"",
		"Paragraph with **bold**, *italic*, ~~strike~~, `inline <script>`, and [Safe Link](https://example.com \"Title\").",
		"",
		"- [x] Completed task",
		"- [ ] Pending task",
		"",
		"| Feature | Status |",
		"| :--- | :---: |",
		"| Markdown | Ready |",
		"",
		"```go",
		"func main() {}",
		"```",
		"",
		"<script>alert('xss')</script>",
		"[Malicious Link](javascript:alert(1))",
		"[Obfuscated Link](&#106;avascript:alert(1))",
		"![Bad Image](javascript:alert(2))",
	}, "\n")

	rendered := RenderMarkdown(md)

	mustContain := []string{
		`<h1 id="rge-h-rawgo-editor-heading" class="rge-md-h1">RawGo Editor Heading</h1>`,
		`<strong>bold</strong>`,
		`<em>italic</em>`,
		`<del>strike</del>`,
		`<code class="rge-md-inline-code">inline &lt;script&gt;</code>`,
		`<a class="rge-md-link" href="https://example.com" rel="noopener noreferrer" title="Title">Safe Link</a>`,
		`<input type="checkbox" disabled checked>`,
		`<table class="rge-md-table">`,
		`<span class="rge-tok-keyword">func</span>`,
		`&lt;script&gt;alert(&#39;xss&#39;)&lt;/script&gt;`,
		`href="#unsafe-url"`,
		`[Blocked Image: Bad Image]`,
	}
	for _, needle := range mustContain {
		if !strings.Contains(rendered, needle) {
			t.Errorf("RenderMarkdown missing expected fragment %q in:\n%s", needle, rendered)
		}
	}
	if strings.Contains(rendered, "<script>") || strings.Contains(strings.ToLower(rendered), "javascript:") {
		t.Fatalf("XSS vector survived RenderMarkdown:\n%s", rendered)
	}
}

func TestRichTextSchemaSanitizationAndRoundTrip(t *testing.T) {
	hostilePaste := `
		<div onclick="alert(1)" style="color:red">
			<h1>Paste <b>Title</b></h1>
			<script>window.pwned = true;</script>
			<iframe src="https://evil.example"></iframe>
			<p>Hello <strong><em>world</em></strong> with <a href="javascript:alert(1)" onclick="steal()">bad link</a> and <a href="https://rawgo.dev">good link</a>.</p>
			<ul><li data-checked="true">Task item</li></ul>
			<pre data-language="go"><code>fmt.Println("hi")</code></pre>
		</div>
	`
	doc, err := ImportRichHTML(hostilePaste)
	if err != nil {
		t.Fatalf("ImportRichHTML failed: %v", err)
	}
	if len(doc.Blocks) != 4 {
		t.Fatalf("expected 4 canonical blocks (heading, paragraph, bullet_list, code_block), got %d: %+v", len(doc.Blocks), doc.Blocks)
	}

	// Verify round-trip: Marshal -> Parse -> RenderHTML -> Import -> Marshal
	json1, err := MarshalRichDocument(doc)
	if err != nil {
		t.Fatalf("MarshalRichDocument failed: %v", err)
	}
	parsed, err := ParseRichDocument(json1)
	if err != nil {
		t.Fatalf("ParseRichDocument failed: %v", err)
	}
	html1, err := RenderRichHTML(parsed)
	if err != nil {
		t.Fatalf("RenderRichHTML failed: %v", err)
	}
	if strings.Contains(html1, "<script") || strings.Contains(html1, "<iframe") || strings.Contains(html1, "onclick") || strings.Contains(html1, "javascript:") {
		t.Fatalf("unsafe HTML survived RenderRichHTML:\n%s", html1)
	}
	reimported, err := ImportRichHTML(html1)
	if err != nil {
		t.Fatalf("re-import failed: %v", err)
	}
	html2, err := RenderRichHTML(reimported)
	if err != nil {
		t.Fatalf("second RenderRichHTML failed: %v", err)
	}
	if html1 != html2 {
		t.Fatalf("RichDocument HTML round-trip mismatch:\n--- html1 ---\n%s\n--- html2 ---\n%s", html1, html2)
	}

	// Verify ToggleRichMarkInBlock
	if err := parsed.ToggleRichMarkInBlock(parsed.Blocks[0].ID, 0, 5, RichMark{Type: MarkItalic}); err != nil {
		t.Fatalf("ToggleRichMarkInBlock failed: %v", err)
	}
	md, err := RichToMarkdown(parsed)
	if err != nil {
		t.Fatalf("RichToMarkdown failed: %v", err)
	}
	if !strings.Contains(md, "# *Paste* **Title**") {
		t.Fatalf("unexpected Markdown export:\n%s", md)
	}
}

func TestStoreServerConcurrencyConflictsAndSecurity(t *testing.T) {
	tmpDir := t.TempDir()
	store, err := NewFileStore(tmpDir, 64*1024)
	if err != nil {
		t.Fatalf("NewFileStore failed: %v", err)
	}

	csrfToken := "secret-csrf-token-123"
	srv := NewServer(ServerConfig{
		Prefix:          "/editor",
		Store:           store,
		MaxRequestBytes: 32 * 1024,
		CSRFValidator: func(r *http.Request) error {
			if r.Header.Get("X-CSRF-Token") != csrfToken {
				return errors.New("invalid csrf token")
			}
			return nil
		},
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Verify embedded assets serve cleanly with nosniff
	for _, asset := range []string{"/editor/assets/rawgo-editor.js", "/editor/assets/rawgo-editor.css"} {
		resp, err := http.Get(ts.URL + asset)
		if err != nil {
			t.Fatalf("GET %s failed: %v", asset, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", asset, resp.StatusCode)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
	}

	// 2. Verify CSRF rejection on mutating save without token
	doPut := func(docID string, token string, payload any) (*http.Response, map[string]any) {
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/editor/documents/"+docID, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-CSRF-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT failed: %v", err)
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp, body
	}

	resp, _ := doPut("doc-1", "", SaveRequest{Content: "v1"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden without CSRF token, got %d", resp.StatusCode)
	}

	// 3. Verify path traversal rejection
	for _, badID := range []string{"..%2Fetc", ".hidden", "a..b"} {
		rBad, _ := doPut(badID, csrfToken, SaveRequest{Content: "v1"})
		if rBad.StatusCode != http.StatusBadRequest && rBad.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 400/404 for bad document ID %q, got %d", badID, rBad.StatusCode)
		}
	}

	// 4. Client A creates doc-1 (revision 1)
	resp1, body1 := doPut("doc-1", csrfToken, SaveRequest{
		Title:         "Spec Doc",
		Mode:          ModeMarkdown,
		Content:       "Line 1\nLine 2\nLine 3",
		BaseRevision:  0,
		ClientSaveSeq: 10,
		ActorID:       "client-A",
	})
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("save rev 1 failed: %d %v", resp1.StatusCode, body1)
	}
	if gotSeq := int64(body1["clientSaveSeq"].(float64)); gotSeq != 10 {
		t.Fatalf("clientSaveSeq = %d, want 10", gotSeq)
	}

	// 5. Client A saves revision 2 (BaseRevision: 1)
	resp2, _ := doPut("doc-1", csrfToken, SaveRequest{
		Mode:          ModeMarkdown,
		Content:       "Line 1\nLine 2 updated by Client A\nLine 3",
		BaseRevision:  1,
		ClientSaveSeq: 11,
		ActorID:       "client-A",
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("save rev 2 failed: %d", resp2.StatusCode)
	}

	// 6. Client B (still on BaseRevision: 1) attempts to save -> must receive 409 Conflict with Diff!
	respConflict, bodyConflict := doPut("doc-1", csrfToken, SaveRequest{
		Mode:          ModeMarkdown,
		Content:       "Line 1\nLine 2 conflicting from Client B\nLine 3",
		BaseRevision:  1,
		ClientSaveSeq: 1,
		ActorID:       "client-B",
	})
	if respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for stale BaseRevision=1, got %d: %v", respConflict.StatusCode, bodyConflict)
	}
	conflictMap, ok := bodyConflict["conflict"].(map[string]any)
	if !ok || int64(conflictMap["currentRevision"].(float64)) != 2 {
		t.Fatalf("expected conflict report with currentRevision=2, got %+v", bodyConflict)
	}

	// Verify server document was NOT overwritten by the failed save
	loaded, err := store.Load(context.Background(), "doc-1")
	if err != nil || loaded.Revision != 2 || !strings.Contains(loaded.Content, "Client A") {
		t.Fatalf("server document corrupted on conflict: %+v, err=%v", loaded, err)
	}

	// 7. Client B resolves conflict with ForceOverwrite: true -> advances to revision 3
	respForce, bodyForce := doPut("doc-1", csrfToken, SaveRequest{
		Mode:           ModeMarkdown,
		Content:        "Line 1\nLine 2 merged by Client A + B\nLine 3",
		BaseRevision:   1,
		ForceOverwrite: true,
		ClientSaveSeq:  2,
		ActorID:        "client-B",
	})
	if respForce.StatusCode != http.StatusOK {
		t.Fatalf("ForceOverwrite save failed: %d %v", respForce.StatusCode, bodyForce)
	}
	docMap := bodyForce["document"].(map[string]any)
	if gotRev := int64(docMap["revision"].(float64)); gotRev != 3 {
		t.Fatalf("revision after ForceOverwrite = %d, want 3", gotRev)
	}
}

func TestStudioDefinitionsAndBlockOperations(t *testing.T) {
	store := NewMemoryStore(1024 * 1024)
	srv := NewServer(ServerConfig{
		Prefix: "/api/editor",
		Store:  store,
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Fetch EditorDefinitionManifest for "article"
	defResp, err := http.Get(ts.URL + "/api/editor/definitions/article")
	if err != nil {
		t.Fatalf("GET definition failed: %v", err)
	}
	defer defResp.Body.Close()
	if defResp.StatusCode != http.StatusOK {
		t.Fatalf("GET definition status = %d", defResp.StatusCode)
	}
	var defManifest EditorDefinitionManifest
	if err := json.NewDecoder(defResp.Body).Decode(&defManifest); err != nil {
		t.Fatalf("decode manifest failed: %v", err)
	}
	if defManifest.ID != "article" || defManifest.Mode != "block" || defManifest.Fingerprint == "" {
		t.Fatalf("unexpected manifest: %+v", defManifest)
	}

	// 2. Apply incremental block operations via <raw-editor> shorthand endpoint (/api/editor/studio-doc/ops)
	postOp := func(op map[string]any) Document {
		raw, _ := json.Marshal(map[string]any{"operation": op})
		resp, err := http.Post(ts.URL+"/api/editor/studio-doc/ops", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST ops failed: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST ops status = %d", resp.StatusCode)
		}
		var out struct {
			OK       bool     `json:"ok"`
			Document Document `json:"document"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode ops response failed: %v", err)
		}
		return out.Document
	}

	// Update initial block blk-1
	doc1 := postOp(map[string]any{
		"type":    "update_block",
		"blockId": "blk-1",
		"patch": map[string]any{
			"type":     "heading",
			"level":    2,
			"children": []map[string]any{{"text": "Studio Architecture"}},
		},
	})
	if doc1.Version != 1 || len(doc1.Blocks) != 1 || doc1.Blocks[0].Type != "heading" {
		t.Fatalf("unexpected doc after update_block: %+v", doc1)
	}

	// Insert second block
	doc2 := postOp(map[string]any{
		"type":  "insert_block",
		"index": 1,
		"block": map[string]any{
			"id":       "blk-code",
			"type":     "code",
			"language": "go",
			"code":     "package main\nfunc main() {}",
		},
	})
	if doc2.Version != 2 || len(doc2.Blocks) != 2 {
		t.Fatalf("unexpected doc after insert_block: %+v", doc2)
	}

	// Move second block to index 0
	doc3 := postOp(map[string]any{
		"type":    "move_block",
		"blockId": "blk-code",
		"toIndex": 0,
	})
	if doc3.Version != 3 || doc3.Blocks[0].ID != "blk-code" {
		t.Fatalf("unexpected doc after move_block: %+v", doc3)
	}

	// Verify shorthand GET /api/editor/studio-doc returns the populated studio blocks and version
	getResp, err := http.Get(ts.URL + "/api/editor/studio-doc")
	if err != nil {
		t.Fatalf("GET studio-doc failed: %v", err)
	}
	defer getResp.Body.Close()
	var getOut struct {
		OK       bool     `json:"ok"`
		Document Document `json:"document"`
	}
	if err := json.NewDecoder(getResp.Body).Decode(&getOut); err != nil {
		t.Fatalf("decode GET studio-doc failed: %v", err)
	}
	if getOut.Document.Version != 3 || len(getOut.Document.Blocks) != 2 {
		t.Fatalf("GET studio-doc mismatch: %+v", getOut.Document)
	}
}

func TestEditorMarkdownTableStrictCSPAndRawTokenBridge(t *testing.T) {
	md := "| Left | Center | Right |\n| :--- | :---: | ---: |\n| a | b | c |\n"
	htmlOut := RenderMarkdown(md)
	if strings.Contains(htmlOut, "style=") {
		t.Fatalf("expected zero inline style attributes for strict CSP, got:\n%s", htmlOut)
	}
	for _, wantClass := range []string{`class="rge-align-left"`, `class="rge-align-center"`, `class="rge-align-right"`} {
		if !strings.Contains(htmlOut, wantClass) {
			t.Fatalf("expected semantic alignment class %s in:\n%s", wantClass, htmlOut)
		}
	}
	cssBytes, err := AssetsFS().ReadFile("assets/rawgo-editor.css")
	if err != nil {
		t.Fatalf("read rawgo-editor.css: %v", err)
	}
	cssText := string(cssBytes)
	for _, want := range []string{"@layer components", "var(--raw-surface,", "var(--raw-text-muted,", "var(--raw-primary,", ".rge-align-center"} {
		if !strings.Contains(cssText, want) {
			t.Fatalf("expected rawgo-editor.css to contain %q", want)
		}
	}
	for _, th := range DefaultRegistry().Themes() {
		if th.Variables["--rge-tok-keyword"] == "" || th.Variables["--rge-tok-string"] == "" {
			t.Fatalf("expected builtin editor theme %q to define --rge-tok-* variables, got %+v", th.ID, th.Variables)
		}
	}
}
