# `examples/mime-showcase` — Standalone `rawgo-mime` Application

This example demonstrates [`github.com/ericsonweah/rawgo/primitives/mime`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/mime) in an ordinary Go `net/http` application **without** adopting RawGo MVC, a container, or any third-party packages.

## Capabilities Demonstrated
1. **HTTP `Accept` Negotiation (`NegotiateAccept`)**: Ranks client media ranges, honors `q=0` exclusions, and writes `Vary: Accept` + `X-Content-Type-Options: nosniff`.
2. **Request `Content-Type` Validation (`ValidateRequestContentType`)**: Rejects unsupported request media types with `415 Unsupported Media Type`.
3. **Bounded Multipart Streaming (`NewMultipartReaderFromContentType`)**: Streams repeated form fields and file parts within strict cumulative byte and part budgets.
4. **Non-Destructive Stream Identification & Policy Enforcement (`IdentifyReader` + `EvaluatePolicy`)**: Distinguishes container subformats (such as `application/epub+zip` inside a ZIP stream) without consuming the stream, and blocks spoofed uploads (`\x7fELF` disguised as `avatar.png`).
5. **Nested MIME Message Composition & Reading (`ComposeEnvelopeBody`, `WriteMIMEBody`, `ReadMIMEBody`)**: Composes and parses a `multipart/mixed` -> `multipart/related` -> `multipart/alternative` message with inline `Content-ID` assets and internationalized attachment filenames (`प्रस्ताव-2026.pdf`).

## Verification

```bash
cd examples/mime-showcase
go vet ./...
CGO_ENABLED=1 go test -v -race ./...
go run .
```
