# Language Matrix, Token Taxonomy & Lexical Limitations

## 1. Token Taxonomy (`TokenKind`)

Every token emitted by `rawgo-code-highlighter` carries one of 24 stable `TokenKind` values and maps deterministically to a scoped `.rg-hl-*` CSS class:

| `TokenKind` | Constant | CSS Class | Description |
|---|---|---|---|
| `text` | `TokenText` | *(none)* | Unclassified plain text |
| `whitespace` | `TokenWhitespace` | *(none)* | Spaces, tabs, LF, CRLF |
| `keyword` | `TokenKeyword` | `rg-hl-kw` | Control-flow and statement keywords (`if`, `for`, `return`, `SELECT`, `WHERE`) |
| `keyword.declaration` | `TokenKeywordDeclaration` | `rg-hl-kwd` | Declaration keywords (`func`, `type`, `package`, `const`, `class`, `CREATE`, `TABLE`) |
| `keyword.type` | `TokenKeywordType` | `rg-hl-kwt` | Built-in language types (`string`, `int64`, `error`, `VARCHAR`, `TIMESTAMPTZ`) |
| `keyword.constant` | `TokenKeywordConstant` | `rg-hl-kwc` | Language constants (`true`, `false`, `nil`, `null`, `undefined`, `iota`) |
| `identifier` | `TokenIdentifier` | `rg-hl-id` | General identifiers |
| `function` | `TokenFunction` | `rg-hl-fn` | Function and method invocations/names (`Sprintf`, `light-dark`, `calc`) |
| `type` | `TokenType` | `rg-hl-ty` | Qualified or PascalCase type identifiers |
| `builtin` | `TokenBuiltin` | `rg-hl-bi` | Built-in functions/globals (`make`, `len`, `append`, `console`, `Promise`, `COALESCE`) |
| `string` | `TokenString` | `rg-hl-str` | String, rune, regex, and heredoc bodies |
| `string.escape` | `TokenStringEscape` | `rg-hl-esc` | Character escapes (`\n`, `\u003c`, `''`) and HTML entities (`&amp;`) |
| `number` | `TokenNumber` | `rg-hl-num` | Integer, float, hex, binary, octal, BigInt, CSS dimension, and hex color literals |
| `comment` | `TokenComment` | `rg-hl-com` | Line, block, HTML `<!-- -->`, and Blade `{{-- --}}` comments |
| `operator` | `TokenOperator` | `rg-hl-op` | Arithmetic, comparison, assignment, channel, and pipeline operators |
| `punctuation` | `TokenPunctuation` | `rg-hl-punc` | Delimiters `(`, `)`, `[`, `]`, `{`, `}`, `,`, `;`, `:`, `.` and tag brackets |
| `tag` | `TokenTag` | `rg-hl-tag` | HTML/XML element tag names (`div`, `script`, `style`, `button`) |
| `attribute` | `TokenAttribute` | `rg-hl-attr` | HTML attributes (`class`, `aria-live`) and CLI flags (`--race`, `-v`) |
| `property` | `TokenProperty` | `rg-hl-prop` | JSON object keys, CSS property names, and JS member/private properties |
| `selector` | `TokenSelector` | `rg-hl-sel` | CSS element, `.class`, `#id`, `:pseudo-class`, and `::pseudo-element` selectors |
| `variable` | `TokenVariable` | `rg-hl-var` | Shell `$VAR`/`${VAR}`, CSS `--custom-prop`, and SQL `$1`/`:named` bind parameters |
| `directive` | `TokenDirective` | `rg-hl-dir` | Go `//go:`, `#!` shebangs, CSS `@media`/`@supports`, Blade `@if`/`@foreach`, heredoc markers |
| `template` | `TokenTemplate` | `rg-hl-tpl` | Template interpolation delimiters (`${`, `}`, `{{`, `}}`, `{!!`, `!!}`) |
| `error` | `TokenError` | `rg-hl-err` | Lexically invalid tokens (e.g., bare unquoted words in JSON) |

## 2. Source Span & Coordinate Contract

- `Token.StartByte` and `Token.EndByte` are 0-based byte offsets into `TokenizeResult.NormalizedSource`.
- `Token.StartLine` and `Token.EndLine` are 1-based line numbers (incremented after each `\n`).
- `Token.StartCol` and `Token.EndCol` are 1-based UTF-8 rune column indices within their respective lines.
- **Exact Reconstruction Invariant**: For every supported language and input, `res.Tokens` forms a contiguous, non-overlapping partition of `res.NormalizedSource` (`0 .. len(res.NormalizedSource)`). Concatenating `tok.Value` across all tokens reproduces `res.NormalizedSource` byte-for-byte.

## 3. Dialect Coverage & Documented Lexical Limitations

1. **Go (`go`, `golang`)**:
   - Covers Go 1.27 lexical grammar: `//go:` directives, raw/interpreted/rune literals, escape sequences, numeric literals with `_` separators, keywords, builtin types/functions.
   - *Limitation*: Lexical analysis does not resolve cross-file type definitions; unexported type identifiers without a package qualifier are classified as `TokenIdentifier`.
2. **HTML (`html`, `htm`, `blade`, `rawgo-blade`, `tmpl`)**:
   - Covers HTML5 tags, attributes, entities, RawGo Blade `@directive(...)` and `{{ ... }}` / `{!! ... !!}`, and delegates `<script>` bodies to JavaScript (or JSON for `type="application/json"` / `importmap`) and `<style>` bodies to CSS.
   - *Limitation*: Inline `style="..."` or `onclick="..."` attribute values are tokenized as HTML attribute string literals (`TokenString`) rather than sub-tokenized.
3. **CSS (`css`)**:
   - Covers modern CSS including `@layer`, `@supports`, `@media`, `@container`, custom properties `--*`, `light-dark()`, `oklch()`, selectors vs declarations, and `!important`.
   - *Limitation*: Deeply nested SCSS/Less preprocessor mixins are not targeted; standard CSS nesting is supported.
4. **JavaScript (`javascript`, `js`, `mjs`, `cjs`, `esm`)**:
   - Covers ES2026 keywords, contextual regex literal vs division `/` disambiguation, recursive template literals `` `...${...}...` `` bounded by `Limits.MaxNestingDepth`, BigInt, private `#fields`, and `@decorators`.
   - *Limitation*: JSX/TSX angle-bracket component syntax is outside the standard JS lexer scope.
5. **JSON (`json`, `jsonc`)**:
   - Covers RFC 8259 JSON plus JSONC `//` and `/* */` comments, distinguishing object keys (`TokenProperty`) from string values (`TokenString`) and flagging unquoted bare words as `TokenError`.
6. **Shell (`sh`, `bash`, `zsh`)**:
   - Covers POSIX/Bash/Zsh commands, `#!` shebangs, `#` comments, flags, `$VAR`/`${VAR}`/`$(...)`, and multiline `<<EOF` / `<<-EOF` heredocs.
7. **SQL (`sql`, `postgres`, `mysql`, `sqlite`)**:
   - Covers ANSI SQL plus PostgreSQL/MySQL/SQLite lexical extensions (`$$...$$` dollar strings, `$1` / `:param` / `?` placeholders, `"ident"` / `` `ident` `` / `[ident]`, `--` and `/* */` comments).
8. **Plain Text (`text`, `plaintext`, `txt`)**:
   - Emits a single `TokenText` span preserving all whitespace and characters without classification.
