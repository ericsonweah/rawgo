# Security Policy & Hardening — `rawgo-helpers` (`v0.2.0`)

## 1. Zero Supply-Chain Surface
`github.com/ericsonweah/rawgo/primitives/helpers` uses exclusively the Go standard library (`CGO_ENABLED=0`, zero `require`/`replace` directives).

## 2. Defensive Boundaries
- **Lexical Path Traversal Protection (`SafeJoinPath`)**: Rejects `..` segments that escape `baseDir`, NUL bytes (`\x00`), and cross-volume paths with `ErrPathTraversal` / `ErrInvalidPath`.
- **Cross-Platform Filename Sanitization (`SanitizeFilename`)**: Strips control characters, path separators, and Windows reserved device names (`CON`, `PRN`, `AUX`, `NUL`, `COM1`..`COM9`, `LPT1`..`LPT9`).
- **Automatic Credential & Query Redaction (`URLBuilder.RedactedString`)**: Masks URL userinfo passwords and sensitive query parameters (`token`, `access_token`, `refresh_token`, `api_key`, `key`, `secret`, `password`, `sig`, `signature`).
- **Two's-Complement Integer Overflow Guards**: `CheckedAddInt64`, `CheckedSubInt64`, `CheckedMulInt64`, `CheckedDivInt64`, and `ToInt64` explicitly guard against `math.MinInt64 / -1` and `uint64 > math.MaxInt64` overflows.
- **Constant-Time String Comparison**: `ConstantTimeEqualString` uses `crypto/subtle.ConstantTimeCompare`.
