# Changelog — `rawgo-mime` (`github.com/ericsonweah/rawgo/primitives/mime`)

## `v0.1.0` (2026-11-06)

### Added
- **Media Types & Registries ([`media_type_and_registry.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go))**:
  - `ParseMediaType`, `FormatMediaType`, `MediaType` with RFC 6838 facet (`vnd`, `prs`, `x`) and structured syntax suffix (`+json`, `+xml`, `+zip`, `+cbor`, `+gzip`) decomposition.
  - Instance-scoped, concurrency-safe `Registry` with built-in IANA snapshot (`iana-2026-01-rawgo-v1`), compound extension matching (`.tar.gz`, `.d.ts`, `.min.js`, `.min.css`), alias resolution, and strict `MatchesAllowlist`.
- **Bounded Content Identification & Policy Evaluation ([`sniff_and_policy.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go))**:
  - `IdentifyBytes` and non-destructive `IdentifyReader` separating `DeclaredType`, `FilenameType`, `DetectedType`, and `ResolvedType`.
  - Bounded inspection of uncompressed ZIP local file headers (`PK\x03\x04`) distinguishing `DOCX`, `XLSX`, `PPTX`, `EPUB`, `ODT`, `ODS`, `ODP`, and `JAR` from generic `application/zip`.
  - `EvaluatePolicy` and `DefaultUploadPolicy` enforcing conflict rejection, active-content blocking, and `nosniff` / `attachment` recommendations.
- **Contextual Headers & Internationalization ([`headers_and_i18n.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go))**:
  - `ParseContentDisposition` and `FormatContentDisposition` across `ContextHTTPResponse` (RFC 6266 / RFC 8187), `ContextMultipartFormData` (RFC 7578), and `ContextEmailMIME` (RFC 2183 / RFC 2231 continuations / RFC 2047 encoded-words).
  - Extensible `CharsetDecoder` callback alongside built-in `utf-8`, `us-ascii`, and `iso-8859-1`.
  - Traversal-safe `SanitizeFilename` rejecting `..`, slashes, dot-files, control characters, and Windows device names.
- **HTTP Media Negotiation ([`negotiation.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/negotiation.go))**:
  - `ParseAccept`, `NegotiateAccept`, `ValidateRequestContentType`, `ValidateContentTypeHeader`, and `WriteNegotiatedHeaders`.
- **Bounded Multipart Streaming ([`multipart_stream.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go))**:
  - `MultipartReader`, `StreamingPart`, `SpillBuffer`, and `MultipartWriter` enforcing cumulative `MaxTotalBytes`, `MaxPartBytes`, `MaxDecodedBytes`, `MaxParts`, `MaxNestedDepth`, `MaxHeaderBytes`, `MaxHeadersPerPart`, and `MaxMemoryBytes`.
- **MIME Message Bodies & Transfer Encodings ([`message_body.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go))**:
  - Streaming `NewBase64Encoder` (76-char CRLF), `NewBase64Decoder`, `NewQuotedPrintableEncoder`, and `NewQuotedPrintableDecoder`.
  - `ComposeEnvelopeBody`, `WriteMIMEBody`, and `ReadMIMEBody` supporting `multipart/mixed`, `multipart/alternative`, and `multipart/related` (`Content-ID`).
