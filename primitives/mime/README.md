# `rawgo-mime` — RawGo Standalone MIME, Media-Type, Content Identification, HTTP Negotiation & Multipart Primitive

`rawgo-mime` (`github.com/ericsonweah/rawgo/primitives/mime` `v0.1.0`) is RawGo's **100% zero-third-party-dependency**, standalone Go primitive for RFC 6838/9110 media-type metadata, deterministic extension/alias registries, bounded content identification, contextual `Content-Disposition` and internationalized header handling, HTTP `Accept` negotiation, bounded multipart streaming, and nested MIME message composition/reading.

---

## 1. Why `rawgo-mime` Exists Beyond the Go Standard Library

Go's standard library provides useful foundational packages (`mime`, `mime/multipart`, `mime/quotedprintable`, `encoding/base64`, `net/mail`, and `net/http`), which `rawgo-mime` reuses where suitable. However, standard-library facilities leave critical production and security gaps that `rawgo-mime` fills natively:

| Capability Area | Go Standard Library (`mime`, `mime/multipart`, `net/http`) | `rawgo-mime` (`github.com/ericsonweah/rawgo/primitives/mime`) |
| :--- | :--- | :--- |
| **Media-Type Parsing & Suffixes** | `mime.ParseMediaType` parses `type/subtype` and parameters, but does not decompose RFC 6838 facets (`vnd.`, `prs.`, `x.`) or structured syntax suffixes (`+json`, `+xml`, `+zip`, `+cbor`), and lowercases parameter values. | [`ParseMediaType`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) decomposes `Facet`, `BaseSubtype`, and `Suffix`, preserves parameter value case (while normalizing `Charset()`), and rejects CR/LF/NUL injection. |
| **Extension & Alias Registry** | `mime.TypeByExtension` mutates a process-wide global map initialized from host OS files (`/etc/mime.types`, Windows Registry), producing non-deterministic results across environments and failing on compound extensions (`.tar.gz`, `.d.ts`). | [`Registry`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) is instance-scoped, concurrency-safe, backed by a deterministic built-in IANA snapshot (`iana-2026-01-rawgo-v1`, 73+ canonical types), supports longest-first compound extensions (`.tar.gz`, `.d.ts`, `.min.js`), and keeps OS fallback disabled by default (`FallbackToOS: false`). |
| **Content Identification & Containers** | `http.DetectContentType` implements the 512-byte browser WHATWG algorithm (`application/zip` for all PKZIP files, no conflict analysis against declared/filename types). | [`IdentifyBytes`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) and [`IdentifyReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) perform non-destructive bounded peeking, inspect uncompressed ZIP local headers to distinguish `DOCX`, `XLSX`, `PPTX`, `EPUB`, `ODT`, `ODS`, `ODP`, and `JAR` from generic `application/zip`, report `DeclaredType` vs `FilenameType` vs `DetectedType` conflicts, and keep policy evaluation separate in [`EvaluatePolicy`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go). |
| **Contextual `Content-Disposition` & i18n** | `mime.ParseMediaType` does not distinguish HTTP response (RFC 6266 / RFC 8187), browser `multipart/form-data` (RFC 7578), and email MIME (RFC 2183 / RFC 2231 / RFC 2047) rules, nor does it sanitize traversal filenames. | [`ParseContentDisposition`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go) and [`FormatContentDisposition`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go) enforce protocol-specific rules (`ContextHTTPResponse`, `ContextMultipartFormData`, `ContextEmailMIME`), reassemble RFC 2231 continuations (`filename*0*`), decode RFC 2047 encoded-words with an extensible [`CharsetDecoder`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go), and sanitize filenames via [`SanitizeFilename`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go). |
| **HTTP Media Negotiation** | `net/http` has no RFC 9110 `Accept` parser or negotiator. | [`ParseAccept`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/negotiation.go) and [`NegotiateAccept`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/negotiation.go) implement RFC 9110 §12.5.1 quality weights (`q=`), specificity ranking, explicit `q=0` exclusions (never overridden by `*/*`), deterministic tie-breaking, `406`/`415` separation, and `Vary: Accept` + `X-Content-Type-Options: nosniff`. |
| **Bounded Multipart & MIME Bodies** | `multipart.Reader` has no cumulative operation-wide byte, part-count, nesting-depth, or decoded-byte budgets. | [`MultipartReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/multipart_stream.go) and [`ReadMIMEBody`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/message_body.go) enforce cumulative `MaxTotalBytes`, `MaxPartBytes`, `MaxDecodedBytes`, `MaxParts`, `MaxNestedDepth`, `MaxHeaderBytes`, `MaxHeadersPerPart`, and `MaxMemoryBytes` across parent and nested parts, with opt-in temporary-file spilling and deterministic cleanup. |

---

## 2. Explicit Support Matrix & Non-Goals

| Capability | Status | Standards / RFCs | Notes & Boundaries |
| :--- | :---: | :--- | :--- |
| **Media-Type Syntax & Structured Suffixes** | **Supported** | RFC 6838, RFC 9110 §8.3 | Decomposes `Type`, `Subtype`, `Facet` (`vnd`, `prs`, `x`), `BaseSubtype`, and `Suffix` (`+json`, `+xml`, `+zip`, `+cbor`, `+gzip`). |
| **Deterministic Registry & Compound Extensions** | **Supported** | IANA Media Types (`iana-2026-01-rawgo-v1`) | Instance-scoped [`Registry`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/media_type_and_registry.go) with `.tar.gz`, `.tar.bz2`, `.tar.xz`, `.tar.zst`, `.d.ts`, `.min.js`, `.min.css`, `.js.map`, `.css.map`, `.svgz`. |
| **Bounded Content Sniffing & ZIP Subformats** | **Supported** | Magic signatures + ZIP Local Headers (`PK\x03\x04`) | Distinguishes `DOCX`, `XLSX`, `PPTX`, `EPUB`, `ODT`, `ODS`, `ODP`, `JAR` from generic `application/zip` within `MaxScanBytes` without decompressing member payloads. |
| **Non-Destructive Stream Peeking** | **Supported** | Native `io.Reader` | [`IdentifyReader`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/sniff_and_policy.go) returns a replay `io.Reader` preserving 100% of peeked bytes and never closes caller streams. |
| **Contextual `Content-Disposition` & i18n** | **Supported** | RFC 6266, RFC 8187, RFC 7578, RFC 2183, RFC 2231, RFC 2047 | Built-in `utf-8`, `us-ascii`, `iso-8859-1` (`latin1`) plus caller [`CharsetDecoder`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime/headers_and_i18n.go) hook. |
| **HTTP `Accept` Negotiation & `406`/`415`** | **Supported** | RFC 9110 §12.5.1 | Full specificity ranking, `q=0` exclusion honoring, `Vary: Accept`, and `X-Content-Type-Options: nosniff`. |
| **Streaming Multipart & Nested MIME Bodies** | **Supported** | RFC 2045, RFC 2046, RFC 2387, RFC 7578 | `multipart/form-data`, `multipart/mixed`, `multipart/alternative`, `multipart/related`, streaming `base64` (76-char CRLF) & `quoted-printable`. |
| **Remote External-Body Fetching** | **Never Executed** | RFC 2046 §5.2.3 | `message/external-body` is flagged (`IsExternalReference: true`) and **never** triggers network or filesystem fetches (SSRF defense). |
| **Full Archive Extraction / Antivirus / Deep Parser** | **Out of Scope** | — | Content identification is a bounded prefix classification signal, not proof of full-file structural validity or malware safety. |
| **SMTP Transport, DKIM/SPF/DMARC, S/MIME, PGP** | **Out of Scope** | — | Belongs in `rawgo-mail` (`primitives/mail`) or consuming applications. |

---

## 3. Standalone Quick Start

```go
package main

import (
	"bytes"
	"fmt"
	"io"

	"github.com/ericsonweah/rawgo/primitives/mime"
)

func main() {
	// 1. Non-destructive stream identification + upload policy check
	stream := bytes.NewReader([]byte("\x89PNG\r\n\x1a\npayload"))
	id, replay, err := mime.IdentifyReader(stream, mime.IdentifyOptions{
		DeclaredContentType: "image/png",
		Filename:            "avatar.png",
	})
	if err != nil {
		panic(err)
	}
	decision, err := mime.EvaluatePolicy(id, mime.DefaultUploadPolicy("image/png", "image/jpeg"))
	if err != nil {
		panic(err)
	}
	body, _ := io.ReadAll(replay)
	fmt.Printf("Resolved=%s Allowed=%v ReplayBytes=%d\n", id.ResolvedType.Essence(), decision.Allowed, len(body))

	// 2. HTTP Accept negotiation with explicit q=0 exclusion
	neg, err := mime.NegotiateAccept(
		"text/html;q=0, application/json;q=0.9, application/problem+json;q=0.95, */*;q=0.8",
		[]mime.Offer{
			{MediaType: "text/html"},
			{MediaType: "application/json"},
			{MediaType: "application/problem+json"},
		},
	)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Negotiated=%s (Vary=%s)\n", neg.SelectedMediaType.Essence(), neg.VaryHeader)
}
```

---

## 4. Verification Commands

```bash
cd primitives/mime
go vet ./...
CGO_ENABLED=1 go test -v -race ./...
go test -bench=. -benchmem ./...
```
