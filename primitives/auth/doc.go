// Package auth provides a standalone, zero-dependency authentication, account
// lifecycle, password derivation, multifactor authentication (TOTP + backup codes),
// single-use verification/recovery challenge, opaque API key, persistent remember-me,
// OpenID Connect (OIDC + PKCE) relying-party, and RBAC/policy/tenant authorization
// primitive (`rawgo-auth`) for Go applications and the RawGo ecosystem.
//
// # Architectural Independence
//
// `rawgo-auth` (`github.com/ericsonweah/rawgo/primitives/auth`) uses exclusively the Go standard
// library and self-contained RawGo-owned implementation code. It imports zero
// third-party packages, zero `golang.org/x` modules, and zero sibling RawGo
// primitives (`rawgo-session`, `rawgo-jwt`, `rawgo-hash`, `rawgo-security`,
// `rawgo-store`, `rawgo-cache`, or `github.com/ericsonweah/rawgo/mvc`).
//
// # Core Responsibilities
//
//  1. Identity & Account Lifecycle: Registration, normalized identity lookup
//     (email/username scoped by optional TenantID), account status enforcement
//     (active, pending verification, disabled, suspended, locked), password
//     change, and account recovery.
//  2. Memory-Hard Password Authentication: Pure-Go RFC 9106 Argon2id (default)
//     and RFC 8018 PBKDF2-HMAC-SHA256/SHA512 password hashing with PHC string
//     encoding, transparent rehash migration (`VerifyAndUpgrade`), timing-safe
//     non-existent user verification (`VerifyOrDummy`), optional HMAC pepper,
//     and bounded concurrency semaphores preventing CPU/RAM exhaustion.
//  3. Purpose-Bound Atomic Challenges: Expiring, SHA-256-hashed-at-rest single-use
//     challenges for email verification, password reset, passwordless magic links,
//     step-up confirmation, and pending MFA transitions.
//  4. Multifactor Authentication (MFA) & Step-Up Assurance: Two-phase TOTP
//     enrollment (`BeginMFAEnrollment` -> `ConfirmMFAEnrollment`), AES-256-GCM
//     encrypted TOTP secrets at rest, hashed one-time recovery codes, explicit
//     separation between primary-only (`AuthStageMFARequired`) and completed
//     multi-factor authentication (`AssuranceAAL2`), and step-up freshness guards.
//  5. Browser Authentication, Remember-Me & Safe Redirects: Clean `SessionBridge`
//     boundary for session rotation and multi-device logout, split
//     `selector:validator` persistent login cookies with token-theft detection,
//     and open-redirect protection (`ValidateReturnURL`).
//  6. API Keys & Service Tokens: Structured opaque tokens (`rgo_pat_<id>_<secret>`)
//     stored as HMAC-SHA256 digests with scopes, expiration, rotation, and
//     immediate revocation.
//  7. OAuth2 / OIDC Relying Party: Authorization Code flow with RFC 7636 PKCE
//     (`S256`), `state`, `nonce`, ID token signature/claim validation, and
//     verified-email account linking.
//  8. Distinct Authorization Boundary (`Gate`): Role, permission, scope,
//     resource-ownership policy, and tenant-boundary checks reusable across HTTP
//     handlers, CLI commands, and background jobs.
package auth
