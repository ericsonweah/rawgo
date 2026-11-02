# `rawgo.local/primitives/security`

Standalone, zero-dependency security, cryptography, authentication, and authorization primitive for Go.

## Capabilities

- **Password Hashing**: RFC 8018 PBKDF2-HMAC-SHA256 (`crypto/pbkdf2`, `crypto/rand`, `crypto/subtle`).
- **Key Derivation & Encryption**: RFC 5869 HKDF-SHA256 (`crypto/hkdf`), AES-256-GCM (`AESCipher`), and HMAC-SHA256 signed expiring tokens (`TokenSigner`).
- **CSRF Protection**: Signed synchronizer cookies + form/header token comparison + `Sec-Fetch-Site` and `Origin` validation.
- **Security Headers & Rate Limiting**: CSP, `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, and bounded per-client rate limiting.
- **Authentication & Authorization (`Principal`, `Gate`)**: Role-based access control (RBAC) and resource-ownership policies with explicit `ErrUnauthenticated` (401) and `ErrForbidden` (403) boundaries.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
