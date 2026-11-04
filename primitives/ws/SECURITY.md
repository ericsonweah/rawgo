# `rawgo-ws` Security Model & Hardening Guide

`rawgo-ws` (`package rawws`) is engineered with defense-in-depth defaults against protocol, memory, origin, and authorization attacks.

---

## 1. Cross-Site WebSocket Hijacking (CSWSH) & Origin Enforcement

Browsers attach ambient cookies to WebSocket upgrade requests regardless of the initiating page's origin. `rawws.OriginPolicy` enforces strict validation during the HTTP upgrade handshake:
- **`OriginSameHost` (Default)**: Verifies that the browser `Origin` header's host and effective port match the HTTP request's `Host` header.
- **`Origin: null` Rejection**: `AllowNullOrigin` defaults to `false`, rejecting upgrades initiated from sandboxed `iframe` or `file://` contexts.
- **`OriginAllowList`**: Permits exact `scheme://host[:port]` matches and explicit subdomain wildcards (`*.tenant.example.com`) while rejecting lookalike domain suffixes (`tenant.example.com.attacker.org`).
- **Cookie-Authenticated Endpoints**: Set `AllowMissingOrigin: false` when relying on browser cookies so non-Origin requests are rejected.

## 2. RFC 6455 Wire Validation & Memory Exhaustion Defenses

- **Masking Direction Enforcement**: Server connections reject unmasked client frames with `CloseProtocolError (1002)` (`ErrUnmaskedClientFrame`). Client connections reject masked server frames (`ErrMaskedServerFrame`).
- **Minimal Extended Length Validation**: 16-bit extended lengths `< 126` and 64-bit extended lengths `< 65536` (or with MSB set) are rejected with `CloseProtocolError (1002)`.
- **Bounded Frame & Message Reassembly**: `MaxMessageBytes` (default `1 MiB`) caps both single-frame and multi-frame continuation payloads before allocation.
- **Non-Resetting `MessageAssemblyTimeout`**: Prevents slowloris continuation attacks where a peer trickles 1-byte continuation frames indefinitely.
- **RFC 7692 Zip-Bomb Defense**: `decompressDeflate` wraps `flate.NewReader` in `io.LimitReader(fr, maxDecompressedBytes+1)`, aborting decompression immediately with `CloseMessageTooBig (1009)` if decompressed output exceeds `MaxMessageBytes`.
- **Whole-Message UTF-8 & Close-Code Validation**: Invalid UTF-8 in text frames or close reasons triggers `CloseInvalidFramePayloadData (1007)`. Reserved/invalid wire close codes (`1004`, `1005`, `1006`, `1015`, `<1000`, `1016..2999`, `>=5000`) and 1-byte close payloads trigger `CloseProtocolError (1002)`.

## 3. Authentication, Credential Expiration, Multi-Tenancy & Secret Redaction

- **Handshake Authentication (`ConnectionAuthenticator`)**: Authenticates upgrades before hijacking and assigns `Principal`, `Namespace`, `Metadata`, and `CredentialExpiry`.
- **Mid-Session Credential Expiry (`CredentialRevalidator`)**: Long-lived sessions whose credentials expire are revalidated on message arrival or closed with `ClosePolicyViolation (1008)`.
- **Multi-Tenant Room Isolation**: Room subscriptions and broadcasts are partitioned by `Session.Namespace()` (`namespace + "\x00" + room`), preventing cross-tenant data leakage.
- **Room & Message Authorization (`RoomAuthorizer`, `MessageAuthorizer`)**: Enforces `PermSubscribe` and `PermPublish` per room and per message.
- **Secret Redaction (`RedactSensitiveMeta`)**: Automatically replaces `authorization`, `cookie`, `token`, `secret`, `password`, and `api_key` metadata fields with `"[REDACTED]"` in presence snapshots and diagnostic events.

## 4. Client SSRF Protection

- **`BlockPrivateDestinations` & `DestinationValidator`**: When enabled on `ClientConfig`, resolves target host IPs prior to TCP dial and blocks loopback (`127.0.0.0/8`, `::1`), RFC 1918 / RFC 4193 private ranges, link-local (`169.254.0.0/16`), multicast, and unspecified addresses (`ErrDestinationBlocked`).
