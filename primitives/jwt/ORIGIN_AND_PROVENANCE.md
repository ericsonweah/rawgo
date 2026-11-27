# `rawgo-jwt` Origin, Provenance & Relationship to `primitives/security/jwt.go`

## 1. Architectural Relationship

Prior to `rawgo-jwt`, RawGo's JWT capabilities lived inside [`primitives/security/jwt.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/jwt.go) (`github.com/ericsonweah/rawgo/primitives/security`). Because `primitives/security/jwt.go` was coupled to `security.Principal`, `security.AESCipher`, and `security.ErrInvalidToken`, consumers who only needed a standalone JWT/JWS/JWKS implementation had to import the entire `rawgo-security` primitive.

`rawgo-jwt` (`primitives/jwt`, module `github.com/ericsonweah/rawgo/primitives/jwt`, package `jwt`) was engineered as a completely independent, zero-dependency Go module that satisfies RawGo's primitive-independence rule while preserving [`primitives/security/jwt.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/security/jwt.go) for backward compatibility with existing consumers.

## 2. Provenance of Concepts & Enhancements Over `primitives/security/jwt.go`

| Concept | Origin | Enhancements in `primitives/jwt` |
|---|---|---|
| Core JWS Signing & Verification | Evolved from RawGo-owned concepts in `primitives/security/jwt.go` + RFC 7515 / RFC 7518 / RFC 8037 / RFC 9864 | Added `ES512` (P-521, 132B `R \|\| S`), `RS384`, `RS512`, `PS384`, `PS512`, fully-specified `Ed25519` alongside `EdDSA`, and `crypto.Signer` (`NewSignerKey`) support. |
| Strict JSON & Base64URL Parsing | Newly implemented in [`json_strict.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/jwt/json_strict.go) | Added canonical trailing-bit Base64URL checking, `ParseLimits`, duplicate JSON key rejection (including Unicode escapes), `crit` validation (RFC 7515 §4.1.11), and embedded key (`jwk`/`jku`/`x5c`/`x5u`) rejection. |
| Key Management, PEM & JWKS | Evolved from `primitives/security/jwt.go` + RFC 7517 / RFC 7638 | Enforced RFC 7518 HMAC minimum key lengths (`32`/`48`/`64` bytes), added PEM public/private key parsing & marshaling, `NotBefore`/`ExpiresAt` key lifecycle windows, and `RemoteJWKSSource` with unknown-`kid` refresh cooldown. |
| Token Purpose Isolation & Rotation | Newly implemented in [`claims.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/jwt/claims.go) and [`http_manager.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/jwt/http_manager.go) | Added `NewAccessTokenPolicy`, `NewRefreshTokenPolicy`, distinct `UnverifiedToken[T]` (`InspectUnverified`), `RefreshReuseDetector` (token-family revocation on replay), and `MemoryRevocationList`. |

## 3. Test Vector Provenance

All interoperability test vectors in [`rfc_vectors_test.go`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/jwt/rfc_vectors_test.go) are taken directly from published IETF RFC specifications:
- **RFC 7515 Appendix A.1**: HMAC-SHA256 (`HS256`) JWS compact vector.
- **RFC 7515 Appendix A.2**: RSASSA-PKCS1-v1_5 SHA-256 (`RS256`) 2048-bit RSA vector.
- **RFC 7515 Appendix A.3**: ECDSA P-256 SHA-256 (`ES256`) JWS signature vector.
- **RFC 7515 Appendix A.4**: ECDSA P-521 SHA-512 (`ES512`) 132-byte JWS signature vector.
- **RFC 7638 Section 3.1**: 2048-bit RSA JWK SHA-256 Thumbprint vector (`NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs`).
- **RFC 8037 Appendix A.1–A.5**: Ed25519 JWK, RFC 7638 Thumbprint (`kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k`), and `EdDSA` JWS signature vector.
