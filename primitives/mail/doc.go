// Package mail (rawgo-mail) provides a production-grade, zero-third-party-dependency
// email composition, template rendering, DKIM signing, ESMTP transport, durable
// background delivery queue, and inbound MIME/DSN/bounce processing primitive for Go
// applications and the RawGo ecosystem.
//
// Architectural Pillars:
//
//   - Message Composition, Templates & DKIM Signing: RFC 5322 / MIME composition with
//     text/plain, text/html, multipart/alternative, multipart/related (inline CID
//     resources), and multipart/mixed attachments; quoted-printable and base64 transfer
//     encodings; RFC 2047 UTF-8 display names and subjects; strict CRLF/NUL header
//     injection defense; envelope vs header separation (EnvelopeFrom, EnvelopeTo, and
//     Bcc privacy); safe html/template + text/template rendering with automatic
//     plain-text fallback and browser preview generation; and native RFC 6376 DKIM
//     signing (ed25519-sha256 and rsa-sha256).
//   - ESMTP Transport & Pluggable Transports: Native TCP/TLS ESMTP client with EHLO
//     capability negotiation (STARTTLS, AUTH PLAIN/LOGIN/CRAM-MD5, SIZE, 8BITMIME),
//     implicit TLS and required/opportunistic STARTTLS with strict hostname verification,
//     bounded connection pooling with RSET/NOOP health checks, streaming dot-stuffing
//     writes, structured per-recipient outcomes (SendReceipt, RecipientOutcome), and
//     MemoryTransport, FileTransport (.eml), and FailoverTransport implementations.
//   - Durable Background Delivery & Recipient-Aware Retries: MailQueue with optional
//     atomic disk spool persistence, crash recovery, idempotency deduplication, bounded
//     concurrency and backpressure (ErrQueueFull), scheduled delivery (SendAt),
//     recipient-subset retries that never re-send to already-accepted recipients, and
//     dead-letter inspection/replay.
//   - Inbound MIME Parsing, DKIM Verification & Bounce Analysis: Bounded RFC 5322/MIME
//     parser (ParseMessage), DKIM signature verifier (VerifyDKIM), and RFC 3464 Delivery
//     Status Notification (DSN) & ARF complaint analyzer (ParseBounce).
//
// Complete Primitive Independence:
//
// This module uses only the Go standard library and contains zero third-party or
// sibling RawGo dependencies. Importing this package never starts background workers
// or opens network connections.
package mail
