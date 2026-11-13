# Changelog — `github.com/ericsonweah/rawgo/primitives/acme`

## `v0.1.0` — 2026-11-11

- Initial standalone release of `github.com/ericsonweah/rawgo/primitives/acme`:
  - RFC 8555 ACME v2 `ES256` JWS client, directory discovery, `Replay-Nonce` pool, and automatic `badNonce` retry.
  - `HTTP-01`, RFC 8737 `TLS-ALPN-01` (`"acme-tls/1"` critical `1.3.6.1.5.5.7.1.31` extension), and `DNS-01` challenge responders.
  - `MemoryCertStore` and atomic AES-256-GCM encrypted `FileCertStore`.
  - Fail-closed `HostPolicyFunc`, singleflight `Manager` (`GetCertificate`, `TLSConfig`, `HTTP01Handler`, `HandleTLSALPNConn`, `Start`, `Shutdown`, `ForceRenew`, `RevokeDomain`).
  - Deterministic in-process `LocalTestCA` for zero-network RFC 8555 end-to-end verification.
