// Command editor-showcase demonstrates standalone usage of rawgo-editor
// in an ordinary Go net/http application without MVC.
//
// It demonstrates:
//   - Progressive enhancement of a native HTML <form> + <textarea> baseline (works with or without JS).
//   - Multiple simultaneous editor instances on one page (Go Source Code, Markdown with Safe Live Preview, and Structured Rich-Text).
//   - Explicit load/save, bounded autosave, and two-client optimistic concurrency conflict detection & resolution.
//   - Application-supplied custom diagnostic and command extensions.
//   - Explicit lifecycle mounting and complete disposal.
package main

import (
	"context"
	"flag"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/editor"
)

// NewShowcaseHandler constructs the complete standalone net/http handler for the editor showcase.
func NewShowcaseHandler() (http.Handler, *editor.Server) {
	store := editor.NewMemoryStore(2 * 1024 * 1024)
	ctx := context.Background()

	// Seed 1: Source-code document
	_, _ = store.Save(ctx, editor.SaveRequest{
		ID:       "main-go",
		Title:    "main.go",
		Mode:     editor.ModeCode,
		Language: "go",
		Content: strings.Join([]string{
			"package main",
			"",
			"import \"fmt\"",
			"",
			"// TODO: verify custom diagnostic provider highlights this line",
			"func main() {",
			"\tfmt.Println(\"RawGo Editor — Zero Dependencies 🚀\")",
			"}",
		}, "\n"),
		BaseRevision: 0,
		ActorID:      "showcase-seed",
	})

	// Seed 2: Markdown authoring document
	_, _ = store.Save(ctx, editor.SaveRequest{
		ID:       "architecture-md",
		Title:    "ARCHITECTURE.md",
		Mode:     editor.ModeMarkdown,
		Language: "markdown",
		Content: strings.Join([]string{
			"# RawGo Editor Architecture",
			"",
			"RawGo Editor provides **zero-dependency** browser editing with:",
			"",
			"- [x] Source code & plain-text editing",
			"- [x] Safe CommonMark + GFM live preview",
			"- [x] Canonical structured rich-text (`RichDocument` schema v1)",
			"",
			"| Mode | Serialization | XSS Sanitized |",
			"| :--- | :--- | :---: |",
			"| `code` | UTF-8 LF source | Yes |",
			"| `markdown` | CommonMark + GFM | Yes |",
			"| `richtext` | Canonical JSON AST | Yes |",
		}, "\n"),
		BaseRevision: 0,
		ActorID:      "showcase-seed",
	})

	// Seed 3: Structured Rich-Text document
	richDoc, _ := editor.ImportRichHTML(`
		<h2>Release Notes</h2>
		<p>Welcome to <strong>rawgo-editor</strong> structured rich-text authoring with <a href="https://rawgo.dev">safe links</a>.</p>
		<ul>
			<li data-checked="true">Canonical JSON schema validation</li>
			<li data-checked="false">Paste sanitization &amp; round-trip guarantees</li>
		</ul>
	`)
	_, _ = store.Save(ctx, editor.SaveRequest{
		ID:           "release-notes-rich",
		Title:        "Release Notes (Rich Text)",
		Mode:         editor.ModeRichText,
		RichContent:  richDoc,
		BaseRevision: 0,
		ActorID:      "showcase-seed",
	})

	// Register an application-owned extension diagnostic provider outside rawgo-editor's core
	reg := editor.NewExtensionRegistry()
	reg.RegisterDiagnosticProvider("app-todo-checker", func(language, content string) []editor.Diagnostic {
		var out []editor.Diagnostic
		lines := strings.Split(editor.NormalizeNewlines(content), "\n")
		for idx, line := range lines {
			if col := strings.Index(line, "TODO:"); col != -1 {
				out = append(out, editor.Diagnostic{
					Line:     idx + 1,
					Column:   col + 1,
					Message:  "Application policy: resolve TODO before release",
					Severity: editor.SeverityInfo,
					Source:   "app-todo-checker",
				})
			}
		}
		return out
	})

	editorSrv := editor.NewServer(editor.ServerConfig{
		Prefix:   "/editor",
		Store:    store,
		Registry: reg,
	})

	mux := http.NewServeMux()
	mux.Handle("/editor/", editorSrv)

	// Native HTML form submission endpoint (functions with or without client-side JS)
	mux.HandleFunc("/submit-form", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form data", http.StatusBadRequest)
			return
		}
		docID := r.FormValue("document_id")
		if docID == "" {
			docID = "main-go"
		}
		content := r.FormValue("content")
		res, err := store.Save(r.Context(), editor.SaveRequest{
			ID:             docID,
			Mode:           editor.ModeCode,
			Language:       "go",
			Content:        content,
			ForceOverwrite: true,
			ActorID:        "native-form-submit",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Form Saved</title></head><body><h1>Form Submitted Successfully</h1><p data-saved-revision="%d">Saved document <strong>%s</strong> at revision %d.</p><pre id="submitted-content">%s</pre><p><a href="/">Back to Showcase</a></p></body></html>`,
			res.Document.Revision,
			html.EscapeString(res.Document.ID),
			res.Document.Revision,
			html.EscapeString(res.Document.Content),
		)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		codeDoc, _ := store.Load(r.Context(), "main-go")
		taWidget := editor.RenderTextareaWidget(editor.TextareaWidgetConfig{
			ID:           "showcase-code-textarea",
			Name:         "content",
			Label:        "Go Source Code (Progressive <textarea> inside native <form>)",
			Value:        codeDoc.Content,
			Mode:         editor.ModeCode,
			Language:     "go",
			DocumentID:   "main-go",
			Endpoint:     "/editor/documents/main-go",
			AutosaveMs:   1500,
			StorageScope: "showcase-user",
			Rows:         10,
		})

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; object-src 'none'")
		_, _ = fmt.Fprintf(w, showcaseHTMLTemplate, taWidget)
	})

	return mux, editorSrv
}

const showcaseHTMLTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="color-scheme" content="light dark">
  <title>RawGo Editor Showcase — Zero-Dependency Full-Stack Editing</title>
  <link rel="stylesheet" href="/editor/assets/rawgo-editor.css">
  <style>
    body {
      font-family: ui-sans-serif, system-ui, -apple-system, sans-serif;
      margin: 0;
      padding: 24px;
      background: light-dark(#f8fafc, #0b1120);
      color: light-dark(#0f172a, #f8fafc);
    }
    main {
      max-width: 1120px;
      margin: 0 auto;
      display: flex;
      flex-direction: column;
      gap: 24px;
    }
    .showcase-card {
      padding: 18px;
      border: 1px solid light-dark(#cbd5e1, #334155);
      border-radius: 12px;
      background: light-dark(#ffffff, #1e293b);
    }
    .showcase-actions {
      display: flex;
      gap: 10px;
      margin-top: 12px;
      align-items: center;
    }
  </style>
</head>
<body>
  <main>
    <header>
      <h1>RawGo Editor Showcase</h1>
      <p>100%% Zero-Third-Party-Dependency Source Code, Safe Markdown, and Structured Rich-Text Editing.</p>
    </header>

    <section class="showcase-card" aria-labelledby="sec-code">
      <h2 id="sec-code">1. Source Code Editor &amp; Progressive Native Form Submission</h2>
      <form id="code-form" method="POST" action="/submit-form">
        <input type="hidden" name="document_id" value="main-go">
        %s
        <div class="showcase-actions">
          <button type="submit" class="rge-btn" id="native-submit-btn">Submit Native HTML Form</button>
          <button type="button" class="rge-btn" id="ext-insert-banner-btn">Run Custom Extension Command</button>
        </div>
      </form>
    </section>

    <section class="showcase-card" aria-labelledby="sec-md">
      <h2 id="sec-md">2. Markdown Authoring with Safe Live Preview &amp; Conflict Resolution</h2>
      <div id="markdown-editor-mount"></div>
      <div class="showcase-actions">
        <button type="button" class="rge-btn" id="simulate-conflict-btn">Simulate Concurrent Remote Edit (Trigger 409 Conflict)</button>
      </div>
    </section>

    <section class="showcase-card" aria-labelledby="sec-rich">
      <h2 id="sec-rich">3. Structured Rich-Text Authoring &amp; Disposable Instance</h2>
      <div id="richtext-editor-mount"></div>
      <div class="showcase-actions">
        <button type="button" class="rge-btn" id="dispose-rich-btn">Unmount &amp; Dispose Rich-Text Instance</button>
      </div>
    </section>
  </main>

  <script src="/editor/assets/rawgo-editor.js"></script>
  <script>
    (async function bootShowcase() {
      const keepAlive = setInterval(() => {}, 40);
      try {
        // 1. Enhance native <textarea> inside <form>
        const enhanced = RawGoEditor.enhanceAll();
        const codeEditor = enhanced[0];
        if (codeEditor) {
          await codeEditor.load();
          // Attach an application-owned extension
          codeEditor.use((editorInstance) => {
            editorInstance.keymap.set('app.insertHeader', () => {
              editorInstance.applyEdit({
                from: 0,
                to: 0,
                insert: '// Verified by RawGo Editor Extension\n',
                origin: 'extension',
                forceNewGroup: true
              });
            });
            return () => editorInstance.keymap.delete('app.insertHeader');
          });
          document.getElementById('ext-insert-banner-btn').addEventListener('click', () => {
            codeEditor.executeCommand('app.insertHeader');
          });
        }

        // 2. Mount Markdown editor
        const mdEditor = RawGoEditor.create('#markdown-editor-mount', {
          documentId: 'architecture-md',
          mode: 'markdown',
          language: 'markdown',
          endpoint: '/editor/documents/architecture-md',
          previewVisible: true
        });
        await mdEditor.load();

        document.getElementById('simulate-conflict-btn').addEventListener('click', async () => {
          await fetch('/editor/documents/architecture-md', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              id: 'architecture-md',
              mode: 'markdown',
              content: mdEditor.getValue() + '\n\n> Concurrent server revision committed by colleague.\n',
              baseRevision: mdEditor.baseRevision,
              actorId: 'colleague-client'
            })
          });
          mdEditor.applyEdit({
            from: mdEditor.getValue().length,
            to: mdEditor.getValue().length,
            insert: '\n\nLocal unsaved note.\n',
            origin: 'input',
            forceNewGroup: true
          });
          await mdEditor.save();
        });

        // 3. Mount Structured Rich-Text editor
        const richEditor = RawGoEditor.create('#richtext-editor-mount', {
          documentId: 'release-notes-rich',
          mode: 'richtext',
          endpoint: '/editor/documents/release-notes-rich',
          previewVisible: true
        });
        await richEditor.load();

        document.getElementById('dispose-rich-btn').addEventListener('click', () => {
          richEditor.destroy();
        });

        window.__showcaseEditors = { codeEditor, mdEditor, richEditor };
        document.body.dataset.showcaseReady = 'true';
      } finally {
        clearInterval(keepAlive);
      }
    })();
  </script>
</body>
</html>
`

func main() {
	addr := flag.String("addr", "127.0.0.1:8092", "HTTP listen address")
	flag.Parse()

	handler, _ := NewShowcaseHandler()
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("rawgo-editor showcase listening on http://%s", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}
