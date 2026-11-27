# Changelog — `rawgo-editor` (`github.com/ericsonweah/rawgo/primitives/editor`)

## `v0.1.0` (2026-11-06)

### Added
- **Standalone Go Module (`github.com/ericsonweah/rawgo/primitives/editor`)**:
  - `TextBuffer` (`document.go`) with UTF-8 validation, CRLF/CR->LF normalization, Byte/Rune/UTF-16/Line/Column coordinate translation, `Selection`, `MoveCaret`, `ApplyTransaction`, reentrancy protection, bounded `Undo`/`Redo` with transaction grouping, `FindLiteral`, `ReplaceLiteral`, and `IndentSelection`.
  - `HighlightCode`, `TokenizeCode`, `LexicalCompletions`, `AnalyzeDiagnostics`, and `ExtensionRegistry` (`highlight.go`) supporting `go`, `javascript`/`typescript`, `html`, `css`, `json`, `markdown`, `sql`, and `shell`.
  - CommonMark-aligned + GFM Markdown parser and safe HTML preview renderer (`markdown.go`) with `SanitizeURL` and `AllowSafeInlineHTML`.
  - Canonical structured Rich-Text document schema `RichDocument` v1 (`richtext.go`) with `ValidateAndNormalize`, `ParseRichDocument`, `MarshalRichDocument`, `RenderRichHTML`, `ImportRichHTML` / `SanitizeHTML`, `RichToMarkdown`, and `ToggleRichMarkInBlock`.
  - Revisioned `DocumentStore` (`MemoryStore`, `FileStore`) and hardened `http.Handler` (`Server`, `RenderTextareaWidget`) in `store_and_server.go` with optimistic concurrency conflict detection (`409 Conflict` + LCS `DiffLine` report), monotonic `ClientSaveSeq`, CSRF/Authorizer hooks, and path traversal protection.
- **Embedded Browser Editing Engine (`assets/rawgo-editor.js`, `assets/rawgo-editor.css`)**:
  - `RawGoEditor.create`, `RawGoEditor.enhanceAll`, `<raw-editor>` custom element, roving `tabindex` accessible toolbar, `light-dark()` adaptive CSS theme, IME composition handling, out-of-order autosave protection, conflict resolution banner, scoped `localStorage` draft recovery, and complete `destroy()` disposal.
