# `rawgo-editor` (`github.com/ericsonweah/rawgo/primitives/editor`)

`rawgo-editor` is RawGo's 100% zero-third-party-dependency, independently usable, embeddable browser editing system and Go backend for **source-code / plain-text editing**, **CommonMark + GFM Markdown authoring with safe live preview**, and **canonical structured rich-text authoring**.

## 1. Repository Audit & Capability Matrix

Prior to `primitives/editor` (`v0.1.0`), the repository contained only a partial prototype under `frontend/editor/` (`RawEditor.js`, `RawEditorState.js`, `EditorRealtimeClient.js`, `enterprise/`, `studio/`) with no Go backend module, broken imports (`../components/DocsCode.js`), full-DOM replacement on every edit, and no tests.

| Capability | Legacy `frontend/editor/` | `primitives/editor` (`rawgo-editor v0.1.0`) | Status |
| :--- | :--- | :--- | :--- |
| **Standalone Go Module (`go.mod`)** | Missing (unpackaged JS files only) | `github.com/ericsonweah/rawgo/primitives/editor` (zero external or sibling deps) | **Verified** |
| **Source Code & Plain-Text Editing** | Basic `<textarea>` inside code block | `TextBuffer` + `RawGoEditor` (`code`, `plaintext`) with line numbers, wrap, indent/outdent | **Verified** |
| **Bounded Undo/Redo & Grouping** | Missing (delegated to unimplemented method) | Bounded `HistoryEntry` stack (200 steps), 600ms typing grouping, `AddToHistory` control | **Verified** |
| **Unicode, Emoji, BiDi & IME Composition** | Unhandled | Surrogate-pair safe `RuneOffsetFromUTF16`, `compositionstart`/`compositionend` tracking | **Verified** |
| **Find & Replace / Go-to-Line** | Missing | Literal & case-insensitive `FindLiteral`, `ReplaceLiteral`, `goToLine`, Find/Replace UI bar | **Verified** |
| **Lexical Syntax Highlighting** | Missing (`DocsCode.js` import missing) | Built-in Go + JS lexical scanner for `go`, `javascript`/`ts`, `html`, `css`, `json`, `markdown`, `sql`, `shell` | **Verified** |
| **Safe Markdown Authoring & Preview** | Manifest placeholder only | CommonMark-aligned + GFM parser (tables, task lists, fenced code, autolinks) + XSS sanitizer | **Verified** |
| **Structured Rich-Text Schema (`RichDocument`)** | Untyped block list (`p`, `h2`, `quote`, `code`) without marks or sanitizer | Canonical `RichDocument` v1 schema (`paragraph`, `heading`, `code_block`, `blockquote`, `bullet_list`, `ordered_list`, `list_item`, `horizontal_rule`, `table`; marks: `bold`, `italic`, `code`, `strikethrough`, `link`) with HTML paste sanitizer & lossless round-trip | **Verified** |
| **Native `<form>` + `<textarea>` Baseline** | Missing | `RenderTextareaWidget` + `RawGoEditor.enhanceAll()` progressive enhancement | **Verified** |
| **Autosave & Revision Conflict Detection** | Unbounded debounce; overwrote state on error | Monotonic `clientSaveSeq` (never marks newer edits clean on stale response) + `409 Conflict` with LCS `DiffLine` report | **Verified** |
| **Local Draft Recovery** | Missing | Scoped `localStorage` draft store (`storagePrefix:scope:docId`) with byte quota, TTL, and opt-out | **Verified** |

---

## 2. Supported Modes & Document Serialization Contracts

| Mode | Constant | Canonical Serialization | Primary Capabilities |
| :--- | :--- | :--- | :--- |
| **Code** | `ModeCode` (`"code"`) | UTF-8 string with LF (`\n`) line endings | Line numbers, lexical syntax highlighting (8 built-in languages), delimiter/JSON structural diagnostics, Tab/Shift+Tab block indentation, line commenting (`Mod-/`), literal find/replace, go-to-line. |
| **Plain Text** | `ModePlainText` (`"plaintext"`) | UTF-8 string with LF (`\n`) line endings | Line numbers, word wrap toggle (`Alt-Z`), bounded undo/redo, literal find/replace, Unicode/BiDi/IME support. |
| **Markdown** | `ModeMarkdown` (`"markdown"`) | CommonMark + GFM UTF-8 Markdown source | Split-pane or toggled live safe HTML preview (`RenderMarkdown`), formatting commands (`Mod-B`, `Mod-I`, `Mod-E`, `Mod-K`), GFM tables, task lists (`- [x]`), fenced code blocks with lexical highlighting. |
| **Rich Text** | `ModeRichText` (`"richtext"`) | Canonical `RichDocument` JSON (`schemaVersion: 1`) | Structured block & inline mark AST (`ValidateAndNormalize`), HTML clipboard paste sanitization (`ImportRichHTML`), deterministic HTML rendering (`RenderRichHTML`), and Markdown export (`RichToMarkdown`). |

### Lexical Assistance vs. Semantic Diagnostics
`rawgo-editor` provides **built-in lexical tokenization, keyword/snippet completion (`LexicalCompletions`), delimiter balance checking (`lexical-brackets`), and JSON syntax validation (`json-syntax`)** with zero external dependencies. Full compiler/type-checker semantic analysis can be attached by consuming applications via `ExtensionRegistry.RegisterDiagnosticProvider(name, fn)`.

---

## 3. Quickstart

### Standalone Go `net/http` Server
```go
package main

import (
	"net/http"
	"github.com/ericsonweah/rawgo/primitives/editor"
)

func main() {
	store := editor.NewMemoryStore(2 * 1024 * 1024)
	editorSrv := editor.NewServer(editor.ServerConfig{
		Prefix: "/editor",
		Store:  store,
	})

	mux := http.NewServeMux()
	mux.Handle("/editor/", editorSrv)
	http.ListenAndServe("127.0.0.1:8080", mux)
}
```

### Browser Initialization & Lifecycle Disposal
```html
<link rel="stylesheet" href="/editor/assets/rawgo-editor.css">
<script src="/editor/assets/rawgo-editor.js"></script>
<script>
  // 1. Progressively enhance all <textarea data-rawgo-editor="true"> form controls
  const enhanced = RawGoEditor.enhanceAll();

  // 2. Or mount programmatically onto any container element
  const instance = RawGoEditor.create('#editor-mount', {
    documentId: 'readme-md',
    mode: 'markdown',
    language: 'markdown',
    endpoint: '/editor/documents/readme-md',
    autosaveMs: 1500,
    storageScope: 'user-42',
    recoverDraft: true
  });
  await instance.load();

  // 3. Explicit cleanup when unmounting
  instance.destroy();
</script>
```

---

## 4. Event Ordering, Reentrancy & Extension Ownership

1. **Synchronous `change` Emission**: Buffer mutations (`ApplyTransaction`, `Undo`, `Redo`, `ReplaceDocument`) update buffer state, selection, and history atomically before invoking `OnChange` / `editor.on('change', fn)` listeners in registration order.
2. **Reentrancy Prohibition**: Calling `ApplyTransaction` or mutating editor state synchronously from inside a `change` listener returns an explicit error (`reentrant edit transaction during change notification is not allowed`) rather than corrupting undo history or listener state.
3. **Extension Ownership & Cleanup**: Both Go (`RegisterDiagnosticProvider`, `RegisterCommand`, `RegisterTheme`) and JS (`editor.use(extFn)`) return deterministic cleanup functions. Calling `editor.destroy()` automatically executes all registered extension cleanups, aborts all DOM listeners via `AbortController`, clears timers, and aborts in-flight `fetch` requests.

---

## 5. Isolated Verification

```bash
cd primitives/editor
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run='^$' -bench=. -benchmem .
```
