package jwt

import (
	"errors"
	"fmt"
)

// Sentinel errors returned by rawgo-jwt parsing, cryptographic verification,
// key management, and claim validation operations. All error messages are safe
// for structured logging and never include secret key material or raw tokens.
var (
	// Structural and parsing errors.
	ErrMalformedToken            = errors.New("jwt: malformed compact token structure")
	ErrTokenTooLarge             = errors.New("jwt: token or segment exceeds maximum allowed byte size")
	ErrJSONDepthExceeded         = errors.New("jwt: JSON nesting depth exceeds configured limit")
	ErrDuplicateJSONMember       = errors.New("jwt: duplicate JSON object member name rejected")
	ErrNonCanonicalBase64URL     = errors.New("jwt: non-canonical or padded Base64URL encoding")
	ErrInvalidHeader             = errors.New("jwt: invalid or unsupported JWS JOSE header")
	ErrUnsupportedCriticalHeader = errors.New("jwt: unsupported or invalid crit header parameter")
	ErrEmbeddedKeyDisallowed     = errors.New("jwt: embedded key or remote key header (jwk/jku/x5c/x5u) is disallowed")
	ErrNestedTokenUnsupported    = errors.New("jwt: nested JWT (cty=JWT) or JWE (5-part) token is unsupported")

	// Algorithm and key errors.
	ErrNoneAlgorithmDisallowed = errors.New("jwt: unsecured 'none' algorithm is permanently disallowed")
	ErrUnsupportedAlgorithm    = errors.New("jwt: unsupported or disallowed signature algorithm")
	ErrAlgorithmMismatch       = errors.New("jwt: token header algorithm does not match key algorithm")
	ErrInvalidKey              = errors.New("jwt: invalid or incompatible cryptographic key")
	ErrWeakKey                 = errors.New("jwt: cryptographic key does not meet minimum strength requirements")
	ErrKeyNotFound             = errors.New("jwt: verification key not found for token")
	ErrKeyExpiredOrRetired     = errors.New("jwt: cryptographic key is not yet active, expired, or retired")
	ErrKeyOperationDisallowed  = errors.New("jwt: key use or key_ops prohibits requested operation")
	ErrInvalidSignature        = errors.New("jwt: cryptographic signature verification failed")
	ErrInvalidPEM              = errors.New("jwt: invalid or unsupported PEM block")

	// Claim validation errors.
	ErrMissingRequiredClaim = errors.New("jwt: required claim is missing")
	ErrInvalidClaimType     = errors.New("jwt: claim has invalid JSON type or value")
	ErrTokenExpired         = errors.New("jwt: token has expired (exp)")
	ErrTokenNotValidYet     = errors.New("jwt: token is not valid yet (nbf)")
	ErrTokenIssuedInFuture  = errors.New("jwt: token issued-at (iat) is in the future beyond clock skew")
	ErrTokenTooOld          = errors.New("jwt: token age exceeds maximum allowed lifetime")
	ErrInvalidIssuer        = errors.New("jwt: token issuer (iss) is not trusted")
	ErrInvalidAudience      = errors.New("jwt: token audience (aud) does not match expected recipient")
	ErrInvalidSubject       = errors.New("jwt: token subject (sub) does not match expected subject")
	ErrInvalidTokenType     = errors.New("jwt: token typ header or purpose claim does not match expected purpose")
	ErrInvalidThumbprint    = errors.New("jwt: client certificate or JWK thumbprint (cnf.jkt) mismatch")
	ErrTokenRevoked         = errors.New("jwt: token has been revoked")
	ErrRefreshTokenReused   = errors.New("jwt: refresh token reuse detected; token family revoked")
	ErrInsufficientScope    = errors.New("jwt: token lacks required scope or permission")

	// Remote JWKS errors.
	ErrRemoteJWKSConfig      = errors.New("jwt: invalid remote JWKS configuration")
	ErrRemoteJWKSFetchFailed = errors.New("jwt: failed to fetch or parse remote JWKS")
	ErrRemoteJWKSRateLimited = errors.New("jwt: remote JWKS refresh rate-limited due to cooldown")
)

// ValidationError provides structured context for a token parsing, verification,
// or claim validation failure while supporting standard errors.Is and errors.As
// inspection. It deliberately omits raw token strings and secret key bytes.
type ValidationError struct {
	Cause  error
	Claim  string
	Detail string
}

// Error returns a safe diagnostic string without leaking secrets or raw tokens.
func (e *ValidationError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Claim != "" && e.Detail != "" {
		return fmt.Sprintf("%v (claim=%s: %s)", e.Cause, e.Claim, e.Detail)
	}
	if e.Claim != "" {
		return fmt.Sprintf("%v (claim=%s)", e.Cause, e.Claim)
	}
	if e.Detail != "" {
		return fmt.Sprintf("%v: %s", e.Cause, e.Detail)
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "jwt: validation error"
}

// Unwrap returns the underlying sentinel or wrapped error for errors.Is / errors.As.
func (e *ValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func wrapError(cause error, detail string) error {
	return &ValidationError{
		Cause:  cause,
		Detail: detail,
	}
}

func wrapClaimError(cause error, claim, detail string) error {
	return &ValidationError{
		Cause:  cause,
		Claim:  claim,
		Detail: detail,
	}
}
