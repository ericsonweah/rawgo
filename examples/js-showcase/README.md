# `examples/js-showcase` — Standalone `rawgo-js` Reference Application

Demonstrates `github.com/ericsonweah/rawgo/primitives/js` in two modes without `github.com/ericsonweah/rawgo/mvc`:

1. **Plain Static HTML (Zero Go Server Required)**:
   Open [`static/index.html`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/examples/js-showcase/static/index.html) directly in a browser to exercise `rawgo-js.iife.js` (`data-rg-state`, `data-rg-text`, `data-rg-show`, `data-rg-model`, `data-rg-on:click`, `data-rg-bind:disabled`).
2. **Ordinary Go `net/http` Server (`main.go`)**:
   Mounts `js.NewAssetHandler("/_js")`, renders `<script type="importmap">` via `js.ImportMapHTML`, embeds safe JSON state via `js.StateScriptHTML`, validates `POST /tasks` with `422 Unprocessable Entity` field error binding via `js.WriteValidationErrors`, swaps sanitized HTML fragments (`GET /tasks/partial`), and triggers full-page reload recovery via `js.TriggerFullPageReload`.

## Run & Verify

```bash
cd examples/js-showcase
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -v ./...
```
