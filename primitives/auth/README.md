# `rawgo-auth` (`github.com/ericsonweah/rawgo/primitives/auth`)

`rawgo-auth` is RawGo's production-grade, 100% zero-third-party-dependency authentication, account lifecycle, multifactor (TOTP + recovery codes), token/API-key, OIDC Relying Party, and authorization (`Gate`) primitive.

It is completely self-contained (`primitives/auth/go.mod` has **zero `require` and zero `replace` directives**) and operates equally well in standalone standard-library `net/http` applications and inside the composed `github.com/ericsonweah/rawgo/mvc` framework.

---

## Key Capabilities

1. **Identity & Account Lifecycle**:
   - Multi-tenant account isolation (`TenantID`, normalized email and username uniqueness per tenant).
   - Account statuses (`StatusActive`, `StatusUnverified`, `StatusLocked`, `StatusDisabled`) and monotonic `SecurityEpoch` for instant global session/remember-me invalidation on password change, reset, or MFA modification.
   - Redacted `Account` and `Principal` formatting (`String()`, `GoString()`, `MarshalJSON()`) that never leaks password hashes, TOTP seeds, or raw tokens.
2. **Memory-Hard Password Hashing & Transparent Migration**:
   - Pure-Go RFC 9106 `Argon2id` (OWASP default: `m=19456 KiB`, `t=2`, `p=1`) and RFC 8018 `PBKDF2-HMAC-SHA256/512` (via Go 1.24+ standard library `crypto/pbkdf2`).
   - Optional server-side secret `Peppers` keyring with `kid` rotation (`HMAC-SHA256` pre-hashing).
   - Bounded KDF concurrency semaphore (`MaxConcurrent`, `AcquireTimeout`, `ErrConcurrencyLimit`) protecting servers from CPU/memory exhaustion under login floods.
   - Constant-time `VerifyOrDummy` to defeat timing-based account enumeration when an email/username does not exist.
   - Transparent upgrade (`VerifyAndUpgrade`) from legacy 5-field `$pbkdf2-sha256$i=...` hashes (`primitives/security`) or older parameters to current `Argon2id` parameters on login.
3. **Single-Use Atomic Challenges**:
   - Purpose-bound challenges (`PurposeEmailVerification`, `PurposePasswordReset`, `PurposeMagicLink`, `PurposeMFAPending`, `PurposeStepUp`, `PurposeOIDCState`).
   - 256-bit CSPRNG tokens stored only as SHA-256 digests (`TokenHash`) and consumed atomically via `ChallengeStore.ConsumeChallenge` (`ErrChallengeConsumed`, `ErrChallengeExpired`, `ErrChallengeInvalid`).
4. **Two-Phase MFA (RFC 6238 TOTP + Recovery Codes) & Step-Up Assurance**:
   - `BeginMFAEnrollment` stores an AES-256-GCM encrypted pending secret (`MFAPendingCiphertext`) without activating MFA until `ConfirmMFAEnrollment` verifies a valid TOTP code.
   - `AuthenticatePassword` returns `StageMFARequired` with a nil `Principal` and a short-lived single-use `MFAPendingTicket` so pre-MFA state never grants authenticated access.
   - `VerifyMFALogin` enforces monotonic TOTP step tracking (`CompareAndSetMFAStep`) to prevent replay within the same 30-second window, or atomically consumes one of 8 single-use recovery codes, yielding an `AssuranceAAL2` `Principal`.
   - `StepUpWithPassword` / `StepUpWithMFA` and `RequireStepUpMiddleware` protect sensitive operations (`DisableMFA`, `ReplaceMFA`).
5. **Scoped Opaque API Keys & Split Selector/Validator Remember-Me Tokens**:
   - `IssueAPIKey`, `VerifyAPIKey`, `RotateAPIKey`, `RevokeAPIKey` (`rgo_live_<id>_<secret>` with SHA-256 hashed secrets and scope enforcement).
   - `IssueRememberToken` and `AuthenticateRememberToken` (`rgo_rm_<selector>.<validator>`) with atomic validator rotation on every use and automatic theft detection (`ErrRememberTokenTheft` purging all persistent sessions for the victim account if a stale validator is replayed).
6. **Dual-Bucket Anti-Lockout Login Throttler**:
   - Keyed independently by `(ClientIP, Account)` and by `ClientIP` so an attacker from IP A cannot lock out a legitimate user logging in from IP B.
7. **Browser `SessionBridge`, Open-Redirect Guard & OAuth2/OIDC Relying Party**:
   - `SessionBridge` interface with built-in standalone `SignedCookieSessionBridge` (automatic session ID regeneration on login/elevation) and `mvc.MVCSessionBridge` (`rawgo-session` integration).
   - `ValidateReturnURL` blocks open redirects (`//evil.com`, `\`, `javascript:`, unapproved external hosts).
   - `BeginOIDCFlow` and `CompleteOIDCFlow` with PKCE (`S256`), single-use `state`, `nonce`, `HS256`/`RS256` ID token verification, and safe verified-email linking (`AllowVerifiedEmailAutoLink`).
8. **Authorization `Gate`**:
   - Role-to-permission grants (including wildcard `*` and prefix `logs.*`), resource ownership policies (`PolicyFunc`), API-key scope intersection, and strict multi-tenant boundary checks (`ErrTenantMismatch`).
9. **FIDO2 / WebAuthn Level 3 Passkeys & Multi-Provider OAuth 2.0 + PKCE SSO (`v0.3.0`)**:
   - Bounded RFC 8949 CBOR & COSE (`ES256`, `EdDSA`, `RS256`) registration/assertion verification (`BeginPasskeyRegistration`, `FinishPasskeyRegistration`, `BeginPasskeyLogin`, `FinishPasskeyLogin`) with monotonic `signCount` clone detection, server-persisted UV policy, Signal API `accepted_credential_ids` / HTTP `404` `unknown_credential_id` responses, and `KnownAuthenticatorName` UX labels.
   - Multi-provider OAuth 2.0 + PKCE `S256` SSO & authenticated account linking (`GitHubOAuth2Preset`, `GoogleOAuth2Preset`, `GitLabOAuth2Preset`, `MicrosoftEntraOAuth2Preset`, `BeginOAuth2Flow`, `CompleteOAuth2Flow`, `UnlinkOAuthIdentity`) with `ErrCannotRemoveLastAuthFactor` lockout protection.

---

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
)

func main() {
	ctx := context.Background()

	authn, err := auth.NewAuthenticator(auth.Config{
		Store:         auth.NewMemoryStore(),
		Hasher:        auth.DefaultPasswordHasher(),
		EncryptionKey: []byte("32-byte-server-master-secret-key"),
	})
	if err != nil {
		panic(err)
	}

	// 1. Register an account
	reg, err := authn.Register(ctx, auth.RegisterInput{
		TenantID:   "acme",
		Email:      "alice@acme.example",
		Password:   "CorrectHorseBatteryStaple!99",
		Roles:      []string{"admin"},
		AutoVerify: true,
	})
	if err != nil {
		panic(err)
	}

	// 2. Authenticate with password
	loginRes, err := authn.AuthenticatePassword(ctx, auth.LoginInput{
		TenantID:   "acme",
		Identifier: "alice@acme.example",
		Password:   "CorrectHorseBatteryStaple!99",
		ClientIP:   "192.0.2.10",
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("Authenticated: %s (Assurance: %s)\n", loginRes.Principal.Email, loginRes.Principal.Assurance)

	// 3. Issue and verify a scoped API key
	key, err := authn.IssueAPIKey(ctx, reg.Account.ID, "ci-runner", []string{"Builds:read"}, 24*time.Hour)
	if err != nil {
		panic(err)
	}
	p, _, err := authn.VerifyAPIKey(ctx, key.RawKey, "Builds:read")
	if err != nil {
		panic(err)
	}
	fmt.Printf("API Key verified for account %s\n", p.AccountID)
}
```

---

## MVC Composition (`github.com/ericsonweah/rawgo/mvc`)

Inside `github.com/ericsonweah/rawgo/mvc`, `app.Auth`, `app.AuthGate`, and `app.AuthBridge` (`MVCSessionBridge` backed by `rawgo-session`) are pre-configured and wired into `app.Events` and `app.Metrics`:

```go
app.Router.Use(app.AuthMiddleware(true, "/login"))

app.Router.Post("/login", func(w http.ResponseWriter, r *http.Request) {
	res, err := app.LoginWithPassword(w, r, auth.LoginInput{
		Identifier: r.FormValue("email"),
		Password:   r.FormValue("password"),
	})
	// Automatically regenerates rawgo-session ID and binds Principal on success
	_ = res
	_ = err
})
```

---

## Isolated Verification Commands

```bash
cd primitives/auth
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem ./...
```
