# `rawgo-html` (`github.com/ericsonweah/rawgo/primitives/html`)

**Version**: `v0.1.0`  
**Go Directive**: `go 1.27` (compatible with standard library features in Go `1.26` and `1.27`)  
**Dependencies**: 100% Zero Third-Party Dependencies (Go Standard Library only; zero sibling RawGo imports)

`rawgo-html` is RawGo's standalone, zero-dependency programmatic HTML5 construction, composition, accessibility-first form/table markup, allowlist HTML fragment sanitization, and `net/http` + `html/template` interoperability primitive.

---

## 1. Product Scope & Responsibility Boundaries

### What Belongs in `rawgo-html`
- **HTML5 Documents & Metadata**: Complete `<!DOCTYPE html>` documents (`Document`, `DocumentConfig`) with language (`lang`), direction (`dir`), `<meta charset="utf-8">`, responsive viewport, RCDATA-escaped `<title>`, `<base>`, `<link>`, `<meta>`, CSP-nonce-aware `<style>` and `<script>`, and breakout-safe `<script type="application/json">` initial state blocks (`JSONScript`).
- **Typed Elements, Attributes & Composition**: Standard HTML5 elements (`Div`, `Main`, `Header`, `Nav`, `Section`, `Article`, `Form`, `Table`, etc.), void elements (` area`, `base`, `br`, `col`, `embed`, `hr`, `img`, `input`, `link`, `meta`, `source`, `track`, `wbr`), custom elements (`CustomElement` with HTML5 hyphen & reserved-name validation), foreign content (`SVG`, `SVGEl`, `Math`, `MathEl`), `Class`/`Classes`/`ClassIf`/`ClassMap` token deduplication, `Data`/`DataMap` (`data-*`), `Aria`/`AriaBool`/`Role` (`aria-*`), boolean attributes (`Disabled`, `Checked`, `Required`, `Selected`, `Hidden`, etc.), `If`/`IfElse`/`Unless`/`IfFunc`, `Each`/`Map`, and `Component`/`ComponentFunc`.
- **Context-Aware Serialization**: Automatic escaping tailored to HTML body text, double-quoted attribute values, RCDATA (`<title>`, `<textarea>`), raw-text (`<script>`, `<style>`), comments (`<!-- ... -->`), URLs (`href`, `src`, `action`, `formaction`, `poster`, `cite`, `data`), `srcset` candidate lists, and inline `style` declarations.
- **Accessible Form & Semantic UI Markup**: WCAG/ARIA-conformant `FormField`, `TextareaField`, `SelectField`, `CheckboxField`, `FieldErrors`, `ErrorSummary`, `CSRFInput`, `MethodInput`, generic `RenderDataTable[T]`, `Breadcrumbs`, `Pagination`, `AlertBanner`, and `Card`.
- **Fragment Insertion Validation**: Explicit `FragmentContext` (`ContextTable`, `ContextTableSection`, `ContextTableRow`, `ContextSelect`, `ContextOptgroup`, `ContextHead`, `ContextSVG`, `ContextMathML`) with `StrictFragmentContext` validation to catch misnested fragments (such as bare `<tr>` or `<td>` rendered outside table contexts).
- **Allowlist HTML Fragment Sanitization**: Built-in tokenizer-based allowlist sanitizer (`SanitizeFragment`, `SanitizeFragmentWithPolicy`) that strips `<script>`, `<style>`, `<iframe>`, `<object>`, `<embed>`, comments, unknown tags/attributes, inline `on*` event handlers, and dangerous URL schemes (`javascript:`, `vbscript:`, `data:`), while enforcing `rel="noopener noreferrer"` on links.
- **Native Go Interoperability**: Direct streaming to `io.Writer` (`Render`, `RenderWithOptions`), buffered pre-commit HTTP responses (`WriteHTTP`), streaming HTTP responses (`StreamHTTP`), and bidirectional `html/template` integration (`ExecuteTemplate`, `TemplateFuncs`, `ToTemplateHTML`).

### What Belongs Elsewhere in RawGo
- **Template file discovery, layout inheritance, and disk caching**: Belongs in `rawgo-view` (`primitives/view`).
- **HTTP request parsing, business validation rules, authorization, and session flash state**: Belongs in `rawgo-validation`, `rawgo-auth`, `rawgo-session`, or application controllers.
- **Asset fingerprinting, CSS bundling, and client-side SPA routing**: Belongs in `rawgo-assets` and `rawgo-sdspa`.
- **Full WhatWG HTML5 parser / browser DOM mutation / CSS parser**: Out of scope. `rawgo-html` is an HTML construction and allowlist fragment sanitization primitive, not a browser DOM emulator or full third-party page scraper.

---

## 2. Quick Start (Standalone Ordinary Go)

```go
package main

import (
	"context"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/html"
)

func UserProfileCard(name, role string, verified bool) html.Node {
	return html.Card(
		"User Profile",
		html.P(
			html.Strong(html.Text(name)),
			html.Text(" — "),
			html.Span(html.Class("role-badge"), html.Text(role)),
		),
		html.If(verified, html.Span(html.Class("verified"), html.Aria("label", "Verified account"), html.Text("Verified"))),
	)
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		doc := html.Document(
			html.DocumentConfig{
				Lang:        "en",
				Title:       "Account Overview",
				Description: "Server-rendered HTML5 with RawGo.",
			},
			html.Main(
				html.Class("container"),
				html.H1(html.Text("Dashboard")),
				UserProfileCard("Ada Lovelace", "Principal Architect", true),
			),
		)
		_ = html.WriteHTTP(r.Context(), w, http.StatusOK, doc)
	})
	_ = http.ListenAndServe(":8080", mux)
}
```

---

## 3. Attribute, Class & UTF-8 Policies

| Aspect | Policy |
| :--- | :--- |
| **Duplicate Attributes** | Last-write-wins at the position of the first occurrence (preserving declaration order by default). Set `RenderOptions{SortAttributes: true}` for lexicographical attribute ordering. |
| **Class Attributes** | Multiple `Class`, `Classes`, `ClassIf`, and `ClassMap` items on an element are merged into a single `class="..."` attribute with whitespace-trimmed, deduplicated tokens in declaration order. |
| **Boolean Attributes** | `Disabled(true)`, `Required(true)`, `Checked(true)`, `Selected(true)` render as standard valueless HTML5 boolean attributes (`disabled`, `required`, etc.). Passing `false` omits the attribute completely. |
| **ARIA Boolean Attributes** | `AriaBool("invalid", true)` renders `aria-invalid="true"`; `AriaBool("expanded", false)` renders `aria-expanded="false"` per WAI-ARIA specification. |
| **UTF-8 & NUL Bytes** | All element tags, attribute names, attribute values, and text nodes are validated for valid UTF-8 and absence of NUL (`\x00`) bytes by default (`ErrInvalidUTF8`). Set `RenderOptions{ReplaceInvalidUTF8: true}` to replace invalid UTF-8 sequences and NUL bytes with `U+FFFD` (`\uFFFD`). |

---

## 4. Verification Commands

```bash
# Vet & unit/race tests (including optional headless Chrome DOM verification)
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -v -race ./...

# Fuzzing
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -fuzz=^FuzzEscapeAndRender$ -fuzztime=5s .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -fuzz=^FuzzURLAndStyleSecurity$ -fuzztime=5s .
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -fuzz=^FuzzSanitizeFragment$ -fuzztime=5s .

# Comparative Benchmarks
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem .
```

See [SECURITY.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/html/SECURITY.md) for the trust model and escaping guarantees, and [PERFORMANCE.md](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/html/PERFORMANCE.md) for benchmark results.
