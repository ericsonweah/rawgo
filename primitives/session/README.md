# `rawgo.local/primitives/session`

Standalone, zero-dependency HTTP session lifecycle primitive for Go with durable file and memory stores, HMAC-SHA256 signed cookies, session fixation regeneration, and flash messages.

## Capabilities

- **Durable & In-Memory Stores**: `FileStore` (atomic write-rename JSON storage with hex-ID containment) and `MemoryStore`.
- **Signed Cookies**: Constant-time HMAC-SHA256 verification, `HttpOnly`, `SameSite`, and `Secure` attributes.
- **Expiration & Fixation Defense**: Enforces both sliding `IdleTimeout` and hard `AbsoluteLifetime`; `Regenerate` rotates session IDs on privilege changes; `Destroy` revokes server-side state immediately.
- **Flash Messages**: `AddFlash` and `PopFlashes` for one-time cross-redirect feedback.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
