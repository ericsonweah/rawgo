# `rawgo-mime` Origin, Provenance & Standards Record

## 1. Ownership & Dependency Provenance

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/mime`
- **Version**: `v0.1.0`
- **Origin**: 100% first-party RawGo-owned implementation written natively against the Go standard library (`go 1.27`).
- **Third-Party Dependencies**: **Zero** (`0` `require` directives, `0` `replace` directives, `0` `golang.org/x/...` packages, `0` vendored/copied third-party libraries, `0` CGo libraries).

---

## 2. Standard Library Reuse vs. RawGo Native Extensions

- **Reused Standard Library Packages**:
  - `mime` (`stdmime`): Used strictly for RFC 2047 `WordDecoder` / `BEncoding` / `QEncoding` support in [`headers_and_i18n.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go) and opt-in host OS fallback (`FallbackToOS: true`) in [`media_type_and_registry.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go).
  - `mime/multipart` (`stdmultipart`): Wrapped by [`MultipartReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go) and [`MultipartWriter`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go) to enforce cumulative raw/decoded byte, part-count, header-size, nesting-depth, and memory/spill budgets.
  - `mime/quotedprintable` & `encoding/base64`: Wrapped by [`NewQuotedPrintableEncoder`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go), [`NewQuotedPrintableDecoder`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go), [`NewBase64Encoder`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go) (adding 76-char CRLF line wrapping), and [`NewBase64Decoder`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go) (adding strict/lenient whitespace filtering and `MaxDecodedBytes` enforcement).
- **Cross-Primitive Relationship**:
  - `rawgo-mime` imports no other RawGo primitive or MVC package.
  - Existing MIME helpers in `primitives/mail`, `primitives/storage`, `primitives/http`, and `primitives/security` remain independently maintained in their respective isolated modules.

---

## 3. Referenced Specifications & Registry Snapshot

- **IANA Media Types Snapshot**: `iana-2026-01-rawgo-v1` (embedded in [`media_type_and_registry.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go)).
- **RFC 6838**: Media Type Specifications and Registration Procedures (facets `vnd.`, `prs.`, `x.` and structured syntax suffixes `+json`, `+xml`, `+zip`, `+cbor`, `+gzip`).
- **RFC 9110**: HTTP Semantics (§8.3 `Content-Type`, §12.5.1 `Accept` content negotiation, `406 Not Acceptable`, `415 Unsupported Media Type`).
- **RFC 6266 & RFC 8187**: HTTP `Content-Disposition` and `filename*=UTF-8''...` extended parameter encoding.
- **RFC 7578**: Returning Values from Forms: `multipart/form-data`.
- **RFC 2045, RFC 2046, RFC 2047, RFC 2183, RFC 2231, RFC 2387, RFC 2392**: Multipurpose Internet Mail Extensions (MIME) bodies, boundaries, transfer encodings, `Content-ID`, parameter continuations, and encoded-words.
