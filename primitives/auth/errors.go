package auth

import "errors"

// Sentinel errors returned by rawgo-auth operations. Error strings never include
// raw passwords, secret keys, session IDs, TOTP secrets, or token values.
var (
	// ErrInvalidCredentials indicates the supplied identifier or password/code did not match.
	ErrInvalidCredentials = errors.New("auth: invalid credentials")

	// ErrAccountNotFound indicates no account matched the lookup criteria.
	ErrAccountNotFound = errors.New("auth: account not found")

	// ErrAccountAlreadyExists indicates an account with the same tenant + email or username already exists.
	ErrAccountAlreadyExists = errors.New("auth: account already exists")

	// ErrAccountDisabled indicates the account has been disabled or suspended.
	ErrAccountDisabled = errors.New("auth: account is disabled or suspended")

	// ErrAccountLocked indicates the account is locked due to policy or administrative action.
	ErrAccountLocked = errors.New("auth: account is locked")

	// ErrAccountUnverified indicates the account requires email/account verification before login.
	ErrAccountUnverified = errors.New("auth: account verification required")

	// ErrMFARequired indicates primary authentication succeeded and a second factor is required.
	ErrMFARequired = errors.New("auth: multifactor authentication required")

	// ErrInvalidMFACode indicates the supplied TOTP or recovery code is invalid or replayed.
	ErrInvalidMFACode = errors.New("auth: invalid or replayed MFA code")

	// ErrMFAAlreadyEnabled indicates MFA is already active on the account.
	ErrMFAAlreadyEnabled = errors.New("auth: MFA is already enabled")

	// ErrMFANotEnabled indicates MFA is not enabled on the account.
	ErrMFANotEnabled = errors.New("auth: MFA is not enabled")

	// ErrChallengeInvalid indicates a verification, recovery, or magic-link challenge is malformed or unknown.
	ErrChallengeInvalid = errors.New("auth: invalid challenge token")

	// ErrChallengeExpired indicates a challenge token has passed its expiration time.
	ErrChallengeExpired = errors.New("auth: challenge token has expired")

	// ErrChallengeConsumed indicates a single-use challenge token has already been used.
	ErrChallengeConsumed = errors.New("auth: challenge token has already been consumed")

	// ErrTokenInvalid indicates an API key or bearer token is malformed or failed verification.
	ErrTokenInvalid = errors.New("auth: invalid authentication token")

	// ErrTokenExpired indicates an API key or bearer token has expired.
	ErrTokenExpired = errors.New("auth: authentication token has expired")

	// ErrTokenRevoked indicates an API key or bearer token has been revoked.
	ErrTokenRevoked = errors.New("auth: authentication token has been revoked")

	// ErrInsufficientScope indicates a valid token lacks a required scope.
	ErrInsufficientScope = errors.New("auth: token lacks required scope")

	// ErrRememberTokenTheft indicates a valid persistent-login selector was presented
	// with a mismatched validator, indicating likely token theft. All remember-me
	// sessions for the account are immediately purged.
	ErrRememberTokenTheft = errors.New("auth: persistent login token mismatch (possible theft detected)")

	// ErrPasswordTooShort indicates a password is shorter than the configured minimum length.
	ErrPasswordTooShort = errors.New("auth: password is shorter than minimum required length")

	// ErrPasswordTooLong indicates a password exceeds the configured maximum byte length.
	ErrPasswordTooLong = errors.New("auth: password exceeds maximum allowed byte length")

	// ErrPasswordWeak indicates a password failed complexity, NUL-byte, or denylist policy checks.
	ErrPasswordWeak = errors.New("auth: password does not meet security policy requirements")

	// ErrPasswordHashMalformed indicates a stored PHC password hash string is malformed or out of bounds.
	ErrPasswordHashMalformed = errors.New("auth: malformed or unsupported password hash")

	// ErrRateLimited indicates authentication attempts exceeded the configured rate limit.
	ErrRateLimited = errors.New("auth: too many authentication attempts; try again later")

	// ErrConcurrencyLimit indicates too many password derivations are currently in flight.
	ErrConcurrencyLimit = errors.New("auth: password verification concurrency limit reached")

	// ErrRecentAuthRequired indicates a sensitive account operation requires fresh re-authentication.
	ErrRecentAuthRequired = errors.New("auth: recent step-up authentication required")

	// ErrUnauthenticated indicates an operation requires an authenticated Principal.
	ErrUnauthenticated = errors.New("auth: authentication required")

	// ErrForbidden indicates the authenticated Principal is not permitted to perform the action.
	ErrForbidden = errors.New("auth: access forbidden")

	// ErrTenantMismatch indicates the Principal's TenantID does not match the target tenant boundary.
	ErrTenantMismatch = errors.New("auth: cross-tenant access denied")

	// ErrUnsafeRedirect indicates a return/redirect URL failed open-redirect validation.
	ErrUnsafeRedirect = errors.New("auth: unsafe or external redirect URL rejected")

	// ErrOIDCStateMismatch indicates an OAuth2/OIDC callback state parameter was invalid, expired, or replayed.
	ErrOIDCStateMismatch = errors.New("auth: OIDC state parameter mismatch or expired")

	// ErrOIDCNonceMismatch indicates an OIDC ID token nonce or claim validation failed.
	ErrOIDCNonceMismatch = errors.New("auth: OIDC ID token validation failed")

	// ErrStoreUnavailable indicates an underlying identity, challenge, or token store returned an error.
	ErrStoreUnavailable = errors.New("auth: backing store unavailable or failed")

	// ErrDeliveryFailed indicates challenge out-of-band delivery (e.g. email/SMS) failed.
	ErrDeliveryFailed = errors.New("auth: challenge delivery failed")

	// ErrPasskeyNotSupported indicates the configured Store does not implement PasskeyStore.
	ErrPasskeyNotSupported = errors.New("auth: backing store does not support passkeys")

	// ErrPasskeyUnknownCredential indicates a WebAuthn assertion referenced a credential ID that does not exist.
	ErrPasskeyUnknownCredential = errors.New("auth: unknown or deleted passkey credential")

	// ErrPasskeyInvalidAttestation indicates a WebAuthn attestation object, CBOR structure, or COSE key was malformed.
	ErrPasskeyInvalidAttestation = errors.New("auth: invalid WebAuthn attestation or CBOR payload")

	// ErrPasskeyOriginMismatch indicates WebAuthn clientDataJSON origin, type, or RP ID hash verification failed.
	ErrPasskeyOriginMismatch = errors.New("auth: WebAuthn origin or RP ID verification failed")

	// ErrPasskeyUserVerificationRequired indicates UV was required by server challenge policy but not performed.
	ErrPasskeyUserVerificationRequired = errors.New("auth: WebAuthn user verification required")

	// ErrPasskeySignatureInvalid indicates the authenticator's cryptographic signature failed verification.
	ErrPasskeySignatureInvalid = errors.New("auth: WebAuthn cryptographic signature verification failed")

	// ErrPasskeyClonedOrReplayed indicates the authenticator signature counter did not advance monotonically.
	ErrPasskeyClonedOrReplayed = errors.New("auth: passkey signature counter regression detected (possible cloned authenticator)")

	// ErrOAuthProviderNotConfigured indicates the requested OAuth2/SSO provider slug is not registered.
	ErrOAuthProviderNotConfigured = errors.New("auth: OAuth2 provider is not configured")

	// ErrOAuthExchangeFailed indicates OAuth2 authorization code exchange or profile retrieval failed.
	ErrOAuthExchangeFailed = errors.New("auth: OAuth2 authorization code or profile exchange failed")

	// ErrCannotRemoveLastAuthFactor indicates unlinking/deleting a passkey or OAuth link would leave the account with zero login factors.
	ErrCannotRemoveLastAuthFactor = errors.New("auth: cannot remove the account's sole remaining authentication factor")
)
