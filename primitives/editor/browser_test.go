package editor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func findChromeBinary() string {
	candidates := []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"google-chrome",
		"chromium",
		"chromium-browser",
	}
	for _, c := range candidates {
		if strings.HasPrefix(c, "/") {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		} else if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

func TestBrowserHeadlessEndToEndSuite(t *testing.T) {
	chromeBin := findChromeBinary()
	if chromeBin == "" {
		t.Skip("Headless Chrome/Chromium binary not found; skipping real browser verification")
	}

	store := NewMemoryStore(2 * 1024 * 1024)
	_, err := store.Save(context.Background(), SaveRequest{
		ID:           "shared-doc",
		Title:        "Shared Markdown Spec",
		Mode:         ModeMarkdown,
		Language:     "markdown",
		Content:      "# Initial Heading\n\nInitial paragraph.",
		BaseRevision: 0,
		ActorID:      "seed",
	})
	if err != nil {
		t.Fatalf("seed Save failed: %v", err)
	}

	editorSrv := NewServer(ServerConfig{
		Prefix: "/editor",
		Store:  store,
	})

	mux := http.NewServeMux()
	mux.Handle("/editor/", editorSrv)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Strict CSP: zero unsafe-eval!
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; object-src 'none'")
		_, _ = fmt.Fprint(w, browserTestHTMLPage)
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless=new",
		"--user-data-dir="+t.TempDir(),
		"--disable-gpu",
		"--no-sandbox",
		"--disable-dev-shm-usage",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		"--virtual-time-budget=10000",
		"--dump-dom",
		ts.URL+"/",
	)
	cmd.Env = append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Headless Chrome execution failed: %v\nOutput:\n%s", err, string(out))
	}
	dom := string(out)
	if !strings.Contains(dom, `data-test-status="PASS"`) {
		t.Fatalf("Browser test suite did not pass. Dumped DOM:\n%s", dom)
	}
}

const browserTestHTMLPage = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="color-scheme" content="light dark">
  <title>rawgo-editor Headless Browser Verification</title>
  <link rel="stylesheet" href="/editor/assets/rawgo-editor.css">
</head>
<body>
  <main>
    <h1>rawgo-editor Browser Verification</h1>
    <form id="native-form">
      <label for="progressive-ta">Progressive Textarea</label>
      <textarea id="progressive-ta" name="body" data-rawgo-editor="true" data-mode="code" data-language="go" data-document-id="form-doc">package main</textarea>
    </form>
    <div id="md-mount"></div>
    <div id="rich-mount"></div>
    <pre id="test-log"></pre>
  </main>
  <script src="/editor/assets/rawgo-editor.js"></script>
  <script>
    (async function runSuite() {
      const keepAlive = setInterval(() => {}, 40);
      const logEl = document.getElementById('test-log');
      const assert = (cond, msg) => {
        if (!cond) throw new Error('Assertion failed: ' + msg);
      };

      try {
        // 1. Progressive enhancement of <textarea> + native form sync
        const enhanced = RawGoEditor.enhanceAll();
        assert(enhanced.length === 1, 'Expected 1 progressively enhanced textarea');
        const codeEditor = enhanced[0];
        codeEditor.applyEdit({ from: 12, to: 12, insert: '\nfunc main() {}', origin: 'input', forceNewGroup: true });
        const formTa = document.getElementById('progressive-ta');
        assert(formTa.value.includes('func main() {}'), 'Underlying <textarea> must stay synchronized for form submit');

        // 2. Undo/Redo + Programmatic edit history isolation + Unicode/Emoji/BiDi
        assert(codeEditor.canUndo() === true, 'Expected canUndo after edit');
        codeEditor.undo();
        assert(codeEditor.getValue() === 'package main', 'Expected undo to restore initial content');
        codeEditor.redo();
        assert(codeEditor.getValue().includes('func main() {}'), 'Expected redo to restore edit');

        const depthBefore = codeEditor.getHistoryDepth().undo;
        codeEditor.setValue('// 🚀 שלום\npackage main\nfunc main() {}\n', { addToHistory: false, preserveHistory: true });
        assert(codeEditor.getHistoryDepth().undo === depthBefore, 'Programmatic setValue(addToHistory:false) must not increase undo depth');
        codeEditor.moveCaret(5, false);
        assert(codeEditor.getSelection().focus > 0, 'Expected Unicode code-point caret movement');

        // 3. IME Composition handling
        codeEditor.textareaEl.dispatchEvent(new CompositionEvent('compositionstart'));
        assert(codeEditor.composing === true, 'Expected composing=true during IME composition');
        codeEditor.textareaEl.value = codeEditor.getValue() + '// 東京\n';
        codeEditor.textareaEl.dispatchEvent(new CompositionEvent('compositionend', { data: '東京' }));
        assert(codeEditor.composing === false && codeEditor.getValue().includes('東京'), 'Expected IME composition commit');

        // 4. Find & Replace + Indentation
        const matches = codeEditor.findLiteral('main');
        assert(matches.length === 2, 'Expected 2 literal matches for main');
        const repCount = codeEditor.replaceAll('main', 'entry');
        assert(repCount === 2 && codeEditor.getValue().includes('func entry()'), 'Expected replaceAll to update 2 occurrences');

        // 5. Markdown instance + Live Safe Preview XSS resistance + Persistence + Conflict resolution
        const mdEditor = RawGoEditor.create('#md-mount', {
          documentId: 'shared-doc',
          mode: 'markdown',
          language: 'markdown',
          endpoint: '/editor/documents/shared-doc',
          previewVisible: true
        });
        await mdEditor.load();
        assert(mdEditor.baseRevision === 1, 'Expected loaded revision 1');

        // Inject hostile XSS payload into Markdown editor and verify preview neutralizes it
        mdEditor.setValue('# Safe Preview\n\n<script>window.__xssExecuted = true;<\/script>\n\n[Bad](javascript:window.__xssExecuted=true)\n', { addToHistory: true });
        const previewHTML = mdEditor.previewPaneEl.innerHTML;
        assert(!previewHTML.includes('<script>'), 'Preview must not contain raw <script>');
        assert(window.__xssExecuted === undefined, 'XSS payload must never execute');

        // 6. Out-of-order / Concurrent typing during save protection
        const savePromise = mdEditor.save();
        // Mutate locally while save is in flight
        mdEditor.applyEdit({ from: mdEditor.getValue().length, to: mdEditor.getValue().length, insert: '\n Concurrent edit while saving!', origin: 'input', forceNewGroup: true });
        await savePromise;
        assert(mdEditor.baseRevision === 2, 'Save should advance baseRevision to 2');
        assert(mdEditor.isDirty() === true, 'Editor must remain dirty because newer local edits occurred while save was in-flight');
        await mdEditor.save();
        assert(mdEditor.baseRevision === 3 && mdEditor.isDirty() === false, 'Second save should commit newer edits as rev 3 and mark clean');

        // 7. Optimistic Concurrency Conflict Detection (simulate concurrent client saving rev 4)
        await fetch('/editor/documents/shared-doc', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            id: 'shared-doc',
            mode: 'markdown',
            content: '# Server Concurrent Change (Rev 4)\n',
            baseRevision: 3,
            actorId: 'other-client'
          })
        });
        // mdEditor still has baseRevision === 3; saving now must trigger 409 Conflict!
        mdEditor.applyEdit({ from: 0, to: 0, insert: 'Local conflicting change\n', origin: 'input', forceNewGroup: true });
        const conflictResp = await mdEditor.save();
        assert(mdEditor.statusState === 'conflict' && mdEditor.lastConflict.currentRevision === 4, 'Expected conflict state against server rev 4');
        assert(mdEditor.conflictBannerEl.hidden === false, 'Conflict banner must become visible');

        // Resolve conflict via Force Overwrite -> rev 5
        await mdEditor.resolveConflictForceOverwrite();
        assert(mdEditor.baseRevision === 5 && mdEditor.statusState === 'saved', 'Expected conflict resolution to advance to rev 5');

        // 8. Structured Rich-Text instance + HTML Paste Sanitization + Round-Trip
        const richEditor = RawGoEditor.create('#rich-mount', {
          documentId: 'rich-doc',
          mode: 'richtext',
          storageScope: 'tenant-acme'
        });
        const sanitizedDoc = RawGoEditor.importRichHTMLInBrowser(
          '<div onclick="window.__xssExecuted=1"><h2>Rich <strong>Header</strong></h2><script>window.__xssExecuted=2<\/script><p>Body with <a href="javascript:alert(1)">bad</a> and <a href="https://rawgo.dev">good</a></p></div>'
        );
        richEditor.setRichDocument(sanitizedDoc, { addToHistory: true });
        const exportedRich = richEditor.getRichDocument();
        assert(exportedRich.blocks.length === 2 && exportedRich.blocks[0].type === 'heading', 'Expected canonical RichDocument blocks');
        assert(window.__xssExecuted === undefined, 'Rich-text paste sanitizer must block XSS');

        // 9. Local Draft Recovery & Scoped Cleanup
        assert(richEditor.loadLocalDraft() !== null, 'Expected local draft to be saved for dirty richEditor');
        const clearedCount = RawGoEditor.clearLocalDrafts('rawgo_editor_draft', 'tenant-acme');
        assert(clearedCount >= 1 && richEditor.loadLocalDraft() === null, 'Expected scoped draft cleanup');

        // 10. Complete Lifecycle Disposal
        richEditor.destroy();
        assert(document.getElementById('rich-mount').children.length === 0, 'Destroyed editor must remove its DOM subtree');

        logEl.textContent = 'ALL_BROWSER_ASSERTIONS_PASSED';
        document.body.dataset.testStatus = 'PASS';
      } catch (err) {
        logEl.textContent = 'FAIL: ' + (err && err.stack ? err.stack : String(err));
        document.body.dataset.testStatus = 'FAIL';
      } finally {
        clearInterval(keepAlive);
      }
    })();
  </script>
</body>
</html>
`
