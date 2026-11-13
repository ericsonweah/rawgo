# `examples/mail-showcase` — Standalone `rawgo-mail` (`github.com/ericsonweah/rawgo/primitives/mail`) Showcase

Demonstrates `rawgo-mail` (`github.com/ericsonweah/rawgo/primitives/mail` `v0.2.0`) in an ordinary Go application **without** importing `github.com/ericsonweah/rawgo/mvc` or any sibling RawGo primitive:

1. **Template Rendering & Plain-Text Synthesis**: `TemplateRegistry` compiling HTML templates with automatic plain-text fallback and Bcc privacy.
2. **RFC 6376 DKIM Signing & Verification**: `SignDKIM` and `VerifyDKIM` using `ed25519-sha256`.
3. **Pooled ESMTP over `STARTTLS` + `AUTH CRAM-MD5`**: `SMTPClient` negotiating `STARTTLS`, authenticating via `CRAM-MD5`, and reusing warm connections (`RSET`).
4. **Durable Background `MailQueue`**: Disk-spooled background delivery of a transactional PDF receipt (`ComposeTransactionalReceipt`).
5. **Inbound MIME & RFC 3464 Bounce Parsing**: `ParseMessage` and `ParseBounce` extracting attachments and classifying hard bounces (`5.1.1`).

## Verification

```sh
cd examples/mail-showcase
GOWORK=off go test -v ./...
GOWORK=off go run .
```
