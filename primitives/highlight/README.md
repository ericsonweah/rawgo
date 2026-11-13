# `rawgo-code-highlighter` (`github.com/ericsonweah/rawgo/primitives/highlight`)

`rawgo-code-highlighter` (`package highlight`, `v0.1.0`) is RawGo's zero-third-party-dependency, standalone lexical tokenization and syntax-highlighting primitive.

## Purpose and Scope

- **Core Responsibility**: Provide accurate, readable, accessible, and injection-safe source-code presentation for RawGo documentation, tutorials, web applications, and developer tools.
- **Outputs**:
  - **Structured Token Streams** (`Tokenize`): Contiguous, non-overlapping `[]Token` slices with 0-based UTF-8 byte offsets (`StartByte`, `EndByte`) and 1-based line/column coordinates (`StartLine`, `StartCol`, `EndLine`, `EndCol`). Concatenating `tok.Value` reproduces the normalized UTF-8 input byte-for-byte.
  - **Server-Rendered Semantic HTML** (`RenderHTML`, `Highlight`, `HighlightString`, `HighlightInline`): Accessible `<figure class="rg-code"><figcaption>...</figcaption><pre><code>...</code></pre></figure>` blocks and inline `<code>` fragments safe for `html/template.HTML` and `io.Writer`.
  - **Scoped Themes & Optional Vanilla Browser Enhancement** (`BuiltinCSS`, `BuiltinJS`, `CSSHandler`, `JSHandler`): Light, Dark, and adaptive `light-dark()` / `prefers-color-scheme` / `forced-colors` CSS plus CSP-safe clipboard copy and line-number selection.
- **Explicit Non-Goals**: `rawgo-code-highlighter` is not a live code editor, language server (LSP), AST type-checker, compiler, code formatter, or Markdown document parser.

## Architecture & Zero-Dependency Guarantee

- **Module**: `github.com/ericsonweah/rawgo/primitives/highlight` (`go 1.27`)
- **Zero External Dependencies**: Uses only the Go standard library (`bytes`, `context`, `crypto/sha256`, `encoding/hex`, `errors`, `fmt`, `html/template`, `io`, `net/http`, `path/filepath`, `sort`, `strconv`, `strings`, `sync`, `unicode`, `unicode/utf8`).
- **Zero Sibling Dependencies**: Does not import `rawgo-html`, `rawgo-css`, `rawgo-js`, `rawgo-assets`, `mvc`, or any shared RawGo runtime.
- **Zero Import Side Effects**: Importing `github.com/ericsonweah/rawgo/primitives/highlight` starts no goroutines, opens no sockets or files, and mutates no global state.

## Supported Languages (v0.1.0)

| Canonical Name | Display Name | Aliases | Extensions / Filenames | Key Lexical Capabilities |
|---|---|---|---|---|
| `go` | Go | `golang` | `.go`, `go.mod`, `go.sum`, `go.work` | `//go:` directives, raw/interpreted/rune literals with escape spans, hex/bin/oct/float/imaginary numbers, declarations, types, builtins |
| `html` | HTML | `htm`, `xhtml`, `blade`, `rawgo-blade`, `tmpl` | `.html`, `.htm`, `.tmpl`, `.blade`, `.blade.html` | Tags, attributes, entities, RawGo Blade `@directive` & `{{ ... }}` / `{!! ... !!}`, embedded `<script>` (JS/JSON) & `<style>` (CSS) delegation |
| `css` | CSS | `stylesheet`, `styles` | `.css` | `@media`/`@supports`/`@layer` at-rules, selectors vs properties, `--custom-props`, `light-dark()`/`var()` functions, hex colors, numeric units, `!important` |
| `javascript` | JavaScript | `js`, `mjs`, `cjs`, `esm`, `ecmascript` | `.js`, `.mjs`, `.cjs` | ES2026 keywords, regex literals vs division `/` disambiguation, nested template literals `` `...${...}...` ``, BigInt, `#private` fields, `@decorators` |
| `json` | JSON | `jsonc`, `webmanifest` | `.json`, `.jsonc`, `.webmanifest` | Object keys (`TokenProperty`) vs string values (`TokenString`), numbers, `true`/`false`/`null`, JSONC comments, invalid bare-word flagging (`TokenError`) |
| `sh` | Shell | `bash`, `zsh`, `shell`, `console`, `terminal` | `.sh`, `.bash`, `.zsh`, `Dockerfile`, `Makefile`, `.bashrc`, `.zshrc` | `#!` shebangs, `#` comments, heredocs `<<EOF` / `<<-EOF`, `"$VAR"` interpolation, `$'...'` ANSI-C strings, CLI flags `-v`/`--race` |
| `sql` | SQL | `postgres`, `postgresql`, `mysql`, `sqlite`, `sqlite3` | `.sql` | Case-insensitive DDL/DML/CTE keywords, `'O''Reilly'` escapes, `$$...$$` dollar strings, `$1` / `:param` / `?` bind variables, quoted identifiers |
| `text` | Plain Text | `plaintext`, `txt`, `raw`, `none`, `plain` | `.txt`, `.text` | Exact escaped plain-text preservation |

See [`LANGUAGE_MATRIX.md`](./LANGUAGE_MATRIX.md) for detailed dialect boundaries and lexical limitations.

## Quick Start (Standalone Go)

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func main() {
	ctx := context.Background()
	src := "package main\n\nfunc main() {\n\tprintln(\"Hello, RawGo!\")\n}\n"

	// 1. Render semantic HTML block with line numbers, highlighted line 4, and copy button
	err := highlight.RenderHTML(ctx, os.Stdout, src, highlight.Options{
		Language:           "go",
		Filename:           "main.go",
		WithLineNumbers:    true,
		HighlightLinesSpec: "4",
		ShowCopyButton:     true,
		Theme:              highlight.ThemeAuto,
	})
	if err != nil {
		panic(err)
	}

	// 2. Structured lexical tokens with exact byte and line/col spans
	res, err := highlight.Tokenize(ctx, src, highlight.Options{Language: "go"})
	if err != nil {
		panic(err)
	}
	fmt.Printf("\nTokenized %d tokens across %d lines\n", len(res.Tokens), res.LineCount)
}
```

## Verification Commands

```bash
cd primitives/highlight
GOWORK=off go list -m all
GOWORK=off go vet ./...
GOWORK=off go test -race -v ./...
GOWORK=off go test -fuzz=FuzzTokenizeAllLanguages -fuzztime=2s .
GOWORK=off go test -fuzz=FuzzRenderHTMLSecurity -fuzztime=2s .
GOWORK=off go test -bench=. -benchmem .
```
