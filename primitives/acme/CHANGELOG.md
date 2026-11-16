# Changelog — `github.com/ericsonweah/rawgo/primitives/acme`

## `v0.2.0` — 2026-11-16

- Upgraded `github.com/ericsonweah/rawgo/primitives/acme` to `v0.2.0`:
  - **RFC 8737 §3 Strict `tls-alpn-01` Responder & Verifier**: added `BuildTLSALPN01Cert`, `VerifyTLSALPN01Cert`, `NewTLSALPN01ResponderConfig`, and `ErrNonCriticalACMEExtension` enforcing critical `1.3.6.1.5.5.7.1.31` 32-byte DER `OCTET STRING` validation.
  - **RFC 8738 IP-Address Identifier Validation & Issuance**: added `IdentifierTypeIP = "ip"`, `IdentifierTypeDNS = "dns"`, `CanonicalizeIPIdentifier`, `FormatRFC8738TLSALPNSNI`, `ParseRFC8738TLSALPNSNI`, `BuildRFC8738CSR`, `IssueRFC8738LeafCertificate`, and `ValidateRFC8738IPCertificate` (canonical IPv4/IPv6 SANs without `CommonName` fallback; `dns-01` disallowed for IP identifiers).
  - **RFC 9773 ACME Renewal Information (`ARI`)**: added `ComputeARICertID`, `ParseARICertID`, `RenewalInfoWindow`, `RenewalInfoSuggestedWindow`, `ServeARIHandler`, `Client.GetRenewalInfo`, `Order.Replaces`, `CreateOrderWithOptions`, and `ObtainCertificateWithOptions`.
  - **RFC 8555 §7.3.4 External Account Binding (`EAB`)**: added `ExternalAccountBinding`, `BuildExternalAccountBindingJWS`, `VerifyExternalAccountBindingJWS`, and full EAB + ARI + RFC 8738 IP support in `LocalTestCA`.

## `v0.1.0` — 2026-11-11

- Initial standalone release of `github.com/ericsonweah/rawgo/primitives/acme`:
  - RFC 8555 ACME v2 `ES256` JWS client, directory discovery, `Replay-Nonce` pool, and automatic `badNonce` retry.
  - `HTTP-01`, RFC 8737 `TLS-ALPN-01` (`"acme-tls/1"` critical `1.3.6.1.5.5.7.1.31` extension), and `DNS-01` challenge responders.
  - `MemoryCertStore` and atomic AES-256-GCM encrypted `FileCertStore`.
  - Fail-closed `HostPolicyFunc`, singleflight `Manager` (`GetCertificate`, `TLSConfig`, `HTTP01Handler`, `HandleTLSALPNConn`, `Start`, `Shutdown`, `ForceRenew`, `RevokeDomain`).
  - Deterministic in-process `LocalTestCA` for zero-network RFC 8555 end-to-end verification.
