# `github.com/ericsonweah/rawgo/primitives/acme` (`v0.2.0`)

Standalone, zero-third-party-dependency **RFC 8555 ACME v2**, **RFC 8737 `tls-alpn-01`**, **RFC 8738 IP-Address Issuance**, and **RFC 9773 ACME Renewal Information (ARI)** automated TLS certificate management primitive for Go `1.27+`.

## Capabilities

- **RFC 8555 ACME v2 Protocol Client & External Account Binding (`Client`, `ExternalAccountBinding`)**:
  - Canonical RFC 7638 ECDSA P-256 JWK thumbprints and flattened `ES256` (`R || S`) JWS signing (`POST-as-GET` and JSON payloads).
  - **RFC 8555 §7.3.4 External Account Binding (`EAB`)**: inner `HS256` HMAC-SHA256 JWS generation and constant-time server verification (`BuildExternalAccountBindingJWS`, `VerifyExternalAccountBindingJWS`).
  - Bounded `Replay-Nonce` pool with automatic `urn:ietf:params:acme:error:badNonce` recovery.
- **RFC 8737 `tls-alpn-01` & RFC 8738 IP-Address Identifier Issuance**:
  - **RFC 8737 `tls-alpn-01` (`"acme-tls/1"`)**: `BuildTLSALPN01Cert`, `VerifyTLSALPN01Cert`, and `NewTLSALPN01ResponderConfig` carrying critical `id-pe-acmeIdentifier` (`1.3.6.1.5.5.7.1.31`) ASN.1 DER `OCTET STRING` `SHA-256(keyAuthorization)` and strictly rejecting non-critical extensions per RFC 8737 §3.
  - **RFC 8738 IP Identifiers (`IdentifierTypeIP = "ip"`)**: `CanonicalizeIPIdentifier`, reverse-ARPA SNI negotiation (`FormatRFC8738TLSALPNSNI` / `ParseRFC8738TLSALPNSNI`), and X.509 IPv4/IPv6 SAN issuance without `CommonName` fallback (`BuildRFC8738CSR`, `IssueRFC8738LeafCertificate`, `ValidateRFC8738IPCertificate`).
  - **RFC 8555 `http-01` & `dns-01`**: `ChallengeRegistry.HTTP01Handler(fallback)` and pluggable `DNS01Provider` wildcard issuance.
- **RFC 9773 ACME Renewal Information (`ARI`)**:
  - Exact `base64url(AKI) + "." + base64url(DER_Serial)` construction and validation (`ComputeARICertID`, `ParseARICertID`).
  - Server-side `ServeARIHandler` with `RenewalInfoWindow` + `Retry-After` headers, client-side `Client.GetRenewalInfo`, and `Order.Replaces` incident-response renewal tracking (`ObtainCertificateWithOptions`).
- **Encrypted-at-Rest Persistence & Singleflight Lifecycle (`FileCertStore`, `MemoryCertStore`, `Manager`)**:
  - Atomic `0600` temp-file + `fsync` + `rename` persistence with optional **AES-256-GCM** encryption at rest.
  - Fail-closed `HostPolicyFunc`, singleflight deduplication across concurrent `tls.Config.GetCertificate` handshakes, and explicit `Start(ctx)` / `Shutdown(ctx)` lifecycle.
- **Deterministic Offline Verification (`LocalTestCA`)**:
  - In-process RFC 8555 / 8737 / 8738 / 9773 ACME CA (`StartLocalTestCA`) with Root + Intermediate CA chain, live `http-01` / `tls-alpn-01` / `dns-01` dial validation, EAB enforcement, ARI endpoints, and `replaces` tracking.

## Isolation Guarantee

`github.com/ericsonweah/rawgo/primitives/acme` imports **only** the Go `1.27` standard library and zero sibling RawGo modules or third-party dependencies.
