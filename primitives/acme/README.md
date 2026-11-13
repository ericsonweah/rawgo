# `github.com/ericsonweah/rawgo/primitives/acme` (`v0.1.0`)

Standalone, zero-third-party-dependency **RFC 8555 ACME v2** automated TLS certificate management primitive for Go `1.27+`.

## Capabilities

- **RFC 8555 ACME v2 Protocol Client (`Client`)**:
  - Canonical RFC 7638 ECDSA P-256 JWK thumbprints and flattened `ES256` (`R || S`) JWS signing (`POST-as-GET` and JSON payloads).
  - Bounded `Replay-Nonce` pool with automatic `urn:ietf:params:acme:error:badNonce` recovery.
  - Account registration (`newAccount` + `Location` KID persistence), order creation, authorization polling, PKCS#10 CSR generation (`newOrder` / `finalize`), PEM chain download, and `revokeCert`.
- **All 3 Standard ACME Challenge Responders**:
  - **RFC 8737 `tls-alpn-01` (`"acme-tls/1"`)**: dynamic self-signed X.509 validation certificate carrying critical `id-pe-acmeIdentifier` (`1.3.6.1.5.5.7.1.31`) ASN.1 `OCTET STRING` `SHA-256(keyAuthorization)`, designed to run on the **same unified TLS port** as HTTPS, WebSockets, and custom TLS-ALPN streams.
  - **RFC 8555 `http-01`**: `ChallengeRegistry.HTTP01Handler(fallback)` serving `/.well-known/acme-challenge/{token}` with strict token validation.
  - **RFC 8555 `dns-01`**: pluggable `DNS01Provider` (`Present` / `CleanUp`) supporting wildcard (`*.example.com`) issuance.
- **Encrypted-at-Rest Persistence (`FileCertStore` & `MemoryCertStore`)**:
  - Atomic `0600` temp-file + `fsync` + `rename` persistence with optional **AES-256-GCM** encryption at rest bound to domain/account AAD.
- **Singleflight Lifecycle Manager (`Manager`)**:
  - Fail-closed `HostPolicyFunc` (`AllowDomains(...)`) preventing unauthorized domain issuance.
  - Singleflight deduplication across concurrent `tls.Config.GetCertificate` handshakes.
  - Explicit `Start(ctx)` / `Shutdown(ctx)` background renewal loop (zero goroutines started on package import or `NewManager`).
- **Deterministic Offline Verification (`LocalTestCA`)**:
  - Full in-process RFC 8555 ACME v2 CA (`StartLocalTestCA`) with ephemeral Root + Intermediate X.509 CA chain, live `http-01` / `tls-alpn-01` / `dns-01` dial verification, `InjectBadNonces`, and revocation tracking.

## Isolation Guarantee

`github.com/ericsonweah/rawgo/primitives/acme` imports **only** the Go standard library (`crypto/ecdsa`, `crypto/tls`, `crypto/x509`, `crypto/aes`, `crypto/cipher`, `encoding/asn1`, `net/http`, etc.) and zero sibling RawGo modules or third-party dependencies.
