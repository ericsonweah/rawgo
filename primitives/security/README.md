# `rawgo.local/primitives/security` (`rawgo-security` & `rawgo-jwt`)

Standalone, 100% zero-dependency security, cryptography, **`rawgo-jwt`** (RFC 7519 JWT / RFC 7515 JWS / RFC 7517 JWK & JWKS / RFC 7518 JWA / OAuth 2.1 Refresh Rotation), MFA/TOTP, PKCE, authentication, and RBAC/policy authorization primitive for Go.

## `rawgo-jwt` — 4 Architectural Pillars (`jwt.go`)

1. **Pillar 1 — Multi-Algorithm RFC 7515/7518 JWS Engine (`HS256`, `HS384`, `HS512`, `EdDSA`, `ES256`, `ES384`, `RS256`, `PS256`), Algorithm Whitelisting & Encrypted JWT (`JWT+AEAD`)**:
   - Full standard-library symmetric & asymmetric signing and verification (`NewHMACKey`, `NewEdDSAKey`, `NewECDSAKey`, `NewRSAKey`).
   - Hardened immunity against `"alg": "none"` and `RS256 -> HS256` key-confusion attacks (`ErrUnsupportedAlgorithm`, `AllowedAlgorithms` whitelist, and strict key-to-algorithm binding).
   - Encrypted JWT (`SealJWT[T]` / `OpenJWT[T]`) using `AES-256-GCM` (`typ: "JWT+AEAD"`, `enc: "A256GCM"`) with the JWS header bound as `AAD`.
2. **Pillar 2 — RFC 7519 `RegisteredClaims`, Compile-Time Generic `SignJWT[T]` / `VerifyJWT[T]` & Claim Validation**:
   - `RegisteredClaims` with dual-format `ClaimStrings` (`"aud"` as string or `[]string`), `ExpiresAt`, `NotBefore`, `IssuedAt`, `ID` (`jti`), `Scopes` (`scp`), `Roles`, and RFC 7800/9449 DPoP `Confirmation` (`cnf.jkt`).
   - Compile-time generic `SignJWT[T]`, `VerifyJWT[T]`, `SealJWT[T]`, `OpenJWT[T]`, and `ParseUnverifiedJWT[T]`.
3. **Pillar 3 — Multi-Key `KeyRing` (`kid`), Zero-Downtime Rotation & RFC 7517 `JWKS` (`/.well-known/jwks.json`)**:
   - `NewKeyRing`, `RotatePrimary`, `AddKey`, `RemoveKey` with `O(1)` pre-encoded header fast-path (`7,411 ns/op` for `HS256` sign+verify).
   - `ExportJWKS()`, `ImportJWKS()`, RFC 7638 `JWK.Thumbprint()`, and `JWKSHandler()` with `ETag` (`304 Not Modified`) and `Cache-Control`.
4. **Pillar 4 — Access + Refresh Token Pair Lifecycle, Reuse Detection (`FamilyID`), `jti` Revocation Store & HTTP Guard Middleware**:
   - `JWTManager.IssueTokenPair` and `RefreshTokenPair` implementing OAuth 2.1 refresh token rotation with automatic **Refresh Token Reuse Detection** (`ErrRefreshTokenReused` revoking the entire `FamilyID`).
   - `RevokeJTI`, `RevokeFamily`, `RevokeSubjectBefore`, `AuthMiddleware`, and `RequireScopesMiddleware` bridging into `PrincipalFromContext` and `Gate` RBAC.

## Core Security Capabilities (`security.go`)

- **Password Hashing**: RFC 8018 PBKDF2-HMAC-SHA256 (`PasswordHasher`).
- **Key Derivation & Authenticated Encryption**: RFC 5869 HKDF-SHA256 (`DeriveKey`), `AESCipher` & `NewAESCipherRing` (`AES-256-GCM`), and `TokenSigner` / `NewTokenSignerRing`.
- **MFA & OAuth2 PKCE**: RFC 6238 `TOTPManager` with replay protection, backup recovery codes (`GenerateRecoveryCodes`), and RFC 7636 PKCE (`GeneratePKCE`, `VerifyPKCE`).
- **CSRF, Headers, Rate Limiting & RBAC (`Gate`)**: `CSRFProtector`, `SecurityHeadersMiddleware`, `RateLimiter`, `Principal`, and `Gate`.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -run='^$' -bench=BenchmarkJWT -benchmem ./...
```
