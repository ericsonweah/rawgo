# `rawgo-mail` (`github.com/ericsonweah/rawgo/primitives/mail` — `v0.2.0`)

`rawgo-mail` is RawGo's zero-dependency, standalone email composition, rendering, DKIM signing/verification, ESMTP transport, durable background delivery queue, and inbound MIME/bounce processing primitive.

It is built **100% on the Go standard library** (`net`, `crypto/tls`, `crypto/ed25519`, `crypto/rsa`, `mime`, `mime/multipart`, `mime/quotedprintable`, `net/mail`, `html/template`, `text/template`) with zero third-party or sibling RawGo dependencies.

---

## Key Capabilities

1. **RFC 5322 & Nested MIME Message Composition ([`Message`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L41-L65))**:
   - Plain text (`text/plain`), HTML (`text/html`), automatic HTML-to-plain-text fallback synthesis ([`GeneratePlainTextFromHTML`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L351-L433)), `multipart/alternative`, `multipart/related` (inline `cid:` resources via [`InlineResource`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L32-L39)), and `multipart/mixed` (file/byte/streaming [`Attachment`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L23-L30)).
   - Strict separation between SMTP envelope (`EnvelopeFrom`, `EnvelopeTo`, `Bcc`) and visible RFC 5322 headers (`From`, `To`, `Cc`, `Reply-To`), ensuring `Bcc` addresses are never serialized into message headers.
   - Automatic `quoted-printable` body encoding and 76-column `base64` streaming attachment encoding via [`Message.WriteTo`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L487-L770).
   - RFC 2047 UTF-8 encoded-word display names and subjects, threading headers (`Message-ID`, `In-Reply-To`, `References`), priority headers, and RFC 8058 one-click `List-Unsubscribe-Post`.
2. **RFC 6376 DKIM Signing & Verification**:
   - Outbound `c=relaxed/relaxed` signing with both `ed25519-sha256` and `rsa-sha256` via [`SignDKIM`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L807-L883).
   - Inbound `DKIM-Signature` header & body hash verification via [`VerifyDKIM`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/inbound_and_bounces.go#L296-L395).
3. **Pooled ESMTP Client & Pluggable Transports**:
   - [`SMTPClient`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L971-L980) with `EHLO` capability negotiation, `STARTTLS` (`TLSModeStartTLSRequired`, `TLSModeOpportunistic`) and implicit TLS (`TLSModeImplicit`, port 465), `AUTH PLAIN`/`LOGIN`/`CRAM-MD5`, idle connection pooling with `RSET` health checks, streaming dot-stuffing (`dotStuffingWriter`), and structured [`SendReceipt`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L118-L133) with per-recipient [`RecipientOutcome`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L106-L116) and [`StatusAmbiguousPostData`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/mail.go#L79).
   - Pluggable [`Transport`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L19-L22) implementations: [`MemoryTransport`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L35-L40), [`FileTransport`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L140-L143) (`.eml` + `.meta.json`), and [`FailoverTransport`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L221-L224).
4. **Reusable Templates, Developer Preview & Transactional Builders**:
   - [`TemplateRegistry`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L287-L290) (`html/template` + `text/template` with automatic plain-text fallback) and [`RenderPreviewHTML`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L379-L426).
   - Ready-to-use transactional builders: [`ComposeVerificationEmail`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L438-L490), [`ComposePasswordResetEmail`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L505-L545), and [`ComposeTransactionalReceipt`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/templates_and_transports.go#L569-L616).
5. **Durable Background Delivery Queue ([`MailQueue`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/queue_and_reliability.go#L138-L151))**:
   - Optional atomic disk spooling (`SpoolDir`) with crash recovery (`Recover()`), `IdempotencyKey` deduplication (`ErrDuplicateMessage`), bounded queue depth (`MaxPending`, `ErrQueueFull`), scheduled delivery (`EnqueueAt`), **recipient-subset retry** (retrying only transient-4xx failed recipients without re-sending to already-accepted 2xx recipients), dead-letter inspection/replay, and graceful `Shutdown(ctx)`.
6. **Inbound RFC 5322/MIME Parsing & Bounce Analysis**:
   - Bounded [`ParseMessage`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/inbound_and_bounces.go#L50-L157) and RFC 3464 DSN (`message/delivery-status`) + ARF (`message/feedback-report`) bounce classification via [`ParseBounce`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mail/inbound_and_bounces.go#L439-L514).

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

	// Start an ephemeral local ESMTP test server with STARTTLS & AUTH PLAIN
	srv, _ := mail.NewTestSMTPServerWithOptions(mail.TestSMTPServerOptions{
		EnableStartTLS: true,
	})
	defer srv.Close()

	client := mail.NewSMTPClient(mail.SMTPOptions{
		Addr:      srv.Addr(),
		TLSMode:   mail.TLSModeStartTLSRequired,
		TLSConfig: srv.ClientTLSConfig(),
	})
	defer client.Close()

	msg, _ := mail.ComposeVerificationEmail(mail.VerificationEmailParams{
		AppName:         "Acme Cloud",
		From:            "Acme Security <security@acme.example.org>",
		To:              "alice@example.org",
		RecipientName:   "Alice Rivera",
		VerificationURL: "https://acme.example.org/verify?token=xyz",
		VerificationPin: "849201",
	})

	receipt, err := client.SendMessage(ctx, &msg)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Status=%s TLS=%v Accepted=%v\n", receipt.Status, receipt.TLSActive, receipt.AcceptedRecipients)
}
```

---

## Verification

```sh
cd primitives/mail
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
```
