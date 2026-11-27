# Changelog — `rawgo-mail` (`github.com/ericsonweah/rawgo/primitives/mail`)

## `v0.2.0` (2026-11-03)

### Added
- **Full RFC 5322 & Nested MIME Composition**:
  - `Message.WriteTo(io.Writer)` streaming serialization, `InlineResource` (`multipart/related` `cid:` embedding), `io.Reader` streaming attachments, `EnvelopeFrom`/`EnvelopeTo` separation, `InReplyTo`, `References`, `Priority`, `ListUnsubscribe`, and `ListUnsubscribeOneClick` (RFC 8058).
  - `GeneratePlainTextFromHTML` automatic plain-text fallback generator.
  - Preserved RFC 5322 display names on `From`, `To`, `Cc`, and `Reply-To` with RFC 2047 UTF-8 Q-encoding.
- **RFC 6376 DKIM Signing & Verification**:
  - `SignDKIM` (`c=relaxed/relaxed`, `ed25519-sha256` and `rsa-sha256`) and `VerifyDKIM`.
- **Upgraded ESMTP Client & Pluggable Transports**:
  - `EHLO` capability negotiation, `STARTTLS` (`TLSModeStartTLSRequired`, `TLSModeOpportunistic`) and implicit TLS (`TLSModeImplicit`), `AUTH PLAIN`/`LOGIN`/`CRAM-MD5`, idle connection pooling (`MaxIdleConns`, `IdleTimeout`), streaming `dotStuffingWriter`, and `SendMessage` returning `SendReceipt` with per-recipient `RecipientOutcome` and `StatusAmbiguousPostData`.
  - `Transport` interface with `MemoryTransport`, `FileTransport`, and `FailoverTransport`.
- **Templates, Preview & Transactional Workflows**:
  - `TemplateRegistry`, `RenderPreviewHTML`, `ComposeVerificationEmail`, `ComposePasswordResetEmail`, and `ComposeTransactionalReceipt`.
- **Durable Background `MailQueue`**:
  - Atomic disk spooling (`SpoolDir`), `Recover()`, `IdempotencyKey` deduplication (`ErrDuplicateMessage`), backpressure (`MaxPending`, `ErrQueueFull`), scheduled delivery (`EnqueueAt`), recipient-subset retry logic, dead-letter inspection/replay, and graceful `Shutdown(ctx)`.
- **Inbound MIME Parser & Bounce Analyzer**:
  - Bounded `ParseMessage` and RFC 3464 DSN (`message/delivery-status`) + ARF (`message/feedback-report`) `ParseBounce`.

## `v0.1.0`
- Initial `Message`, `Attachment`, `SMTPClient.Send`, and `TestSMTPServer`.
