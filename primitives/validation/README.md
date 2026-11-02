# `rawgo.local/primitives/validation`

Standalone, zero-dependency server-side input validation and form error-binding primitive for Go.

## Capabilities

- **Fluent & Declarative Rules**: `Required`, `MinLen` / `MaxLen` (UTF-8 rune-aware for international Unicode support), `Email`, `In`, `IntRange`, `Pattern`, `HTTPURL`, `NoControlChars`, and `Check`.
- **Structured Error Mapping**: `Errors` (`map[string][]string`) implementing `error` with per-field lookups for form binding.
- **Safe Old-Input Repopulation**: `SanitizeOldInput` preserves non-sensitive submitted fields while stripping passwords, secrets, and CSRF tokens.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
