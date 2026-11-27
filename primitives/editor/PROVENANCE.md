# Provenance & Dependency Compliance (`rawgo-editor`)

## 1. Zero-Dependency Guarantee

`github.com/ericsonweah/rawgo/primitives/editor` (`package editor`) is a 100% self-contained RawGo primitive:
- `go.mod` declares only `module github.com/ericsonweah/rawgo/primitives/editor` and `go 1.27`.
- Zero third-party Go modules, zero `golang.org/x/...` packages, zero CGo libraries, and zero sibling RawGo primitive imports.
- `assets/rawgo-editor.js` and `assets/rawgo-editor.css` are written in 100% vanilla JavaScript and CSS using standard browser APIs (`DOMParser`, `AbortController`, `CompositionEvent`, `CustomEvent`, `localStorage`, `fetch`). Zero third-party JS editor engines (no CodeMirror, Monaco, ProseMirror, TipTap, Quill, Ace, Marked, or DOMPurify) are bundled, copied, or referenced.

## 2. Relationship to Other RawGo Primitives & Legacy `frontend/editor`

- **Lexical Syntax Highlighting (`highlight.go`)**: Written specifically for `rawgo-editor` with rune-offset token spans (`Token`, `TokenizeCode`, `HighlightCode`) and structural diagnostics (`AnalyzeDiagnostics`). While conceptually aligned with `primitives/highlight`, `primitives/editor` maintains its own self-contained scanner and does not import `github.com/ericsonweah/rawgo/primitives/highlight`.
- **Legacy `frontend/editor/` Compatibility**: `assets/rawgo-editor.js` registers the `<raw-editor>` custom element (if not already registered) backed by `RawGoEditorInstance`, preserving declarative `<raw-editor>` usage while providing the complete `RawGoEditor` API.
- **Cross-Copy Maintenance**: Any security improvements to URL scheme sanitization (`SanitizeURL`) or lexical token rules should be evaluated across `primitives/editor`, `primitives/html`, and `primitives/highlight`.
