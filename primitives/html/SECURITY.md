# `rawgo-html` Security & Trust Model

`rawgo-html` enforces a strict compile-time and render-time separation between **developer-authored structure** and **untrusted data**.

---

## 1. Context-Aware Escaping Matrix

| HTML Context | API Surface | Escaping / Enforcement Policy | Failure Sentinel |
| :--- | :--- | :--- | :--- |
| **Normal Element Body** (`<div>`, `<p>`, `<td>`, etc.) | `Text(s)`, `Textf(...)` | Escapes `&`, `<`, `>`, `"`, `'` (`&#39;`). Rejects NUL bytes and invalid UTF-8 unless `ReplaceInvalidUTF8: true`. | `ErrInvalidUTF8` |
| **RCDATA Elements** (`<title>`, `<textarea>`) | `Title(s)`, `Textarea(s, ...)` | Rejects child elements (`ErrRCDATAChildElement`); escapes text content so `</title>` or `</textarea>` cannot break out of the RCDATA block. | `ErrRCDATAChildElement` |
| **Attribute Names & Tag Names** | `El(tag, ...)`, `Attr(name, val)` | Lexical validation against HTML5 token rules: rejects ASCII control chars, whitespace, `/`, `>`, `<`, `=`, quotes, and non-ASCII characters. | `ErrInvalidTagName`, `ErrInvalidAttrName` |
| **Custom Element Names** | `CustomElement(tag, ...)` | Must start with `[a-z]`, contain `-`, use only `[a-z0-9._-]`, and not match reserved HTML5 names (`annotation-xml`, `color-profile`, `font-face`, etc.). | `ErrInvalidTagName` |
| **Attribute Values** | `Attr(name, val)`, `Data(k, v)`, `Aria(k, v)` | Serialized inside double quotes (`"..."`) with `&`, `"`, `'`, `<`, `>` escaped. | `ErrInvalidUTF8` |
| **Inline Event Handlers** (`onclick`, `onerror`, `onload`, `on*`) | `Attr("onclick", ...)` | **Blocked by default** (`AllowInlineEventAttrs: false`), case-insensitively. | `ErrInlineEventBlocked` |
| **URL Attributes** (`href`, `src`, `action`, `formaction`, `poster`, `cite`, `data`, `xlink:href`) | `Href(u)`, `Src(u)`, `Action(u)`, `Attr(...)` | Decodes numeric/named HTML character references and strips ASCII control/whitespace bytes before scheme extraction. Allows relative URLs, `#fragment`, `http:`, `https:`, `mailto:`, `tel:`, `sms:`. Rejects `javascript:`, `vbscript:`, `data:`, `blob:`, `file:` by default. | `ErrUnsafeURLScheme` |
| **`srcset` Attribute** | `Srcset(s)`, `Attr("srcset", s)` | Splits each comma-separated image candidate and validates every candidate URL against the URL scheme policy. | `ErrUnsafeURLScheme` |
| **`<iframe srcdoc>`** | `IframeSrcdoc(node)` vs `Attr("srcdoc", s)` | Raw string `Attr("srcdoc", ...)` is blocked (`ErrUnsafeAttribute`). `IframeSrcdoc(node)` renders the `Node` tree through all security checks and attribute-escapes the result. | `ErrUnsafeAttribute` |
| **Inline `style` Attribute** | `Style(css)`, `StyleAttr(map)` | Rejects CSS comments (`/*`, `*/`), `expression(...)`, `url(...)`, `@import`, `behavior:`, `-moz-binding`, `javascript:`, `vbscript:`, `<`, `>`, and backslash escapes (`\`). | `ErrUnsafeStyleAttribute` |
| **Raw-Text `<script>`** | `TrustedScript(js, nonce)` vs `El("script", Text(s))` | Arbitrary `Text` or `RawHTML` inside `<script>` is rejected (`ErrUntrustedScriptContent`). `TrustedScript` scans case-insensitively for `</script` and `<!--` breakout sequences (`ErrScriptBreakout`). | `ErrUntrustedScriptContent`, `ErrScriptBreakout` |
| **JSON State `<script type="application/json">`** | `JSONScript(id, v)` | Serializes `v` via `encoding/json` and escapes `<`, `>`, `&`, `U+2028`, `U+2029` as `\u003c`, `\u003e`, `\u0026`, `\u2028`, `\u2029` so `</script>` or `<!--` in user strings can never break out. | `ErrJSONEncoding` |
| **Raw-Text `<style>`** | `TrustedStyle(css, nonce)` vs `El("style", Text(s))` | Arbitrary `Text` or `RawHTML` inside `<style>` is rejected (`ErrUntrustedStyleContent`). `TrustedStyle` rejects `</style`, `@import`, `expression(`, `javascript:`, `vbscript:`, and `<!--`. | `ErrUntrustedStyleContent`, `ErrStyleBreakout` |
| **HTML Comments** (`<!-- ... -->`) | `Comment(s)` | Rejects comments starting with `>` or `->`, containing `--` or `-->`, or ending with `-`. | `ErrInvalidComment` |
| **Foreign Content** (`<svg>`, `<math>`) | `SVG(...)`, `Math(...)` | Rejects `<script>`, `<style>`, and `<foreignObject>` (unless `AllowSVGForeignObject: true`) inside foreign namespaces. | `ErrForeignContentViolation` |

---

## 2. Explicit Bypass Functions (`TrustedHTML`, `RawHTML`)

- `TrustedHTML` is a distinct nominal type (`type TrustedHTML string`). Ordinary `string` values cannot be passed to `RawHTML(trusted)` without an explicit conversion or calling `SanitizeFragment(untrusted)`.
- `RawHTML` is accepted **only** in HTML body/element flow contexts. Attempting to place `RawHTML` inside `<script>`, `<style>`, `<title>`, `<textarea>`, or attribute values fails at render time.

---

## 3. Allowlist HTML Fragment Sanitizer (`SanitizeFragment`)

When an application must render user-supplied rich text (e.g., formatted comments or markdown output), `SanitizeFragment(raw)` and `SanitizeFragmentWithPolicy(raw, policy)` parse the input using a zero-dependency state-machine tokenizer and enforce a strict allowlist:
- **Allowed Elements (Default)**: `p`, `br`, `hr`, `span`, `div`, `strong`, `b`, `em`, `i`, `u`, `s`, `del`, `ins`, `mark`, `small`, `sub`, `sup`, `code`, `pre`, `blockquote`, `ul`, `ol`, `li`, `dl`, `dt`, `dd`, `h1`–`h6`, `a`, `img`, `table`, `caption`, `thead`, `tbody`, `tfoot`, `tr`, `th`, `td`, `figure`, `figcaption`.
- **Dangerous Container Stripping**: `<script>`, `<style>`, `<iframe>`, `<object>`, `<embed>`, `<applet>`, `<frame>`, `<frameset>`, `<noscript>`, `<template>`, `<svg>`, `<math>` are stripped **along with their inner text content**.
- **Attribute Filtering**: Only allowlisted attributes (`href`, `title`, `target`, `rel` on `<a>`; `src`, `alt`, `title`, `width`, `height`, `loading` on `<img>`; `colspan`, `rowspan`, `scope` on table cells; `id`, `class`, `lang`, `dir`, `aria-*` globally) are kept. All `on*` event attributes and unsafe URLs are stripped.
- **Tabnabbing Defense**: When `ForceLinkNoopener: true` (the default), every `<a>` element emitted by the sanitizer receives `rel="noopener noreferrer"`.

---

## 4. Application Responsibilities

`rawgo-html` guarantees safe HTML serialization and contextual escaping, but the consuming application remains responsible for:
1. **CSRF Protection**: Using `rawgo-security` CSRF validation middleware alongside `html.CSRFInput(token)`.
2. **Content-Security-Policy Headers**: Emitting matching `Content-Security-Policy` HTTP headers when using `DocumentConfig{CSPNonce: nonce}`.
3. **Authentication & Authorization**: Verifying user permissions before rendering sensitive data into HTML documents or fragments.
