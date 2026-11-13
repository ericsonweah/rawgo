# Changelog (`rawgo-auth`)

All notable changes to `github.com/ericsonweah/rawgo/primitives/auth` are documented in this file.

## `v0.3.0` — FIDO2 / WebAuthn Passkeys & Multi-Provider OAuth 2.0 + PKCE SSO

### Added
- **Zero-Dependency FIDO2 / WebAuthn Level 3 Passkeys (`webauthn_cbor.go`, `passkeys.go`)**:
  - Bounded RFC 8949 deterministic CBOR decoder/encoder (`MaxCBORBytes = 64 KiB`, `MaxCBORDepth = 8`, duplicate-key & unhashable-key safe `CBORMap`) and `authenticatorData` parser (`UP`, `UV`, `BE`, `BS`, `AT`, `ED`).
  - Native COSE_Key cryptographic verification across `ES256` (NIST P-256 with `crypto/ecdh` curve validation), `EdDSA` (`Ed25519`), and `RS256` (`RSA PKCS#1 v1.5`), plus `"none"` and `"packed"` (self & `x5c`) attestation verification.
  - `PasskeyStore` capability interface implemented on `MemoryStore`, `BeginPasskeyRegistration` (conditional `authenticatorAttachment="platform"` on `Promotion=true`, `excludeCredentials`, server-persisted `uv` challenge policy), `FinishPasskeyRegistration`, `BeginPasskeyLogin`, `FinishPasskeyLogin` (`AssuranceAAL2` when `UV=true`, monotonic `signCount` anti-clone detection via `ErrPasskeyClonedOrReplayed`, `ErrPasskeyUnknownCredential` -> HTTP `404` for WebAuthn Signal API), `RenamePasskey`, and `DeletePasskey`.
  - Informational `KnownAuthenticatorName(aaguid)` UX catalog (strictly display-only, never used for security enforcement).
- **Multi-Provider OAuth 2.0 + PKCE (`S256`) & Account Linking (`oauth2_sso.go`)**:
  - `OAuth2ProviderConfig`, `OAuthLinkStore` capability interface on `MemoryStore`, and built-in presets (`GitHubOAuth2Preset` with `/user/emails` primary-verified fallback, `GoogleOAuth2Preset`, `GitLabOAuth2Preset`, `MicrosoftEntraOAuth2Preset`).
  - `BeginOAuth2Flow`, `CompleteOAuth2Flow` (`mode="login"` and `mode="link"`), `ListOAuthLinks`, `UnlinkOAuthIdentity`, and last-factor lockout protection (`ErrCannotRemoveLastAuthFactor`).
  - Turnkey `MountPasskeyAndOAuthRoutes` `net/http` JSON handler mounting.

## `v0.2.0` — Production & Publication Readiness Release

### Added
- **Standalone Module (`github.com/ericsonweah/rawgo/primitives/auth`)**:
  - 100% zero-third-party-dependency authentication and authorization engine with zero `require` and zero `replace` directives in `go.mod`.
- **Identity & Account Lifecycle (`identity_store.go`)**:
  - `Account`, `Principal`, `AccountStatus` (`StatusActive`, `StatusUnverified`, `StatusLocked`, `StatusDisabled`), `AssuranceLevel` (`AssuranceAAL1`, `AssuranceAAL2`, `AssuranceAPIKey`), `AuthMethod`, and monotonic `SecurityEpoch`.
  - Storage contracts (`IdentityStore`, `ChallengeStore`, `TokenStore`, `RememberStore`, `Store`) and thread-safe `MemoryStore`.
  - `SecretCipher` (`AES-256-GCM`) for encrypting MFA TOTP seeds at rest with per-account AAD binding.
- **Password Security & Migration (`password.go`, `argon2_blake2b.go`)**:
  - RFC 9106 `Argon2id` (default 19 MiB, `t=2`, `p=1`) and RFC 8018 `PBKDF2-HMAC-SHA256/512`.
  - `PasswordPolicy` enforcing rune length, byte-length DoS cap (128 bytes), NUL-byte rejection, character classes, and common/custom denylists.
  - Bounded KDF concurrency semaphore (`MaxConcurrent`, `AcquireTimeout`, `ErrConcurrencyLimit`).
  - Constant-time `VerifyOrDummy` to defeat timing-based user enumeration.
  - Backward-compatible parsing and transparent login upgrade (`VerifyAndUpgrade`) for legacy 5-field `$pbkdf2-sha256$i=...` hashes from `primitives/security`.
- **Single-Use Challenges, Two-Phase MFA, API Keys & Remember-Me (`challenges_mfa_tokens.go`)**:
  - Purpose-bound hashed challenges (`PurposeEmailVerification`, `PurposePasswordReset`, `PurposeMagicLink`, `PurposeMFAPending`, `PurposeStepUp`, `PurposeOIDCState`) with atomic single-use `ConsumeChallenge`.
  - Two-phase RFC 6238 TOTP MFA (`BeginMFAEnrollment` -> `ConfirmMFAEnrollment`), `VerifyMFALogin` with `CompareAndSetMFAStep` anti-replay and 8 single-use recovery codes.
  - Scoped opaque API keys (`rgo_live_<id>_<secret>`) with constant-time SHA-256 digest verification, rotation, and revocation.
  - Split `rgo_rm_<selector>.<validator>` persistent login tokens with atomic rotation and theft detection (`ErrRememberTokenTheft`).
  - Dual-bucket `LoginThrottler` keyed by `(ClientIP, Account)` and `ClientIP`.
- **Workflows, HTTP Middleware, OIDC Relying Party & Authorization `Gate` (`workflows_http_authz.go`)**:
  - `Authenticator`, `SessionBridge`, `SignedCookieSessionBridge`, `ValidateReturnURL`, `AuthenticateMiddleware`, `RequireAuthMiddleware`, `RequireAAL2Middleware`, `RequireStepUpMiddleware`.
  - OAuth2/OIDC Relying Party (`BeginOIDCFlow`, `CompleteOIDCFlow`) with PKCE `S256`, `state`, `nonce`, `HS256`/`RS256` ID token validation, and safe verified-email linking.
  - `Gate` authorization supporting RBAC, wildcards, `PolicyFunc` resource ownership, API-key scope intersection, and multi-tenant isolation (`ErrTenantMismatch`).
