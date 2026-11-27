// Package mime provides RawGo's standalone, zero-third-party-dependency MIME and media-type
// primitive (github.com/ericsonweah/rawgo/primitives/mime).
//
// It extends Go's standard library (mime, mime/multipart, mime/quotedprintable, encoding/base64,
// net/http) with deterministic, bounded, security-hardened capabilities across six areas:
//
//  1. Media Types & Deterministic Registries: RFC 6838 / RFC 9110 media-type parsing, formatting,
//     parameter case preservation, structured syntax suffix inspection (+json, +xml, +zip, +cbor),
//     alias resolution, multi-dot compound extension lookup (.tar.gz, .d.ts, .min.js), and
//     instance-scoped registries that never depend on or mutate host OS MIME tables unless explicitly
//     configured.
//  2. Content Identification & Upload Policy Decisions: Bounded inspection of byte slices and
//     io.Reader streams (preserving 100% of peeked bytes for downstream consumption), separating
//     declared Content-Type, filename-derived type, and magic-byte content evidence, with bounded
//     ZIP container local-header refinement (EPUB, DOCX, XLSX, PPTX, ODT, JAR) and explainable
//     conflict reporting.
//  3. Contextual Header Syntax & Internationalization: Context-specific Content-Disposition and
//     header formatting/parsing for HTTP responses (RFC 6266 + RFC 8187), multipart/form-data
//     (RFC 7578), and Email MIME parts (RFC 2183 + RFC 2231 parameter continuations + RFC 2047
//     encoded-words), with strict CR/LF/NUL injection prevention and path-traversal filename
//     sanitization.
//  4. HTTP Media Negotiation: RFC 9110 §12.5.1 Accept header parsing and representation selection
//     with quality weights (q=), specificity ranking, explicit q=0 exclusion enforcement (never
//     overridden by broader wildcards), and deterministic tie-breaking.
//  5. Bounded Multipart Streaming: Context-aware streaming multipart reader and writer enforcing
//     cumulative budgets across outer and nested parts (total bytes, per-part bytes, cumulative
//     decoded bytes, part count, nesting depth, header bytes/count) and optional disk spill with
//     guaranteed cleanup.
//  6. MIME Body Composition & Reading: Streaming base64 (76-char CRLF line wrapping) and
//     quoted-printable transfer encoding/decoding, plus composition and parsing of multipart/mixed,
//     multipart/alternative, and multipart/related message bodies.
//
// Importing this package starts zero goroutines, opens zero network sockets, reads zero host OS
// files, and mutates zero global registries.
package mime
