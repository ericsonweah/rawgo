# Changelog — `rawgo-jwt` (`github.com/ericsonweah/rawgo/primitives/jwt`)

## [v0.1.0] — 2026-11-03

### Added
- Standalone zero-dependency Go module `github.com/ericsonweah/rawgo/primitives/jwt` (package `jwt`).
- Support for 14 JWS algorithms (`HS256`, `HS384`, `HS512`, `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`, `ES256`, `ES384`, `ES512`, `Ed25519`, `EdDSA`) and `crypto.Signer` (`NewSignerKey`).
- Strict compact JWS parser (`ParseLimits`, canonical trailing-bit Base64URL decoder, and zero-allocation byte-level duplicate-key-rejecting JSON scanner).
- RFC 7519 `RegisteredClaims`, `NumericDate`, `ClaimStrings`, RFC 7800 `Confirmation` (`cnf.jkt`), `NewAccessTokenPolicy`, `NewRefreshTokenPolicy`, and distinct `UnverifiedToken[T]` (`InspectUnverified`).
- RFC 7517 `JWK` / `JWKS`, RFC 7638 SHA-256 `Thumbprint`, PEM public/private key parsers and encoders, `KeyRing` rotation/retirement, and rate-limited `RemoteJWKSSource`.
- `Manager` with `IssueTokenPair`, `RotateTokenPair`, `RefreshReuseDetector`, `MemoryRevocationList`, `BearerMiddleware`, and `RequireScopes`.


## [v0.2.0] — 2026-11-16

### Added
- `ComputeRFC7638Thumbprint` & `ComputeX509CertThumbprintS256` (`jwks_thumbprint_rotation_and_pop.go`): RFC 7638 JWK and RFC 8705 X.509 SHA-256 thumbprints (`3.10 µs/op`).
- `RotatingKeySet`: 4-state zero-downtime key rotation (`Staged` -> `Active` -> `VerifyGrace` -> `Revoked`) implementing `KeySource` and `PublicJWKS()`.
- `IssuePoPBoundToken`, `CreatePoPProof`, `VerifyPoPBoundToken`, and `PoPReplayGuard`: sender-constrained `cnf.jkt` (RFC 9449 DPoP) and `cnf.x5t#S256` (RFC 8705 mTLS) Proof-of-Possession binding.
