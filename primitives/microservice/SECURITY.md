# `rawgo-microservice` Security Architecture & Threat Mitigations

## 1. Service-to-Service Authentication & Key Rotation
- `ServiceAuthenticator` signs every outbound request (`X-RawGo-Service-ID`, `X-RawGo-Timestamp`, `X-RawGo-Nonce`, `X-RawGo-Signature`) using `HMAC-SHA256` over the canonical string `serviceID + "\n" + method + "\n" + requestURI + "\n" + timestamp + "\n" + nonce + "\n" + sha256(body)`.
- Supports `PrimarySecret` and `PreviousSecrets` keyring verification via constant-time `hmac.Equal` for zero-downtime secret rotation.
- Optional `AllowedServices` allowlist and custom `AuthorizerFunc` per endpoint (`ErrPermissionDenied`).

## 2. Replay Attack & Clock Skew Protection
- Inbound requests outside `MaxClockSkew` (default 2 minutes) are rejected (`ErrClockSkewExceeded`).
- Every verified `(serviceID, nonce)` pair is recorded in a bounded replay cache (`MaxNonces`, default 16,384) and rejected with `ErrReplayDetected` if re-submitted within the validity window.

## 3. Mutual TLS (`mTLS`) & SPIFFE Identity Extraction
- `BuildMTLSConfig` enforces TLS 1.2+ and `tls.RequireAndVerifyClientCert` when `requireClientCert` is true.
- `VerifyRequest` inspects `r.TLS.PeerCertificates` and extracts `spiffe://` SAN URIs and X.509 `CommonName` into `ServicePrincipal`.

## 4. Bounded Untrusted Inputs & Safe Error Reporting
- Every endpoint enforces `MaxBodyBytes` (default 4 MiB) and every client enforces `MaxResponseBytes` (default 10 MiB).
- `NewRedactingLogger` masks sensitive attributes (`secret`, `password`, `token`, `authorization`, `signature`, `cookie`, `api_key`) as `[REDACTED]`.
