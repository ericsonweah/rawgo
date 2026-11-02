# `rawgo.local/primitives/mail`

Standalone, zero-dependency RFC 5322 / MIME email composer, native TCP/TLS SMTP client, and controlled local SMTP test server fixture for Go.

## Capabilities

- **RFC 5322 & MIME Composition**: Supports `text/plain`, `text/html`, `multipart/alternative`, and `multipart/mixed` base64 attachments with RFC 2047 UTF-8 subjects.
- **Header Injection Defense**: Rejects CR/LF/NUL characters in addresses, subjects, filenames, and custom headers (`ErrHeaderInjection`).
- **Native SMTP Wire Protocol (`SMTPClient`)**: Speaks `EHLO`, `AUTH PLAIN`, `MAIL FROM`, `RCPT TO`, `DATA` (with RFC 5321 dot-stuffing), and `QUIT` over TCP with context deadlines.
- **Controlled Protocol Fixture (`TestSMTPServer`)**: Real local TCP SMTP server fixture capturing delivered envelopes and MIME messages and supporting failure injection (`554`).

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
