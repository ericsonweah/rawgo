# `rawgo-mail` (`github.com/ericsonweah/rawgo/primitives/mail` — `v0.2.0`)

`rawgo-mail` is RawGo's zero-dependency, standalone email composition, safe Markdown rendering, DKIM signing/verification, ESMTP transport, durable background delivery queue, and inbound MIME/bounce reconciliation primitive.

It is built **100% on the Go standard library** (`net`, `crypto/tls`, `crypto/ed25519`, `crypto/rsa`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net/mail`, `html/template`, `text/template`) with zero third-party or sibling RawGo dependencies. Importing `mail` or constructing `SMTPClient` / `MailQueue` starts **zero** background goroutines and opens **zero** network sockets.

---

## Key Capabilities & Guarantees

1. **RFC 5322 & Nested MIME Message Composition (`Message`)**:
   - Plain text (`text/plain`), HTML (`text/html`), automatic HTML-to-plain-text fallback synthesis (`GeneratePlainTextFromHTML`), `multipart/alternative`, `multipart/related` (inline `cid:` resources via `InlineResource`), and `multipart/mixed` (file/byte/streaming `Attachment`).
   - Strict separation between SMTP envelope (`EnvelopeFrom`, `EnvelopeTo`, `Bcc`) and visible RFC 5322 headers (`From`, `To`, `Cc`, `Reply-To`), ensuring `Bcc` addresses are never serialized into message headers and rejecting CRLF header injection (`ErrHeaderInjection`).
   - Automatic `quoted-printable` body encoding, 76-column `base64` streaming attachment encoding, RFC 2047 UTF-8 encoded-word headers, and RFC 8058 one-click `List-Unsubscribe-Post`.
2. **Safe Markdown Email Rendering, Reusable Components & Localization (`markdown_templates.go`)**:
   - `RenderMarkdownFragment`, `RenderMarkdownLayout`, and `ComposeMarkdownMessage` simultaneously produce responsive email-client-safe inline-CSS `HTMLBody` and clean structured `TextBody` (`multipart/alternative`).
   - Built-in reusable components: `RenderButton`, `RenderPanel`, `RenderTable`, and `RenderCodeBox`.
   - **XSS & URL Allowlist Guarantees**: Raw HTML tags/attributes in Markdown input are HTML-escaped, and `SanitizeMailURL` permits **only** `http://`, `https://`, and `mailto:` targets (stripping `javascript:`, `data:`, `vbscript:`, control characters, and malformed schemes to inert text).
   - **Localization & RTL/LTR Direction**: `MailCatalog`, `TemplateRegistry.RegisterLocalizedMarkdown`, and `RenderLocalizedMarkdown` resolve locale chains (exact -> base language -> fallback locale) and automatically set `dir="rtl"` / `dir="ltr"` via `InferDirection` (`ar`, `he`, `fa`, `ur`, etc.).
3. **RFC 6376 DKIM Signing & Verification**:
   - Outbound `c=relaxed/relaxed` signing with both `ed25519-sha256` and `rsa-sha256` (`SignDKIM`) and inbound header/body hash verification (`VerifyDKIM`).
4. **Pooled ESMTP Client, Streaming Size Enforcement & Pluggable Transports**:
   - `SMTPClient` with `EHLO` capability negotiation, `STARTTLS` (`TLSModeStartTLSRequired`, `TLSModeOpportunistic`) and implicit TLS (`TLSModeImplicit`, port 465), `AUTH PLAIN`/`LOGIN`/`CRAM-MD5`, idle connection pooling with `RSET` health checks, and per-recipient `SendReceipt` (`StatusRelayAccepted`, `StatusPartiallyAccepted`, `StatusAmbiguousPostData`).
   - **Streaming `DATA` Size Guard (`MaxMessageBytes`, `ErrMessageTooLarge`)**: Enforces maximum serialized message bytes both via `Message.WriteMIMETo(w, maxBytes)` preflight and live during SMTP `DATA` streaming, aborting the connection *before* writing the terminating `\r\n.\r\n` if exceeded so oversized messages are never accepted by the relay and dot-stuffing state is never corrupted.
   - Pluggable `Transport` implementations: `MemoryTransport`, `FileTransport` (`.eml` + `.meta.json`), and `FailoverTransport`.
5. **Durable Queue & Bounce/Complaint Reconciliation (`MailQueue`, `ReconcileBounce`)**:
   - Optional atomic disk spooling (`SpoolDir`) with crash recovery (`Recover()`), `IdempotencyKey` deduplication (`ErrDuplicateMessage`), bounded queue depth (`MaxPending`, `ErrQueueFull`), scheduled delivery (`EnqueueAt`), recipient-subset retry (retrying only transient-4xx failed recipients), and ambiguous post-DATA quarantine (`StatusAmbiguousPostData` is never auto-retried).
   - **Inbound Bounce & ARF Complaint Reconciliation**: `ParseMessage` + `ParseBounce` classify RFC 3464 DSN (`message/delivery-status`) and ARF (`message/feedback-report`) reports; `MailQueue.ReconcileBounce` correlates `OriginalMessageID` (normalizing `<id>` vs `id`) against accepted jobs, transitions jobs to `StatusBounced` or `StatusComplained`, populates `SuppressionList` for hard bounces and complaints, persists updated spool state, and emits deep-copied job snapshots to `QueueConfig.Observer` outside internal locks (race-free under concurrent `ProcessOne` + `ReconcileBounce`).

---

## Limitations

- `MailQueue` disk spooling (`SpoolDir`) is designed for single-node local durability; multi-node distributed work claiming belongs in `rawgo-queue` or external SQL/broker outboxes.
- `SMTPClient` speaks standard client-to-MSA/MTA ESMTP; direct MX lookup/multi-hop MTA relay server operation is outside this package's scope.

---

## Quick Start (Standalone Go)

```go
package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

func main() {
	ctx := context.Background()

	srv, _ := mail.NewTestSMTPServerWithOptions(mail.TestSMTPServerOptions{
		EnableStartTLS: true,
	})
	defer srv.Close()

	client := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:            srv.Addr(),
		TLSMode:         mail.TLSModeStartTLSRequired,
		TLSConfig:       srv.ClientTLSConfig(),
		MaxMessageBytes: 10 << 20,
	})
	defer client.Close()

	msg, _ := mail.ComposeMarkdownMessage(mail.Message{
		From:    "Acme Security <security@acme.example.org>",
		To:      []string{"alice@example.org"},
		Subject: "Verify your account",
	}, "## Welcome, Alice\n\n"+mail.RenderButton("Verify Email", "https://acme.example.org/verify?token=xyz").String(), nil)

	receipt, err := client.SendMessage(ctx, &msg)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Status=%s TLS=%v Accepted=%v\n", receipt.Status, receipt.TLSActive, receipt.AcceptedRecipients)
}
```

---

## Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
```
