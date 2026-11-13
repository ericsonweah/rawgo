# `github.com/ericsonweah/rawgo/examples/lsp-showcase`

Ordinary-Go standalone showcase for `github.com/ericsonweah/rawgo/primitives/lsp` (zero `mvc` imports).

Demonstrates:
1. Indexing a mini full-stack workspace containing Go HTTP routes, a Go Live component (`OrderCounter`), Blade HTML templates with UTF-16 emoji surrogate pairs, i18n JSON locale catalogs (`en`, `fr`), `.env`, and `.env.example`.
2. Running a live `Content-Length` framed JSON-RPC 2.0 `Client` <-> `Server` session.
3. Receiving push diagnostics for broken `route('...')` / `data-live-action="..."` / `.env` references and fixing them via incremental UTF-16 `textDocument/didChange` edits.
4. Autocomplete (`textDocument/completion`), Markdown hover (`textDocument/hover`), workspace symbols (`workspace/symbol`), and Go-to-Definition (`textDocument/definition`) jumping from `.blade.html` directly to exact `.go` file lines and columns.

## Run & Test

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go run .
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -race -count=1 -v ./...
```
