# RawGo Standalone JWT Showcase (`examples/jwt-showcase`)

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/jwt` directly in a standard Go application without RawGo MVC:

1. **Ed25519 Key Generation & RFC 7638 Thumbprint**: Generates `Ed25519` keys and computes JWK SHA-256 thumbprints.
2. **Zero-Downtime Key Rotation**: Rotates the primary signing key in `jwt.KeyRing` while preserving previous verification keys.
3. **JWKS HTTP Publication & Hardened `RemoteJWKSSource`**: Serves RFC 7517 JWKS and verifies tokens through a cached, rate-limited `RemoteJWKSSource`.
4. **Access + Refresh Token Rotation & Replay Detection**: Issues token pairs, enforces `PurposeAccess` vs `PurposeRefresh` isolation, and detects refresh token replay via `RefreshReuseDetector`.
5. **Standard `net/http` Middleware**: Protects routes with `mgr.BearerMiddleware` and `jwt.RequireScopes`.

## Run & Test

```sh
GOWORK=off GOPROXY=off GOSUMDB=off go run .
GOWORK=off GOPROXY=off GOSUMDB=off go test -v ./...
```
