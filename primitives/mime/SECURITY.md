# `rawgo-mime` Security Model & Threat Mitigations

`rawgo-mime` (`github.com/ericsonweah/rawgo/primitives/mime`) is engineered as a security-critical boundary for untrusted HTTP requests, file uploads, multipart streams, and MIME messages.

---

## 1. Content Identification vs. Policy Enforcement

- **Identification is a bounded prefix classification signal, not proof of full-file validity**:
  - [`IdentifyBytes`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) and [`IdentifyReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) inspect at most `MaxScanBytes` (default `4096` bytes) and at most `MaxZIPHeaderEntries` (default `16`) local ZIP file headers without decompressing archive entries.
  - A polyglot or truncated file can begin with valid magic bytes while containing malformed trailing structures. Callers that parse images, PDFs, or archives downstream must still validate full payloads in their respective parsers.
- **Explicit separation of `DeclaredType`, `FilenameType`, and `DetectedType`**:
  - [`IdentificationResult`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) never overwrites or discards what the client declared or what the filename extension claimed. When an upload claims `Content-Type: image/png` and `filename="avatar.png"` but begins with `\x7fELF`, `MZ`, or `<html>`, `Conflict` is set to `true` with an explicit `ConflictReason`.
- **Active-Content & XSS Defense (`ActiveContentRisk`)**:
  - Media types capable of executing scripts or active content in a browser context (`text/html`, `application/xhtml+xml`, `image/svg+xml`, `text/javascript`, `application/javascript`, `application/xml`, `text/xml`, `application/wasm`, `application/java-archive`) are flagged with `ActiveContentRisk: true`.
  - [`DefaultUploadPolicy`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) sets `RejectActiveContent: true`, `RejectTypeConflict: true`, `RejectUnknown: true`, and `ForceAttachmentForActiveContent: true`.
  - [`WriteNegotiatedHeaders`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/negotiation.go) always emits `X-Content-Type-Options: nosniff`.
- **Strict Allowlist Matching**:
  - [`MediaType.MatchesAllowlist`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) **never** broadens an allowlist via aliases (`AllowAliases: false` by default) or structured suffixes (`AllowedSuffixes: nil` by default). Allowing `application/xml` will never accidentally permit `image/svg+xml`.

---

## 2. Header Injection & Path-Traversal Filename Defense

- **CR/LF/NUL & Control-Character Rejection**:
  - [`ParseMediaType`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go), [`FormatMediaType`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go), [`ParseContentDisposition`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go), [`FormatContentDisposition`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go), [`ValidateBoundary`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go), and [`MultipartWriter.CreatePart`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go) reject `\r`, `\n`, `\x00`, and ASCII control characters with [`ErrHeaderInjection`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/errors.go).
- **Filename Traversal & Device-Name Rejection**:
  - [`SanitizeFilename`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go) rejects empty names, `.` and `..`, forward/backward slashes (`/` and `\`), leading dot-files (`.env`, `.htaccess`), control characters, invalid UTF-8, and Windows reserved device names (`CON`, `PRN`, `AUX`, `NUL`, `COM1`..`COM9`, `LPT1`..`LPT9`) with [`ErrUnsafeFilename`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/errors.go).

---

## 3. Multipart & Transfer-Encoding Resource Exhaustion Defenses

- **Cumulative Operation-Wide Budgets**:
  - [`MultipartReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go) shares a single `multipartBudget` across the root reader and all nested [`NextNestedMultipart()`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go) readers:
    - `MaxTotalBytes` (default `32 MiB`)
    - `MaxPartBytes` (default `10 MiB`)
    - `MaxDecodedBytes` (default `32 MiB`)
    - `MaxParts` (default `64`)
    - `MaxNestedDepth` (default `3`)
    - `MaxHeaderBytes` (default `16 KiB`)
    - `MaxHeadersPerPart` (default `32`)
    - `MaxMemoryBytes` (default `4 MiB`)
- **No Unsolicited `Content-Transfer-Encoding` Decoding in `multipart/form-data`**:
  - In `MultipartModeFormData` (RFC 7578), `Content-Transfer-Encoding` is never auto-decoded. In `MultipartModeMIME`, decoded output bytes are tracked against `MaxDecodedBytes`.
- **Zero External Network/File Fetching**:
  - [`ReadMIMEBody`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go) never fetches URLs or local files referenced by `message/external-body` or HTML `cid:`/`http:` links.
