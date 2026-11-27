# RawGo Hash Standalone Showcase (`examples/hash-showcase`)

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/hash` (`rawgo-hash`) directly in an ordinary Go application without RawGo MVC:

1. **Single-Pass Multi-Algorithm Streaming & W3C SRI**: Computes `SHA-256`, `SHA-384`, and `BLAKE2b-256` digests in one streaming pass and verifies W3C Subresource Integrity (`SRI`) attributes.
2. **Password Hashing & Transparent Migration**: Hashes a password with `PBKDF2-SHA256`, inspects parameters, and transparently upgrades it to `Argon2id` (`v=19`) on login via `PasswordManager.VerifyAndUpgrade`.
3. **Keyed MAC Ring & Webhook Verification**: Verifies rotated HMAC keys with `MACRing` and replay-protected `t=<unix>,v1=<hex>` webhook headers with `WebhookSigner`.
4. **Domain-Separated Key Hierarchy**: Derives isolated `SecretKey` subkeys via RFC 5869 `HKDF-SHA256` (`KeyHierarchy`) and scrubs key material on cleanup.
5. **Deterministic Directory Manifests**: Generates and verifies a `BLAKE2b-256` directory manifest and aggregate Merkle/tree digest (`GenerateManifest` / `VerifyDir`).

## Run & Test

```bash
cd examples/hash-showcase
GOWORK=off GOPROXY=off GOSUMDB=off go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off go run .
```
