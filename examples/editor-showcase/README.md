# `examples/editor-showcase` — Standalone `rawgo-editor` Consumer

This standalone application demonstrates consuming `github.com/ericsonweah/rawgo/primitives/editor` (`rawgo-editor`) directly in an ordinary Go `net/http` server **without** MVC.

## Demonstrated Workflows

1. **Progressive Enhancement & Native `<form>` Submission Baseline**:
   - Renders a standard `<label>` + `<textarea>` inside `<form method="POST" action="/submit-form">` via `editor.RenderTextareaWidget`.
   - Functions without JavaScript as a native HTML form control, and progressively upgrades into a syntax-highlighted code editor when `rawgo-editor.js` loads.
2. **Multiple Simultaneous Editor Instances on One Page**:
   - Instance 1: Go source-code editor (`mode="code"`, `language="go"`).
   - Instance 2: CommonMark + GFM Markdown editor (`mode="markdown"`) with live safe preview.
   - Instance 3: Canonical structured Rich-Text editor (`mode="richtext"`) with explicit unmount/disposal (`richEditor.destroy()`).
3. **Explicit Load/Save, Autosave & Optimistic Concurrency Conflict Resolution**:
   - Includes a button to simulate a concurrent colleague saving a newer server revision, triggering `HTTP 409 Conflict` with a structured diff and interactive resolution banner (`Keep Local` vs `Accept Server Revision`).
4. **Application-Owned Extensions**:
   - Registers a custom Go `DiagnosticProvider` (`app-todo-checker`) and a custom JS command extension (`app.insertHeader`) outside `rawgo-editor`'s dependency graph.

## Verification

```bash
cd examples/editor-showcase
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -v ./...
```
