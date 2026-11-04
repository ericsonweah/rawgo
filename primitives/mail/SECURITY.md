# `rawgo-mail` Security Architecture & Threat Mitigations

## 1. Header & SMTP Command Injection Prevention
- Every header name, header value, display name, subject, MIME content type, attachment filename, and email address is validated against CR (`\r`), LF (`\n`), and NUL (`\x00`) injection (`ErrHeaderInjection`).
- Reserved structural headers (`From`, `To`, `Cc`, `Bcc`, `Reply-To`, `Subject`, `Date`, `Message-ID`, `MIME-Version`, `Content-Type`, `Content-Transfer-Encoding`, `DKIM-Signature`) cannot be overridden or smuggled via `Message.Headers`.
- SMTP `MAIL FROM:<...>` and `RCPT TO:<...>` commands strictly validate and canonicalize addresses via `net/mail.ParseAddress` and reject embedded angle brackets or control characters.

## 2. `Bcc` & Envelope Privacy
- `Message.Bcc` and `Message.EnvelopeTo` are used strictly for SMTP `RCPT TO` commands and are **never** written into RFC 5322 message headers (`Message.WriteTo` / `Message.Bytes`).

## 3. Transport TLS Enforcement & Credential Redaction
- `TLSModeStartTLSRequired` (default when `TLSConfig != nil`) verifies that the server advertises `STARTTLS`, upgrades the connection, and aborts before `AUTH` if `STARTTLS` is unavailable (preventing downgrade attacks).
- Refuses `AUTH PLAIN` / `AUTH LOGIN` over unencrypted non-loopback connections unless `AllowInsecureAuth` is explicitly enabled.
- `SMTPOptions.String()` and `MailEvent` observers redact `Password` (`[REDACTED]`) and mask email addresses via `MaskEmailAddress` (`a***e@example.org`).

## 4. Template Escaping & Attachment Sanitization
- HTML email templates in `TemplateRegistry` use `html/template` contextual auto-escaping.
- Attachment and inline resource filenames strip directory components (`filepath.Base`), reject `..` traversal sequences, and enforce `MaxAttachmentBytes` (`ErrMessageTooLarge`).

## 5. Bounded Untrusted Inbound MIME Parsing
- `ParseMessage` enforces `MaxMessageBytes` (default 25 MiB), `MaxAttachments` (default 50), and `MaxMIMEDepth` (default 8) to prevent memory exhaustion and nested multipart bomb attacks.
