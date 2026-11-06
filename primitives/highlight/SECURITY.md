# Security & Resource Safety Policy (`rawgo-code-highlighter`)

## 1. Untrusted Source & Metadata Escaping

`rawgo-code-highlighter` treats all input source code, language names, filenames, titles, block IDs, and custom tokenizer outputs as untrusted data:

- **Source Code**: Every emitted token value is escaped via `writeEscapedText` (`&` -> `&amp;`, `<` -> `&lt;`, `>` -> `&gt;`, `"` -> `&quot;`, `'` -> `&#39;`). Hostile payloads such as `</pre></code><script>alert(1)</script>`, `<img src=x onerror=alert(1)>`, or pre-escaped `&lt;script&gt;` are rendered strictly as inert displayed text.
- **Attributes & Labels**: `data-language`, `data-theme`, `aria-label`, and `id` attributes are escaped via `writeEscapedAttr` (stripping control bytes `< 0x20` and escaping quotes, backticks, angle brackets, and ampersands). `BlockID` is additionally restricted to `[a-zA-Z0-9_-]`.
- **Trusted HTML Boundary**: `Highlight` and `HighlightInline` return `html/template.HTML` **only** after full validation and escaping by the internal renderer. Raw caller strings are never cast to `template.HTML`.

## 2. Custom Language Extension Trust Model

- Custom `LanguageTokenizer` implementations registered via `Registry.RegisterLanguage` are application-supplied Go functions executed in-process.
- Their returned `[]Token` slice is validated by `populateTokenCoordinates` before rendering:
  1. Every `Token.Kind` must satisfy `Kind.IsValid()`, mapping only to fixed `.rg-hl-*` class names. Custom tokenizers cannot inject arbitrary CSS class names or HTML attributes.
  2. Token byte spans (`StartByte`, `EndByte`) must form an exact contiguous partition from `0` to `len(NormalizedSource)`. Any gap, overlap, or mismatch returns `ErrInvalidTokenStream`.

## 3. Content Security Policy (CSP) & Browser Enhancement

- Server-rendered HTML contains **zero** inline `<script>` elements, **zero** `javascript:` URLs, and **zero** inline event handlers (`onclick=`).
- `BuiltinJS()` uses `textContent` and `AbortController` exclusively. It never invokes `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`, `eval`, or `new Function`.
- Compatible with strict CSP:
  ```http
  Content-Security-Policy: default-src 'none'; style-src 'self'; script-src 'self'
  ```

## 4. Resource Limits & Failure Semantics

| Limit Field | Default | Sentinel Error |
|---|---|---|
| `MaxInputBytes` | `1 MiB` (`1,048,576`) | `ErrInputTooLarge` |
| `MaxLineBytes` | `64 KiB` (`65,536`) | `ErrLineTooLong` |
| `MaxTokens` | `200,000` | `ErrTokenLimitExceeded` |
| `MaxNestingDepth` | `16` | `ErrNestingLimitExceeded` |
| `MaxOutputBytes` | `8 MiB` (`8,388,608`) | `ErrOutputLimitExceeded` |
| `MaxDetectBytes` | `8 KiB` (`8,192`) | Bounded prefix slice |

- **Invalid UTF-8 Policy**: Defaults to `UTF8Replace` (replacing invalid sequences with `U+FFFD` and setting `TokenizeResult.InvalidUTF8Replaced = true`). Setting `InvalidUTF8Policy: UTF8Reject` returns `ErrInvalidUTF8`.
- **Writer Atomicity**: `RenderHTML` renders and validates the complete block into a bounded buffer before writing to `io.Writer`. If a limit is exceeded, zero bytes are written to `w`. If `w.Write` fails, the write error is returned immediately without emitting duplicate fallback markup.
