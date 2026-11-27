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

	// ErrPKCERequired indicates an OAuth 2.0 authorization request omitted code_challenge (RFC 9700 §2.1.1).
	ErrPKCERequired = errors.New("auth: OAuth2 PKCE code_challenge is required")

	// ErrPKCEPlainForbidden indicates code_challenge_method was not "S256" (RFC 9700 §2.1.1).
	ErrPKCEPlainForbidden = errors.New("auth: OAuth2 PKCE code_challenge_method must be S256")

	// ErrPKCEVerificationFailed indicates the token request's code_verifier failed S256 verification.
	ErrPKCEVerificationFailed = errors.New("auth: OAuth2 PKCE code_verifier verification failed")

	// ErrInvalidRedirectURI indicates an OAuth 2.0 redirect_uri is malformed, insecure, or unregistered.
	ErrInvalidRedirectURI = errors.New("auth: invalid or unregistered OAuth2 redirect_uri")

	// ErrInvalidClient indicates OAuth 2.0 client identification or secret authentication failed.
	ErrInvalidClient = errors.New("auth: invalid OAuth2 client credentials")

	// ErrUnauthorizedClient indicates an OAuth 2.0 client is not authorized to use the requested grant or operation.
	ErrUnauthorizedClient = errors.New("auth: OAuth2 client is not authorized for this operation")

	// ErrInvalidGrant indicates an authorization code or refresh token is invalid, expired, mismatched, or revoked.
	ErrInvalidGrant = errors.New("auth: invalid, expired, or revoked OAuth2 grant")

	// ErrAuthorizationCodeReplay indicates a single-use authorization code was presented more than once (RFC 9700 §4.1.3).
	// Unwraps to ErrInvalidGrant.
	ErrAuthorizationCodeReplay error = &wrappedSentinelError{
		msg:   "auth: OAuth2 authorization code replay detected; token family revoked",
		cause: ErrInvalidGrant,
	}

	// ErrRefreshTokenReplay indicates a rotated refresh token was replayed (RFC 9700 §4.14.2).
	// Unwraps to ErrInvalidGrant.
	ErrRefreshTokenReplay error = &wrappedSentinelError{
		msg:   "auth: OAuth2 refresh token replay detected; token family revoked",
		cause: ErrInvalidGrant,
	}

	// ErrInvalidScope indicates one or more requested OAuth 2.0 scopes are unknown, disallowed, or exceed the original grant.
	ErrInvalidScope = errors.New("auth: invalid or disallowed OAuth2 scope")

	// ErrUnsupportedGrantType indicates the requested OAuth 2.0 grant_type is not supported.
	ErrUnsupportedGrantType = errors.New("auth: unsupported OAuth2 grant_type")

	// ErrInvalidToken indicates an OAuth 2.0 or bearer access token is malformed, expired, revoked, or failed verification.
	// Unwraps to ErrTokenInvalid for compatibility across token verifiers.
	ErrInvalidToken error = &wrappedSentinelError{
		msg:   "auth: invalid OAuth2 access token",
		cause: ErrTokenInvalid,
	}

	// ErrInvalidIssuer indicates an access token's iss claim did not match the required issuer.
	ErrInvalidIssuer = errors.New("auth: OAuth2 access token issuer mismatch")

	// ErrInvalidAudience indicates an access token's aud claim did not contain the required audience.
	ErrInvalidAudience = errors.New("auth: OAuth2 access token audience mismatch")

	// ErrCSRFInvalid indicates a stateful cookie-authenticated unsafe request failed CSRF verification.
	ErrCSRFInvalid = errors.New("auth: missing or invalid CSRF token")

	// ErrCrossOriginStatefulRequest indicates a stateful cookie-authenticated request originated from an untrusted origin.
	ErrCrossOriginStatefulRequest = errors.New("auth: cross-origin stateful request forbidden")

	// ErrInvalidDPoPProof indicates an RFC 9449 DPoP proof JWT is malformed, untrusted, expired, mismatched, or replayed.
	ErrInvalidDPoPProof = errors.New("auth: invalid, expired, or replayed DPoP proof")

	// ErrDPoPRequired indicates a DPoP proof or DPoP authorization scheme is required for this client or token.
	// Unwraps to ErrInvalidDPoPProof.
	ErrDPoPRequired error = &wrappedSentinelError{
		msg:   "auth: DPoP proof is required",
		cause: ErrInvalidDPoPProof,
	}

	// ErrDPoPNonceRequired indicates the server requires a fresh server-issued DPoP-Nonce in the DPoP proof (RFC 9449 §8/§9).
	ErrDPoPNonceRequired = errors.New("auth: fresh DPoP-Nonce required")

	// ErrInvalidRequestURI indicates an RFC 9126 PAR request_uri is malformed, unknown, expired, already consumed, or mismatched.
	ErrInvalidRequestURI = errors.New("auth: invalid, expired, or consumed OAuth2 PAR request_uri")

	// ErrPARRequired indicates the OAuth 2.0 client requires Pushed Authorization Requests (RFC 9126).
	ErrPARRequired = errors.New("auth: pushed authorization request (PAR) is required for this client")

	// ErrAuthorizationPending indicates an RFC 8628 device authorization request is still awaiting user approval.
	ErrAuthorizationPending = errors.New("auth: device authorization is pending user action")

	// ErrSlowDown indicates an RFC 8628 device client polled faster than the required interval (interval increased by +5s).
	ErrSlowDown = errors.New("auth: device polling too frequent; slow down")

	// ErrAccessDenied indicates the resource owner denied the authorization request (RFC 8628 §3.5 / RFC 6749).
	ErrAccessDenied = errors.New("auth: authorization request was denied by the resource owner")

	// ErrDeviceCodeExpired indicates an RFC 8628 device_code has passed its expiration time ("expired_token").
	ErrDeviceCodeExpired = errors.New("auth: device_code has expired")

	// ErrInvalidClientMetadata indicates an RFC 7591 Dynamic Client Registration payload contained invalid metadata.
	ErrInvalidClientMetadata = errors.New("auth: invalid OAuth2 dynamic client registration metadata")

	// ErrDynamicRegistrationDisabled indicates RFC 7591 Dynamic Client Registration is not enabled on OAuth2Server.
	ErrDynamicRegistrationDisabled = errors.New("auth: OAuth2 dynamic client registration is disabled")

	// ErrMTLSRequired indicates a mutual-TLS client certificate is required but was not presented.
	ErrMTLSRequired = errors.New("auth: mutual-TLS client certificate is required")

	// ErrInvalidClientCertificate indicates a client X.509 certificate is malformed, expired, untrusted, or mismatched.
	ErrInvalidClientCertificate = errors.New("auth: invalid, untrusted, or mismatched client certificate")

	// ErrCertificateThumbprintMismatch indicates the caller's TLS client certificate thumbprint did not match cnf["x5t#S256"].
	// Unwraps to ErrInvalidToken.
	ErrCertificateThumbprintMismatch error = &wrappedSentinelError{
		msg:   "auth: client certificate thumbprint does not match token cnf.x5t#S256",
		cause: ErrInvalidToken,
	}

	// ErrUnknownUserID indicates an OpenID CIBA user hint could not resolve an eligible active Account ("unknown_user_id").
	ErrUnknownUserID = errors.New("auth: CIBA user hint did not resolve an active account")

	// ErrExpiredLoginHintToken indicates an OpenID CIBA login_hint_token has expired ("expired_login_hint_token").
	ErrExpiredLoginHintToken = errors.New("auth: CIBA login_hint_token has expired")

	// ErrMissingUserCode indicates a CIBA request omitted user_code when required by client policy ("missing_user_code").
	ErrMissingUserCode = errors.New("auth: CIBA user_code is required for this client")

	// ErrInvalidUserCode indicates a CIBA request supplied an invalid or mismatched user_code ("invalid_user_code").
	ErrInvalidUserCode = errors.New("auth: invalid CIBA user_code")

	// ErrInvalidBindingMessage indicates a CIBA binding_message exceeded bounds or contained control characters ("invalid_binding_message").
	ErrInvalidBindingMessage = errors.New("auth: invalid CIBA binding_message")

	// ErrBackchannelAuthExpired indicates an OpenID CIBA auth_req_id has passed its expiration time ("expired_token").
	ErrBackchannelAuthExpired = errors.New("auth: CIBA auth_req_id has expired")

	// ErrInvalidBackchannelRequest indicates an OpenID CIBA request had missing, conflicting, or malformed parameters ("invalid_request").
	ErrInvalidBackchannelRequest = errors.New("auth: invalid CIBA backchannel authentication request")

	// ErrInvalidRequestObject indicates an RFC 9101 JAR request JWT is malformed, unsigned, expired, replayed, or failed verification ("invalid_request_object").
	ErrInvalidRequestObject = errors.New("auth: invalid, expired, or untrusted OAuth2 request object")

	// ErrRequestNotSupported indicates the OAuth 2.0 server does not support the RFC 9101 request parameter ("request_not_supported").
	ErrRequestNotSupported = errors.New("auth: OAuth2 request parameter is not supported")

	// ErrInvalidAuthorizationDetails indicates an RFC 9396 authorization_details parameter is malformed, disallowed, or exceeds the consented grant ("invalid_authorization_details").
	ErrInvalidAuthorizationDetails = errors.New("auth: invalid, unknown, or escalated OAuth2 authorization_details")

	// ErrInvalidJWE indicates an RFC 9101 / RFC 7516 JWE encrypted request object is malformed, untrusted, or failed authenticated decryption.
	// Unwraps to ErrInvalidRequestObject.
	ErrInvalidJWE error = &wrappedSentinelError{
		msg:   "auth: invalid, unsupported, or tampered JWE encrypted request object",
		cause: ErrInvalidRequestObject,
	}

	// ErrInvalidSDJWT indicates an RFC 9901 Selective-Disclosure JWT or disclosure is malformed, expired, duplicated, unreferenced, or failed signature verification.
	ErrInvalidSDJWT = errors.New("auth: invalid, expired, or tampered SD-JWT")

	// ErrInvalidKeyBinding indicates an RFC 9901 Key-Binding JWT (kb+jwt) is missing, expired, mismatched, or failed holder proof verification.
	// Unwraps to ErrInvalidSDJWT.
	ErrInvalidKeyBinding error = &wrappedSentinelError{
		msg:   "auth: missing, expired, or invalid SD-JWT key-binding proof (kb+jwt)",
		cause: ErrInvalidSDJWT,
	}

	// ErrInvalidCredentialRequest indicates an OpenID4VCI credential issuance request is malformed or unsupported ("invalid_credential_request").
	ErrInvalidCredentialRequest = errors.New("auth: invalid OpenID4VCI credential request")

	// ErrInvalidCredentialProof indicates an OpenID4VCI proof JWT failed signature, typ, aud, or JWK verification ("invalid_proof").
	ErrInvalidCredentialProof = errors.New("auth: invalid OpenID4VCI key proof")

	// ErrInvalidCredentialNonce indicates an OpenID4VCI c_nonce is missing, expired, or replayed ("invalid_nonce").
	ErrInvalidCredentialNonce = errors.New("auth: invalid, expired, or replayed OpenID4VCI c_nonce")

	// ErrWebAuthnPRFInvalid indicates WebAuthn Level 3 PRF extension inputs or outputs are malformed or out of bounds.
	ErrWebAuthnPRFInvalid = errors.New("auth: invalid WebAuthn PRF extension input or output")

	// ErrWebAuthnAttestationInvalid indicates a WebAuthn attestation statement, X.509 chain, leaf constraints,
	// OID 1.3.6.1.4.1.45724.1.1.4 AAGUID extension, format policy, or AAGUID allowlist check failed.
	// Unwraps to ErrPasskeyInvalidAttestation.
	ErrWebAuthnAttestationInvalid error = &wrappedSentinelError{
		msg:   "auth: WebAuthn attestation verification failed",
		cause: ErrPasskeyInvalidAttestation,
	}

	// ErrInvalidDCQLQuery indicates an OpenID4VP DCQL query structure is empty, malformed, or contains invalid paths/sets.
	ErrInvalidDCQLQuery = errors.New("auth: invalid OpenID4VP DCQL query")

	// ErrDCQLNotSatisfied indicates presented credentials failed to satisfy required DCQL credential/claim constraints.
	ErrDCQLNotSatisfied = errors.New("auth: OpenID4VP DCQL query requirements not satisfied")

	// ErrInvalidVPRequest indicates an OpenID4VP authorization request or response ceremony parameter is malformed or mismatched.
	ErrInvalidVPRequest = errors.New("auth: invalid OpenID4VP verification request or response")

	// ErrInvalidVPToken indicates an OpenID4VP vp_token payload is missing, malformed, or failed credential verification.
	// Unwraps to ErrInvalidVPRequest.
	ErrInvalidVPToken error = &wrappedSentinelError{
		msg:   "auth: invalid or unverifiable OpenID4VP vp_token",
		cause: ErrInvalidVPRequest,
	}

	// ErrVPSessionExpired indicates a stateful OpenID4VP verification session has expired.
	// Unwraps to ErrInvalidVPRequest.
	ErrVPSessionExpired error = &wrappedSentinelError{
		msg:   "auth: OpenID4VP verification session has expired",
		cause: ErrInvalidVPRequest,
	}

	// ErrVPSessionReplayed indicates a single-use OpenID4VP verification session has already been consumed.
	// Unwraps to ErrInvalidVPRequest.
	ErrVPSessionReplayed error = &wrappedSentinelError{
		msg:   "auth: OpenID4VP verification session has already been consumed",
		cause: ErrInvalidVPRequest,
	}

	// ErrInvalidContentDigest indicates an RFC 9530 Content-Digest header is missing, malformed, or mismatched against the HTTP body.
	ErrInvalidContentDigest = errors.New("auth: missing, malformed, or mismatched RFC 9530 Content-Digest")

	// ErrInvalidHTTPSignature indicates an RFC 9421 HTTP Message Signature or Signature-Input header failed parsing or cryptographic verification.
	ErrInvalidHTTPSignature = errors.New("auth: invalid RFC 9421 HTTP message signature")

	// ErrHTTPSignatureExpired indicates an RFC 9421 HTTP Message Signature is outside the allowed created/expires window.
	// Unwraps to ErrInvalidHTTPSignature.
	ErrHTTPSignatureExpired error = &wrappedSentinelError{
		msg:   "auth: RFC 9421 HTTP message signature expired or outside allowed clock skew",
		cause: ErrInvalidHTTPSignature,
	}

	// ErrHTTPSignatureReplayed indicates an RFC 9421 HTTP Message Signature nonce was replayed.
	// Unwraps to ErrInvalidHTTPSignature.
	ErrHTTPSignatureReplayed error = &wrappedSentinelError{
		msg:   "auth: replayed RFC 9421 HTTP message signature nonce",
		cause: ErrInvalidHTTPSignature,
	}

	// ErrHTTPSignatureMissingComponent indicates a required RFC 9421 covered component was omitted or missing from the HTTP message.
	// Unwraps to ErrInvalidHTTPSignature.
	ErrHTTPSignatureMissingComponent error = &wrappedSentinelError{
		msg:   "auth: RFC 9421 signature omitted or failed to resolve a required component",
		cause: ErrInvalidHTTPSignature,
	}

	// ErrInvalidMDOC indicates an ISO/IEC 18013-5 mso_mdoc document or DeviceResponse is malformed, expired,
	// untrusted, tampered, or failed COSE_Sign1 issuer/device signature verification.
	ErrInvalidMDOC = errors.New("auth: invalid, expired, or tampered ISO/IEC 18013-5 mdoc credential")

	// ErrInvalidStatusList indicates an IETF OAuth Status List (statuslist+jwt) token or compressed bitstring
	// is malformed, expired, out of bounds, or failed verification.
	ErrInvalidStatusList = errors.New("auth: invalid or expired OAuth status list")

	// ErrCredentialRevoked indicates a credential's status list entry has status INVALID (1).
	ErrCredentialRevoked = errors.New("auth: credential has been revoked")

	// ErrCredentialSuspended indicates a credential's status list entry has status SUSPENDED (2).
	ErrCredentialSuspended = errors.New("auth: credential is suspended")

	// ErrInsufficientUserAuthentication indicates an access token failed RFC 9470 step-up ACR or max_age policy checks.
	ErrInsufficientUserAuthentication = errors.New("auth: insufficient user authentication level or freshness")

	// ErrUnmetAuthenticationRequirements indicates an authorization request's acr_values or max_age requirements
	// were not satisfied by the authenticated session ("unmet_authentication_requirements", RFC 9470 §5).
	ErrUnmetAuthenticationRequirements = errors.New("auth: unmet authentication requirements")

	// ErrInvalidCredentialOffer indicates an OpenID4VCI 1.0 credential offer or pre-authorized code configuration is malformed or invalid.
	ErrInvalidCredentialOffer = errors.New("auth: invalid OpenID4VCI credential offer")

	// ErrIssuancePending indicates an OpenID4VCI 1.0 deferred credential issuance is still pending ("issuance_pending").
	ErrIssuancePending = errors.New("auth: OpenID4VCI credential issuance is pending")

	// ErrInvalidTransactionID indicates an OpenID4VCI 1.0 deferred credential transaction_id is unknown, expired, or unauthorized ("invalid_transaction_id").
	ErrInvalidTransactionID = errors.New("auth: invalid or expired OpenID4VCI transaction_id")

	// ErrInvalidTarget indicates an RFC 8693 Token Exchange target audience or resource URI is unknown, disallowed, or mismatched ("invalid_target").
	ErrInvalidTarget = errors.New("auth: invalid or disallowed OAuth2 target audience or resource")

	// ErrInvalidSecurityEventToken indicates an RFC 8417 Security Event Token (secevent+jwt) is malformed, unsigned, expired, replayed, or failed verification.
	ErrInvalidSecurityEventToken = errors.New("auth: invalid or unverifiable RFC 8417 security event token")

	// ErrCAEPSessionRevoked indicates Continuous Access Evaluation (OpenID CAEP 1.0) immediately terminated an otherwise unexpired token.
	// Unwraps to ErrInvalidToken.
	ErrCAEPSessionRevoked error = &wrappedSentinelError{
		msg:   "auth: caep_session_revoked: session, credential, or device compliance invalidated by CAEP security event",
		cause: ErrInvalidToken,
	}

	// ErrInvalidGNAPRequest indicates an RFC 9635 GNAP grant, continuation, rotation, or introspection request is malformed or invalid.
	ErrInvalidGNAPRequest = errors.New("auth: invalid RFC 9635 GNAP request")

	// ErrGNAPKeyProofInvalid indicates a GNAP client instance key proof (httpsig or detached JWS) is missing, invalid, expired, replayed, or key-mismatched.
	ErrGNAPKeyProofInvalid = errors.New("auth: invalid, replayed, or unbound RFC 9635 GNAP client key proof")

	// ErrGNAPContinuationConsumed indicates a single-use GNAP continuation access token was replayed after consumption, revoking the grant.
	// Unwraps to ErrInvalidToken.
	ErrGNAPContinuationConsumed error = &wrappedSentinelError{
		msg:   "auth: GNAP single-use continuation access token already consumed; grant transaction revoked",
		cause: ErrInvalidToken,
	}

	// ErrGNAPInteractHashMismatch indicates an RFC 9635 §4.2 interaction finish hash or interact_ref failed verification.
	ErrGNAPInteractHashMismatch = errors.New("auth: RFC 9635 §4.2 GNAP interaction hash or interact_ref mismatch")

	// ErrGNAPTransactionDenied indicates a GNAP grant transaction was denied, expired, or revoked.
	ErrGNAPTransactionDenied = errors.New("auth: GNAP grant transaction denied, expired, or revoked")

	// ErrInvalidPQHybridKey indicates an X25519MLKEM768 hybrid post-quantum public or private key is nil, truncated, or malformed.
	ErrInvalidPQHybridKey = errors.New("auth: invalid X25519MLKEM768 hybrid post-quantum key")

	// ErrInvalidPQHybridEnvelope indicates an X25519MLKEM768 hybrid post-quantum envelope or confidential token failed decapsulation or AES-256-GCM authentication.
	ErrInvalidPQHybridEnvelope = errors.New("auth: invalid, tampered, or undecryptable X25519MLKEM768 hybrid post-quantum envelope")

	// ErrSCIMNotFound indicates a requested RFC 7643/7644 SCIM 2.0 User, Group, Schema, or ResourceType does not exist.
	ErrSCIMNotFound = errors.New("auth: SCIM resource not found")

	// ErrSCIMUniqueness indicates a SCIM User or Group violates a uniqueness constraint (e.g., duplicate userName or displayName).
	ErrSCIMUniqueness = errors.New("auth: SCIM resource violates uniqueness constraint")

	// ErrSCIMInvalidFilter indicates an RFC 7644 §3.4.2.2 SCIM filter expression failed lexical or syntactic validation.
	ErrSCIMInvalidFilter = errors.New("auth: invalid RFC 7644 SCIM filter expression")

	// ErrSCIMInvalidPatch indicates an RFC 7644 §3.5.2 SCIM PatchOp payload or operation is malformed or has no target.
	ErrSCIMInvalidPatch = errors.New("auth: invalid RFC 7644 SCIM PatchOp request")

	// ErrSCIMInvalidSyntax indicates a SCIM request body or schema list is syntactically invalid.
	ErrSCIMInvalidSyntax = errors.New("auth: invalid RFC 7643/7644 SCIM payload syntax")

	// ErrSCIMInvalidPath indicates a SCIM PatchOp or filter attribute path is malformed or unsupported.
	ErrSCIMInvalidPath = errors.New("auth: invalid or unsupported RFC 7644 SCIM attribute path")

	// ErrSCIMMutability indicates an attempt to modify a readOnly or immutable SCIM attribute (e.g., id or meta).
	ErrSCIMMutability = errors.New("auth: attempted modification of readOnly or immutable SCIM attribute")

	// ErrSCIMPreconditionFailed indicates an HTTP If-Match weak/strong ETag optimistic concurrency check failed (412 Precondition Failed).
	ErrSCIMPreconditionFailed = errors.New("auth: SCIM If-Match ETag precondition failed")

	// ErrSCIMTooMany indicates a SCIM BulkRequest exceeded maxOperations or maxPayloadSize.
	ErrSCIMTooMany = errors.New("auth: SCIM bulk request exceeded configured limits")

	// ErrSSFStreamNotFound indicates a requested OpenID Shared Signals Framework (SSF) stream does not exist.
	ErrSSFStreamNotFound = errors.New("auth: SSF stream not found")

	// ErrSSFDeliveryFailed indicates an OpenID SSF RFC 8935 Push or RFC 8936 Poll delivery failed.
	ErrSSFDeliveryFailed = errors.New("auth: SSF event delivery failed")

	// ErrInvalidCompositePQKey indicates an MLDSA65-Ed25519 composite post-quantum key or JWK is nil, truncated, or malformed.
	ErrInvalidCompositePQKey = errors.New("auth: invalid MLDSA65-Ed25519 composite post-quantum key")

	// ErrInvalidCompositePQSignature indicates an MLDSA65-Ed25519 composite JWT/JWS signature failed verification
	// in either its FIPS 204 ML-DSA-65 post-quantum half or its classical Ed25519 half.
	// Unwraps to ErrInvalidToken.
	ErrInvalidCompositePQSignature error = &wrappedSentinelError{
		msg:   "auth: invalid or incomplete MLDSA65-Ed25519 composite post-quantum signature",
		cause: ErrInvalidToken,
	}

	// ErrInvalidHPKEKey indicates an RFC 9180 HPKE public or private key is nil, unsupported, or malformed.
	ErrInvalidHPKEKey = errors.New("auth: invalid RFC 9180 HPKE key")

	// ErrInvalidHPKEEnvelope indicates an RFC 9180 HPKE token/assertion envelope is malformed, tampered, or failed AAD/AEAD decryption.
	ErrInvalidHPKEEnvelope = errors.New("auth: invalid, tampered, or undecryptable RFC 9180 HPKE token envelope")

	// ErrPRFVaultEnvelopeInvalid indicates a WebAuthn Level 3 PRF vault DEK envelope failed commitment, AAD, epoch, or AES-256-GCM verification.
	// Unwraps to ErrWebAuthnPRFInvalid.
	ErrPRFVaultEnvelopeInvalid error = &wrappedSentinelError{
		msg:   "auth: WebAuthn PRF vault envelope commitment, metadata, or AES-256-GCM verification failed",
		cause: ErrWebAuthnPRFInvalid,
	}

	// ErrRARTransactionBindingMismatch indicates an RFC 9396 RAR + RFC 9449 PQ-DPoP transaction digest binding failed or was tampered.
	// Unwraps to ErrInvalidDPoPProof.
	ErrRARTransactionBindingMismatch error = &wrappedSentinelError{
		msg:   "auth: RFC 9396 RAR + PQ-DPoP cryptographic transaction binding mismatch",
		cause: ErrInvalidDPoPProof,
	}

	// ErrInvalidSelectiveMerkleCredential indicates a signed MLDSA65-Ed25519 salted Merkle-tree credential is malformed, expired, or failed signature verification.
	ErrInvalidSelectiveMerkleCredential = errors.New("auth: invalid, expired, or tampered selective-disclosure Merkle credential")

	// ErrInvalidSelectiveMerklePresentation indicates a selective-disclosure Merkle presentation failed root inclusion, salt, or holder key-binding verification.
	// Unwraps to ErrInvalidSelectiveMerkleCredential.
	ErrInvalidSelectiveMerklePresentation error = &wrappedSentinelError{
		msg:   "auth: invalid, incomplete, or tampered selective-disclosure Merkle presentation",
		cause: ErrInvalidSelectiveMerkleCredential,
	}

	// ErrInvalidVOPRFPoint indicates a compressed NIST P-256 VOPRF group element is malformed, off-curve, or the point at infinity.
	ErrInvalidVOPRFPoint = errors.New("auth: invalid, off-curve, or identity P-256 VOPRF group element")

	// ErrInvalidVOPRFScalar indicates a NIST P-256 VOPRF scalar is out of [1, n-1] range or malformed.
	ErrInvalidVOPRFScalar = errors.New("auth: invalid or zero P-256 VOPRF scalar")

	// ErrInvalidVOPRFProof indicates an RFC 9497 Chaum-Pedersen DLEQ VOPRF proof failed verification.
	ErrInvalidVOPRFProof = errors.New("auth: RFC 9497 Chaum-Pedersen DLEQ VOPRF proof verification failed")

	// ErrInvalidPrivacyPassToken indicates an RFC 9577/9578 Privacy Pass anonymous token is malformed, unbound, or failed VOPRF verification.
	// Unwraps to ErrInvalidToken.
	ErrInvalidPrivacyPassToken error = &wrappedSentinelError{
		msg:   "auth: invalid, malformed, or unverifiable Privacy Pass anonymous token",
		cause: ErrInvalidToken,
	}

	// ErrPrivacyPassDoubleSpend indicates an RFC 9577/9578 Privacy Pass anonymous rate-limit token was already redeemed (double-spend strike).
	// Unwraps to ErrInvalidPrivacyPassToken.
	ErrPrivacyPassDoubleSpend error = &wrappedSentinelError{
		msg:   "auth: Privacy Pass anonymous rate-limit token already redeemed (double-spend strike)",
		cause: ErrInvalidPrivacyPassToken,
	}

	// ErrDBSCRegistrationInvalid indicates a W3C Device-Bound Session Credentials (DBSC) Sec-Session-Registration ceremony or key proof failed.
	ErrDBSCRegistrationInvalid = errors.New("auth: invalid W3C DBSC Sec-Session-Registration ceremony or key proof")

	// ErrDBSCChallengeInvalid indicates a W3C DBSC Sec-Session-Challenge is missing, expired, mismatched, or already consumed.
	ErrDBSCChallengeInvalid = errors.New("auth: missing, expired, or consumed W3C DBSC Sec-Session-Challenge")

	// ErrDBSCProofInvalid indicates a W3C DBSC Sec-Session-Response JWT failed signature, audience, timestamp, or pinned hardware-key verification.
	// Unwraps to ErrInvalidToken.
	ErrDBSCProofInvalid error = &wrappedSentinelError{
		msg:   "auth: invalid or mismatched W3C DBSC Sec-Session-Response device proof",
		cause: ErrInvalidToken,
	}

	// ErrDBSCSessionInvalid indicates a W3C DBSC short-lived cookie or session is missing, expired, revoked, epoch-stale, or replayed from an unbound device.
	// Unwraps to ErrUnauthenticated.
	ErrDBSCSessionInvalid error = &wrappedSentinelError{
		msg:   "auth: invalid, expired, or device-unbound W3C DBSC session credential",
		cause: ErrUnauthenticated,
	}
)

type wrappedSentinelError struct {
	msg   string
	cause error
}

func (e *wrappedSentinelError) Error() string { return e.msg }
func (e *wrappedSentinelError) Unwrap() error { return e.cause }
