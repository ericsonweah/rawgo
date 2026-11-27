# `examples/highlight-showcase`

Standalone Go documentation application demonstrating `github.com/ericsonweah/rawgo/primitives/highlight` (`rawgo-code-highlighter`) without MVC or any third-party dependency.

## Demonstrated Capabilities

1. **Server-Rendered Documentation Blocks**: Go, HTML + RawGo Blade + embedded `<style>` CSS + `<script>` JS, PostgreSQL (`ThemeDark`), and untrusted security payload neutralization.
2. **Inline Code Highlighting**: `HighlightInline` inside prose paragraphs.
3. **Custom Language Extension**: Registers a `dotenv` (`.env`) tokenizer via `Registry.RegisterLanguage`.
4. **Strict Content-Security-Policy**: Serves `/assets/highlight.css` and `/assets/highlight.js` under `default-src 'none'; style-src 'self'; script-src 'self'`.
5. **Structured Token API**: `/api/tokenize` endpoint returning `TokenizeResult` JSON.

## Run & Verify

```bash
cd examples/highlight-showcase
GOWORK=off go vet ./...
GOWORK=off go test -race -v ./...
GOWORK=off go run .
```
