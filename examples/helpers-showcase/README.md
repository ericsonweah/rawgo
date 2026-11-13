# `rawgo-helpers` Standalone Showcase

This directory contains a standalone ordinary Go `net/http` application that consumes `github.com/ericsonweah/rawgo/primitives/helpers` (`v0.2.0`) directly without RawGo MVC or any third-party dependency.

## Demonstrated Capabilities

- **String, Slug, Email Masking & Quote-Aware Tokenization**: `ToSlug`, `MaskEmail`, and `TokenizeQuoted`.
- **Overflow-Safe Math & Statistical Aggregation**: `CheckedAddInt64`, `Clamp`, `SummarizeNumbers` (Welford's online variance + percentiles), and `FormatThousands`.
- **Calendar & Business-Day Arithmetic**: `AddBusinessDays` and `EndOfQuarter`.
- **Slice Diffing & Defaulting**: `DiffSlices` and `DefaultIfZero`.
- **URL Redaction & Traversal-Safe Paths**: `ParseURLBuilder` (`RedactedString`), `SanitizeFilename`, and `SafeJoinPath`.

## Verification

```bash
cd examples/helpers-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
```
