# `github.com/ericsonweah/rawgo/primitives/lsp` (`v0.2.0`)

**Standalone, Zero-Third-Party-Dependency Language Server Protocol (LSP 3.17) Primitive, Balanced UTF-16 `TextRope`, Semantic Tokens, Cross-Layer Refactoring & Full-Stack Workspace Intelligence Engine for Go.**

`github.com/ericsonweah/rawgo/primitives/lsp` (`package lsp`, `Version = "v0.2.0"`) implements the LSP 3.17 base wire protocol, JSON-RPC 2.0 session & request-cancellation lifecycle, $O(\log N)$ balanced UTF-16 incremental `TextRope` buffers, 5-tuple delta-encoded semantic tokens, cross-layer Go <-> Template rename refactoring, diagnostic quick-fix code actions, full-stack cross-language workspace indexing (Go AST + Blade/RawGo HTML templates + i18n JSON catalogs + `.env` schemas), and pluggable custom DSL intelligence interfaces using **only the Go standard library**.

- **100% Go Standard Library Only**: Zero third-party packages, zero `golang.org/x/...` dependencies, `CGO_ENABLED=0`, and zero sibling RawGo imports.
- **Zero Import Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/lsp` starts zero goroutines, opens zero sockets, and touches zero filesystem paths. Sessions run explicitly under caller-supplied `context.Context`.
- **Standalone & Composable**: Use `Server` out-of-the-box for full-stack RawGo workspaces, drive LSP servers headlessly in tests via `Client` / `ConnectPipe`, or set `DisableBuiltinProviders: true` and register custom `Analyzer`, `CompletionProvider`, `HoverProvider`, and `DefinitionProvider` implementations for custom domain-specific languages.

---

## Architecture Overview

| Component | Responsibility |
| --- | --- |
| `FrameReader` / `FrameWriter` | Exact `Content-Length: <N>\r\n\r\n<JSON>` wire framing over `io.Reader` / `io.Writer` with bounded headers (`8 KiB`) and configurable `MaxContentLength` DoS bound (default `16 MiB`). |
| `Position` / `Range` / `Location` | LSP 3.17 `utf-16` code-unit <-> UTF-8 byte offset translation (`ByteOffsetToPosition`, `PositionToByteOffset`, `ByteOffsetsToRange`, `RangeToByteOffsets`, `UTF16Len`, `PathToURI`, `URIToPath`). |
| `DocumentStore` | Thread-safe in-memory buffer store (`didOpen`, full & ranged UTF-16 `didChange`, `didSave`, `didClose`). |
| `TextRope` (`v0.2.0`) | AVL-balanced binary tree of UTF-8 chunks maintaining $O(1)$ subtree byte length, newline count, and UTF-16 code-unit metrics for $O(\log N)$ incremental edits (`Insert`, `Delete`, `ApplyIncrementalChange`, `LineColUTF16ToByte`, `ByteToLineColUTF16`, `Slice`, `String`) with strict UTF-8 rune and CRLF seam preservation. |
| `SemanticTokens` (`v0.2.0`) | LSP 3.17 5-tuple delta-encoded semantic tokens (`SemanticTokensLegend`, `EncodeSemanticTokensFull`, `DecodeSemanticTokens`) for `.rawgo.html` / `.blade.html` directives, routes, Live components/actions, helpers, and `.env` keys, interpolations, values, and comments. |
| Cross-Layer Rename & Quick Fixes (`v0.2.0`) | Coordinated `WorkspaceEdit` refactoring (`PrepareRenameSymbol`, `ComputeCrossLayerRename`) across Go route/Live-action declarations and all `.rawgo.html` `{{ route "..." }}` / `rawgo:click="..."` call sites, plus `ComputeDiagnosticCodeActions` suggesting nearest Damerau-Levenshtein route/action/directive fixes and `.env.example` required key insertions. |
| `WorkspaceIndex` | Concurrent full-stack symbol graph (`IndexWorkspace(rootDir)`, live incremental `IndexFile(uri, text)` re-indexing on unsaved edits, `RegisterTranslations`, `RegisterEnvSchemaKeys`). |
| `Server` & `Client` | Full JSON-RPC 2.0 lifecycle (`initialize`, `initialized`, `shutdown`, `exit`), in-flight `$/cancelRequest` context cancellation, push & pull diagnostics, completion, hover, definition, document symbols, workspace symbols, semantic tokens, prepareRename/rename, and code actions. |

---

## UTF-16 Position Math Guarantees

Per LSP 3.17, `utf-16` is the mandatory baseline position encoding negotiated between language servers and editors:

- **BMP Runes (`U+0000..U+FFFF`)**: ASCII (`1` UTF-8 byte), Latin/Cyrillic (`2` UTF-8 bytes, e.g. `é`), and CJK/symbols (`3` UTF-8 bytes, e.g. `中`, `€`) count as **`1` UTF-16 code unit**.
- **Supplementary-Plane Runes (`U+10000..U+10FFFF`)**: `4`-byte UTF-8 characters such as emoji (`🚀` `U+1F680`, `🎉` `U+1F389`) encode as UTF-16 surrogate pairs and count as **`2` UTF-16 code units**.
- **Surrogate & CRLF Safety**:
  - `PositionToByteOffset` never returns a byte offset that splits a multi-byte UTF-8 rune; a `Character` offset landing on a trail surrogate snaps cleanly to the start of that code point.
  - `\r\n` (CRLF), `\n` (LF), and standalone `\r` (CR) line terminators are handled per LSP 3.17; characters exceeding line length clamp immediately before the line terminator without splitting `\r\n`.

---

## Built-In Full-Stack Analyzers

1. **Go Source Symbol Indexer (`go/token`, `go/parser`, `go/ast`)**:
   - **HTTP Routes**: Extracts fluent registrations (`.Get("/orders/{id}", h).Named("orders.show")`, `.Post(...).Name(...)`), Go 1.22+ `Handle("GET /users/{id}", ...)` / `HandleFunc(...)`, `RegisterRoute(...)`, and `.Group("/prefix")` prefixes with exact URI, UTF-16 range, line, column, HTTP verb, URL pattern, handler, and route name.
   - **Live Components**: Identifies structs implementing `Mount` / `Action` / `Render`, resolves component names (`Name() string`, `RegisterComponent`, or kebab-case struct names), and extracts every `case "actionName":` switch branch inside `Action(...)` methods with exact `case` line/column ranges.
   - **Reusable Operations**: Extracts `RegisterOperation("incident.create", ...)` declarations.
2. **Blade / RawGo / HTML Template Analyzer (`BladeProvider`)**:
   - Validates balanced block directives (`@if`/`@endif`, `@foreach`/`@endforeach`, `@forelse`/`@endforelse`, `@section`/`@endsection`, `@verbatim`/`@endverbatim`, etc.), balanced `{{ ... }}` / `{!! ... !!}` / `{{-- ... --}}` delimiters, unknown `@` directives (ignoring `<script>`/`<style>` CSS `@media` rules and email addresses), and `{!! ... !!}` unescaped raw output XSS advisories.
   - Validates `route('...')` and `url('...')` against indexed Go HTTP routes.
   - Validates `@include('...')` and `@extends('...')` partial/layout existence in the workspace.
   - Validates `data-live-component="..."`, `@live('...')`, and `data-live-action="..."` against indexed Go Live components and their `Action` switch cases.
   - Validates `t('...')` and `@lang('...')` against indexed locale JSON catalogs (`locales/*.json`, `lang/*.json`, `i18n/*.json`, `*.i18n.json`) or registered translations.
3. **`.env` & Config Schema Analyzer (`EnvProvider`)**:
   - Detects duplicate keys, malformed `KEY=VALUE` assignments, unclosed quotes, unresolved `${VAR}` variable interpolations, and missing required keys declared in `.env.example` (respecting `# @optional` annotations).

---

## Standalone Stdio Binary Example

```go
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ericsonweah/rawgo/primitives/lsp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := lsp.NewServer()
	if err := srv.ServeStdio(ctx); err != nil {
		os.Exit(1)
	}
	os.Exit(srv.ExitCode())
}
```

---

## Editor Setup

Build the standalone stdio server binary (`go build -o rawgo-lsp ./cmd/rawgo-lsp`) and configure your editor:

### 1. Neovim (`vim.lsp.start`)

Add to `init.lua` or `ftplugin/html.lua`:

```lua
vim.filetype.add({
  pattern = {
    [".*%.blade%.html"] = "blade",
    [".*%.rawgo%.html"] = "blade",
    ["%.env.*"] = "dotenv",
  },
})

vim.api.nvim_create_autocmd("FileType", {
  pattern = { "blade", "html", "go", "dotenv", "json" },
  callback = function(args)
    vim.lsp.start({
      name = "rawgo-lsp",
      cmd = { "rawgo-lsp" },
      root_dir = vim.fs.root(args.buf, { "go.mod", ".env.example", ".git" }),
    })
  end,
})
```

### 2. VS Code (`vscode-languageclient`)

Configure a generic stdio LSP client extension or workspace extension activation:

```ts
import { LanguageClient, TransportKind } from "vscode-languageclient/node";

const client = new LanguageClient(
  "rawgo-lsp",
  "RawGo Full-Stack Language Server",
  { command: "rawgo-lsp", transport: TransportKind.stdio },
  {
    documentSelector: [
      { scheme: "file", pattern: "**/*.blade.html" },
      { scheme: "file", pattern: "**/*.rawgo.html" },
      { scheme: "file", language: "go" },
      { scheme: "file", pattern: "**/.env*" },
    ],
  }
);
client.start();
```

### 3. Zed (`settings.json` / Extension `extension.toml`)

In a local Zed extension (`extension.toml` + `settings.json`):

```json
{
  "file_types": {
    "HTML": ["*.blade.html", "*.rawgo.html"]
  },
  "lsp": {
    "rawgo-lsp": {
      "binary": {
        "path": "rawgo-lsp",
        "arguments": []
      }
    }
  }
}
```

---

## Isolated Verification

```sh
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -race -count=1 -v ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -fuzz=Fuzz -fuzztime=2s .
```
