package jwt

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Token purpose constants for explicit access-token vs refresh-token separation.
const (
	PurposeAccess  = "access"
	PurposeRefresh = "refresh"
)

// NumericDate represents an RFC 7519 Section 2 JSON numeric date value (seconds
// from 1970-01-01T00:00:00Z UTC). During unmarshaling, it accepts integer or
// floating-point JSON numbers and strictly rejects strings, booleans, arrays,
// objects, NaN, and out-of-range timestamps.
type NumericDate struct {
	time.Time
}

// NewNumericDate constructs a NumericDate truncated to second precision in UTC.
func NewNumericDate(t time.Time) *NumericDate {
	if t.IsZero() {
		return nil
	}
	return &NumericDate{Time: t.UTC().Truncate(time.Second)}
}

// Unix returns the Unix timestamp in seconds.
func (d *NumericDate) Unix() int64 {
	if d == nil || d.Time.IsZero() {
		return 0
	}
	return d.Time.Unix()
}

// MarshalJSON serializes NumericDate as an integer JSON number of seconds.
func (d NumericDate) MarshalJSON() ([]byte, error) {
	if d.Time.IsZero() {
		return []byte("null"), nil
	}
	return strconv.AppendInt(nil, d.Time.Unix(), 10), nil
}

// UnmarshalJSON parses an integer or floating-point JSON number into a UTC Time.
func (d *NumericDate) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*d = NumericDate{}
		return nil
	}
	// Reject JSON strings, objects, arrays, booleans.
	first := trimmed[0]
	if (first < '0' || first > '9') && first != '-' {
		return wrapError(ErrInvalidClaimType, "NumericDate must be a JSON number")
	}

	str := string(trimmed)
	if !strings.ContainsAny(str, ".eE") {
		sec, err := strconv.ParseInt(str, 10, 64)
		if err != nil {
			return wrapError(ErrInvalidClaimType, "NumericDate integer overflow or syntax error")
		}
		if sec < -62135596800 || sec > 253402300799 {
			return wrapError(ErrInvalidClaimType, "NumericDate out of representable RFC 3339 range")
		}
		d.Time = time.Unix(sec, 0).UTC()
		return nil
	}

	f, err := strconv.ParseFloat(str, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return wrapError(ErrInvalidClaimType, "NumericDate invalid floating-point number")
	}
	if f < -62135596800 || f > 253402300799 {
		return wrapError(ErrInvalidClaimType, "NumericDate float out of representable range")
	}
	sec, frac := math.Modf(f)
	nsec := int64(math.Round(frac * 1e9))
	d.Time = time.Unix(int64(sec), nsec).UTC()
	return nil
}

// ClaimStrings represents an RFC 7519 Section 4.1.3 "aud" (Audience) claim,
// which may be encoded either as a single JSON string or a JSON array of
// non-empty strings.
type ClaimStrings []string

// Contains reports whether target matches any entry in ClaimStrings in constant time.
func (c ClaimStrings) Contains(target string) bool {
	if target == "" {
		return false
	}
	tb := []byte(target)
	matched := 0
	for _, item := range c {
		ib := []byte(item)
		if len(ib) == len(tb) && subtle.ConstantTimeCompare(ib, tb) == 1 {
			matched = 1
		}
	}
	return matched == 1
}

// MarshalJSON encodes a 1-element slice as a JSON string (or array if >1).
func (c ClaimStrings) MarshalJSON() ([]byte, error) {
	if len(c) == 0 {
		return []byte("null"), nil
	}
	if len(c) == 1 {
		return json.Marshal(c[0])
	}
	return json.Marshal([]string(c))
}

// UnmarshalJSON decodes either a single non-empty JSON string or an array of
// non-empty JSON strings. Other JSON types are rejected with ErrInvalidClaimType.
func (c *ClaimStrings) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*c = nil
		return nil
	}
	switch trimmed[0] {
	case '"':
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return wrapClaimError(ErrInvalidClaimType, "aud", "invalid audience string")
		}
		if strings.TrimSpace(single) == "" {
			return wrapClaimError(ErrInvalidClaimType, "aud", "audience string must not be empty")
		}
		*c = ClaimStrings{single}
		return nil

	case '[':
		var rawList []json.RawMessage
		if err := json.Unmarshal(trimmed, &rawList); err != nil {
			return wrapClaimError(ErrInvalidClaimType, "aud", "invalid audience array")
		}
		if len(rawList) == 0 {
			return wrapClaimError(ErrInvalidClaimType, "aud", "audience array must not be empty")
		}
		out := make(ClaimStrings, 0, len(rawList))
		for _, elem := range rawList {
			elemTrim := bytes.TrimSpace(elem)
			if len(elemTrim) == 0 || elemTrim[0] != '"' {
				return wrapClaimError(ErrInvalidClaimType, "aud", "audience array elements must be strings")
			}
			var s string
			if err := json.Unmarshal(elemTrim, &s); err != nil || strings.TrimSpace(s) == "" {
				return wrapClaimError(ErrInvalidClaimType, "aud", "audience array contains empty or invalid string")
			}
			out = append(out, s)
		}
		*c = out
		return nil

	default:
		return wrapClaimError(ErrInvalidClaimType, "aud", "audience must be a string or array of strings")
	}
}

// Confirmation represents an RFC 7800 Proof-of-Possession "cnf" claim binding a
// token to a JWK SHA-256 Thumbprint ("jkt") or X.509 certificate SHA-256
// thumbprint ("x5t#S256").
type Confirmation struct {
	JKT     string `json:"jkt,omitempty"`
	X5TS256 string `json:"x5t#S256,omitempty"`
}

// RegisteredClaims represents the standard RFC 7519 Section 4.1 registered
// claim names plus RFC 7800 confirmation ("cnf") and explicit token-use ("tu").
// Custom claim structs can embed RegisteredClaims to receive automatic
// structural and temporal validation.
type RegisteredClaims struct {
	Issuer       string        `json:"iss,omitempty"`
	Subject      string        `json:"sub,omitempty"`
	Audience     ClaimStrings  `json:"aud,omitempty"`
	ExpiresAt    *NumericDate  `json:"exp,omitempty"`
	NotBefore    *NumericDate  `json:"nbf,omitempty"`
	IssuedAt     *NumericDate  `json:"iat,omitempty"`
	ID           string        `json:"jti,omitempty"`
	Purpose      string        `json:"tu,omitempty"`
	Confirmation *Confirmation `json:"cnf,omitempty"`
}

// GetRegisteredClaims satisfies ClaimsCarrier.
func (r RegisteredClaims) GetRegisteredClaims() *RegisteredClaims {
	return &r
}

// ClaimsCarrier is implemented by any claim type that embeds RegisteredClaims.
type ClaimsCarrier interface {
	GetRegisteredClaims() *RegisteredClaims
}

// SignOptions configures optional JWS header parameters when issuing a token.
type SignOptions struct {
	// Typ sets the JWS "typ" header parameter. Defaults to "JWT" when empty.
	// Use "at+jwt" for RFC 9068 OAuth 2.0 Access Tokens.
	Typ string
	// Crit lists critical extension header names (must also be present in ExtraHeaders).
	Crit []string
	// ExtraHeaders adds custom protected header parameters. Standard security
	// headers (alg, kid, typ, crit, jwk, jku, x5c, x5u) cannot be overridden here.
	ExtraHeaders map[string]any
}

// ValidationPolicy defines the cryptographic and semantic policy enforced when
// verifying a JWT.
type ValidationPolicy struct {
	// AllowedAlgorithms restricts accepted JWS "alg" values. If empty, any
	// valid algorithm matching the resolved verification key's bound algorithm
	// is accepted (except "none", which is always rejected).
	AllowedAlgorithms []Algorithm

	// AllowEdDSAAlias permits a token with header alg "EdDSA" to verify against
	// a Key configured with Alg "Ed25519" and vice versa.
	AllowEdDSAAlias bool

	// Issuer enforces an exact match on the "iss" claim.
	Issuer string
	// AllowedIssuers enforces that "iss" matches one of the listed issuers.
	AllowedIssuers []string

	// Audience enforces that the "aud" claim contains this recipient identifier.
	Audience string
	// AllowedAudiences enforces that "aud" contains at least one of the listed recipients.
	AllowedAudiences []string

	// Subject enforces an exact match on the "sub" claim when non-empty.
	Subject string

	// ExpectedTyp enforces the JOSE "typ" header parameter (normalized per
	// RFC 7515 Section 4.1.9 media-type rules, e.g., "at+jwt" or "JWT").
	ExpectedTyp string

	// ExpectedPurpose enforces the "tu" (token-use) claim (e.g., PurposeAccess
	// or PurposeRefresh) to prevent refresh tokens from being accepted as access tokens.
	ExpectedPurpose string

	// RequiredClaims lists JSON claim names that must exist and be non-null in
	// the payload object (e.g., []string{"sub", "jti"}).
	RequiredClaims []string

	// RequireExpiresAt rejects tokens that omit the "exp" claim.
	RequireExpiresAt bool
	// RequireNotBefore rejects tokens that omit the "nbf" claim.
	RequireNotBefore bool
	// RequireIssuedAt rejects tokens that omit the "iat" claim.
	RequireIssuedAt bool
	// DisallowFutureIssuedAt rejects tokens whose "iat" is after now + ClockSkew.
	DisallowFutureIssuedAt bool

	// ClockSkew is the maximum tolerance for clock drift on exp, nbf, and iat.
	// Negative values are treated as zero.
	ClockSkew time.Duration

	// MaxTokenAge rejects tokens whose "iat" is older than MaxTokenAge + ClockSkew
	// (requires "iat" to be present).
	MaxTokenAge time.Duration

	// ExpectedThumbprint enforces Proof-of-Possession binding against cnf.jkt
	// or cnf.x5t#S256 (RFC 7800).
	ExpectedThumbprint string

	// SupportedCriticalHeaders lists extension header names in "crit" that the
	// consuming application understands and processes.
	SupportedCriticalHeaders []string

	// Limits configures byte-size and JSON nesting depth limits.
	Limits ParseLimits

	// Now supplies the current reference time. Defaults to time.Now.
	Now func() time.Time

	// RevocationChecker is an optional callback invoked after cryptographic
	// signature verification to check whether jti or sub has been revoked.
	RevocationChecker func(ctx context.Context, hdr Header, claims RegisteredClaims) error

	// CustomValidator is an optional callback invoked after standard claim
	// validation succeeds.
	CustomValidator func(hdr Header, rawClaims map[string]json.RawMessage) error
}

// VerifyOptions is an ergonomic alias for ValidationPolicy.
type VerifyOptions = ValidationPolicy

// NewAccessTokenPolicy returns an RFC 8725 / RFC 9068 hardened ValidationPolicy
// for access tokens that mandates exp, iat, iss, aud, and an explicit algorithm
// allowlist while rejecting future-dated tokens.
func NewAccessTokenPolicy(issuer, audience string, allowedAlgs ...Algorithm) ValidationPolicy {
	return ValidationPolicy{
		AllowedAlgorithms:      append([]Algorithm(nil), allowedAlgs...),
		Issuer:                 issuer,
		Audience:               audience,
		RequireExpiresAt:       true,
		RequireIssuedAt:        true,
		DisallowFutureIssuedAt: true,
		ClockSkew:              30 * time.Second,
	}
}

// NewRefreshTokenPolicy returns a ValidationPolicy tailored for refresh tokens
// that enforces PurposeRefresh ("tu": "refresh") and requires exp, iat, jti, and sub.
func NewRefreshTokenPolicy(issuer, audience string, allowedAlgs ...Algorithm) ValidationPolicy {
	return ValidationPolicy{
		AllowedAlgorithms:      append([]Algorithm(nil), allowedAlgs...),
		Issuer:                 issuer,
		Audience:               audience,
		ExpectedPurpose:        PurposeRefresh,
		RequiredClaims:         []string{"jti", "sub"},
		RequireExpiresAt:       true,
		RequireIssuedAt:        true,
		DisallowFutureIssuedAt: true,
		ClockSkew:              30 * time.Second,
	}
}

// VerifiedToken holds the decoded header, strongly-typed claims, registered
// claims, and raw JSON claims of a cryptographically verified and validated JWT.
type VerifiedToken[T any] struct {
	Header     Header
	Claims     T
	Registered RegisteredClaims
	RawClaims  map[string]json.RawMessage
	KeyID      string
}

// UnverifiedToken holds the decoded header and claims of a token parsed via
// InspectUnverified WITHOUT cryptographic signature verification.
//
// SECURITY WARNING: UnverifiedToken data is completely untrusted and MUST NOT
// be used for authentication, authorization, or trust decisions. It is a
// distinct type from VerifiedToken so callers cannot accidentally pass it to
// functions expecting verified tokens.
type UnverifiedToken[T any] struct {
	unverifiedHeader Header
	unverifiedClaims T
	rawClaims        map[string]json.RawMessage
}

// UnverifiedHeader returns the untrusted JOSE header for routing/inspection only.
func (u *UnverifiedToken[T]) UnverifiedHeader() Header {
	if u == nil {
		return Header{}
	}
	return u.unverifiedHeader
}

// UnverifiedClaims returns the untrusted payload claims for inspection/debugging only.
func (u *UnverifiedToken[T]) UnverifiedClaims() T {
	var zero T
	if u == nil {
		return zero
	}
	return u.unverifiedClaims
}

// UnverifiedRawClaims returns the untrusted raw JSON claim map.
func (u *UnverifiedToken[T]) UnverifiedRawClaims() map[string]json.RawMessage {
	if u == nil {
		return nil
	}
	return u.rawClaims
}

// Sign serializes claims as a JSON object, attaches the default JOSE header
// ({"alg": key.Alg, "typ": "JWT", "kid": key.KID}), and signs the compact JWS.
func Sign[T any](claims T, key *Key) (string, error) {
	return SignWithOptions(claims, key, SignOptions{})
}

// SignWithOptions issues and signs a compact JWS token with custom SignOptions.
func SignWithOptions[T any](claims T, key *Key, opts SignOptions) (string, error) {
	if key == nil {
		return "", wrapError(ErrInvalidKey, "signing key is nil")
	}
	if key.Alg.IsNone() {
		return "", ErrNoneAlgorithmDisallowed
	}
	if !key.Alg.Valid() {
		return "", wrapError(ErrUnsupportedAlgorithm, string(key.Alg))
	}
	if !key.ActiveAt(time.Now().UTC()) {
		return "", ErrKeyExpiredOrRetired
	}
	if err := key.validateForOperation(key.Alg, true, false); err != nil {
		return "", err
	}

	typ := opts.Typ
	if typ == "" {
		typ = "JWT"
	}
	if strings.EqualFold(strings.TrimSpace(typ), "none") {
		return "", ErrInvalidHeader
	}

	var headerBytes []byte
	var err error
	if len(opts.Crit) == 0 && len(opts.ExtraHeaders) == 0 {
		hdr := Header{
			Alg: key.Alg,
			Typ: typ,
			KID: key.KID,
		}
		headerBytes, err = json.Marshal(hdr)
		if err != nil {
			return "", err
		}
	} else {
		hdrMap := make(map[string]any, 4+len(opts.ExtraHeaders))
		for k, v := range opts.ExtraHeaders {
			if _, isStd := standardJOSEHeaderNames[k]; isStd {
				return "", wrapError(ErrInvalidHeader, fmt.Sprintf("ExtraHeaders cannot override standard JOSE header %q", k))
			}
			hdrMap[k] = v
		}
		for _, critName := range opts.Crit {
			if critName == "" {
				return "", wrapError(ErrUnsupportedCriticalHeader, "empty crit header parameter name")
			}
			if _, isStd := standardJOSEHeaderNames[critName]; isStd {
				return "", wrapError(ErrUnsupportedCriticalHeader, fmt.Sprintf("crit cannot contain standard header %q", critName))
			}
			if _, exists := hdrMap[critName]; !exists {
				return "", wrapError(ErrUnsupportedCriticalHeader, fmt.Sprintf("crit header %q missing from ExtraHeaders", critName))
			}
		}
		hdrMap["alg"] = string(key.Alg)
		hdrMap["typ"] = typ
		if key.KID != "" {
			hdrMap["kid"] = key.KID
		}
		if len(opts.Crit) > 0 {
			hdrMap["crit"] = opts.Crit
		}
		headerBytes, err = json.Marshal(hdrMap)
		if err != nil {
			return "", err
		}
	}

	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	if _, err := checkStrictJSONObject(payloadBytes, DefaultMaxJSONDepth, false); err != nil {
		return "", wrapError(ErrInvalidClaimType, "claims payload must marshal to a valid JSON object without duplicate keys")
	}

	hEnc := base64.RawURLEncoding
	hLen := hEnc.EncodedLen(len(headerBytes))
	pLen := hEnc.EncodedLen(len(payloadBytes))
	signingInput := make([]byte, hLen+1+pLen)
	hEnc.Encode(signingInput[:hLen], headerBytes)
	signingInput[hLen] = '.'
	hEnc.Encode(signingInput[hLen+1:], payloadBytes)

	sig, err := signInput(key.Alg, signingInput, key)
	if err != nil {
		return "", err
	}

	sLen := hEnc.EncodedLen(len(sig))
	out := make([]byte, len(signingInput)+1+sLen)
	copy(out, signingInput)
	out[len(signingInput)] = '.'
	hEnc.Encode(out[len(signingInput)+1:], sig)
	return string(out), nil
}

// VerifyWithKey verifies and validates a compact JWT against a single static Key.
func VerifyWithKey[T any](token string, key *Key, policy ValidationPolicy) (*VerifiedToken[T], error) {
	if key == nil {
		return nil, wrapError(ErrInvalidKey, "verification key is nil")
	}
	return VerifyContext[T](context.Background(), token, singleKeySource{key: key}, policy)
}

type singleKeySource struct {
	key *Key
}

func (s singleKeySource) ResolveVerificationKeys(_ context.Context, hdr Header) ([]*Key, error) {
	if s.key == nil {
		return nil, ErrKeyNotFound
	}
	if hdr.KID != "" && s.key.KID != "" && hdr.KID != s.key.KID {
		return nil, ErrKeyNotFound
	}
	return []*Key{s.key}, nil
}

// Verify verifies and validates a compact JWT using the provided KeySource
// (*KeyRing or *RemoteJWKSSource) and ValidationPolicy.
func Verify[T any](token string, source KeySource, policy ValidationPolicy) (*VerifiedToken[T], error) {
	return VerifyContext[T](context.Background(), token, source, policy)
}

// VerifyContext verifies and validates a compact JWT with context propagation
// for key resolution (such as RemoteJWKSSource) and revocation checking.
func VerifyContext[T any](ctx context.Context, token string, source KeySource, policy ValidationPolicy) (*VerifiedToken[T], error) {
	if source == nil {
		return nil, wrapError(ErrInvalidKey, "KeySource is nil")
	}
	limits := policy.Limits.effective()

	headerB64, payloadB64, sigB64, signingInputEnd, err := splitCompactToken(token, limits)
	if err != nil {
		return nil, err
	}

	hdr, err := parseAndValidateHeader(headerB64, limits, policy.SupportedCriticalHeaders)
	if err != nil {
		return nil, err
	}

	// Enforce explicit algorithm allowlist before touching cryptographic keys.
	if len(policy.AllowedAlgorithms) > 0 {
		allowed := false
		for _, a := range policy.AllowedAlgorithms {
			if a == hdr.Alg {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("header alg %q is not in AllowedAlgorithms", hdr.Alg))
		}
	}

	// Enforce expected "typ" header if configured (RFC 8725 Section 3.11).
	if policy.ExpectedTyp != "" {
		if !equalMediaTypeTyp(hdr.Typ, policy.ExpectedTyp) {
			return nil, wrapClaimError(ErrInvalidTokenType, "typ", fmt.Sprintf("got %q, want %q", hdr.Typ, policy.ExpectedTyp))
		}
	}

	sigBytes, err := decodeStrictBase64URL(sigB64, limits.MaxHeaderBytes)
	if err != nil {
		return nil, wrapError(ErrInvalidSignature, "invalid signature Base64URL encoding")
	}

	candidates, err := source.ResolveVerificationKeys(ctx, hdr)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ErrKeyNotFound
	}

	nowFn := policy.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	signingInput := []byte(token[:signingInputEnd])
	var matchedKey *Key
	var lastErr error
	for _, candidate := range candidates {
		if candidate == nil {
			continue
		}
		if hdr.KID != "" && candidate.KID != "" && hdr.KID != candidate.KID {
			lastErr = ErrKeyNotFound
			continue
		}
		if !candidate.ActiveAt(now) {
			lastErr = ErrKeyExpiredOrRetired
			continue
		}
		if err := verifyInput(hdr.Alg, signingInput, sigBytes, candidate, policy.AllowEdDSAAlias); err != nil {
			lastErr = err
			continue
		}
		matchedKey = candidate
		break
	}
	if matchedKey == nil {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, ErrInvalidSignature
	}

	// Only after cryptographic signature verification succeeds do we decode and
	// trust the claims payload.
	payloadBytes, err := decodeStrictBase64URL(payloadB64, limits.MaxPayloadBytes)
	if err != nil {
		return nil, err
	}
	rawClaims, err := validateStrictJSONObject(payloadBytes, limits.MaxJSONDepth)
	if err != nil {
		return nil, err
	}

	regClaims, err := extractAndValidateRegisteredClaims(rawClaims, hdr, policy, now)
	if err != nil {
		return nil, err
	}

	var typedClaims T
	if err := json.Unmarshal(payloadBytes, &typedClaims); err != nil {
		return nil, wrapError(ErrMalformedToken, fmt.Sprintf("failed to unmarshal claims into %T: %v", typedClaims, err))
	}

	if policy.RevocationChecker != nil {
		if err := policy.RevocationChecker(ctx, hdr, regClaims); err != nil {
			return nil, err
		}
	}
	if policy.CustomValidator != nil {
		if err := policy.CustomValidator(hdr, rawClaims); err != nil {
			return nil, err
		}
	}

	return &VerifiedToken[T]{
		Header:     hdr,
		Claims:     typedClaims,
		Registered: regClaims,
		RawClaims:  rawClaims,
		KeyID:      matchedKey.KID,
	}, nil
}

// InspectUnverified decodes the JOSE header and payload claims of a compact JWT
// WITHOUT verifying its signature or validating temporal/semantic claims.
//
// It still enforces byte size limits, canonical Base64URL encoding, and strict
// duplicate-key-free JSON parsing so malformed inputs cannot trigger resource
// exhaustion or parser confusion.
func InspectUnverified[T any](token string, limitsOpt ...ParseLimits) (*UnverifiedToken[T], error) {
	var limits ParseLimits
	if len(limitsOpt) > 0 {
		limits = limitsOpt[0]
	}
	limits = limits.effective()

	headerB64, payloadB64, _, _, err := splitCompactToken(token, limits)
	if err != nil {
		return nil, err
	}

	rawHeader, err := decodeStrictBase64URL(headerB64, limits.MaxHeaderBytes)
	if err != nil {
		return nil, err
	}
	if _, err := validateStrictJSONObject(rawHeader, limits.MaxJSONDepth); err != nil {
		return nil, err
	}
	var hdr Header
	if err := json.Unmarshal(rawHeader, &hdr); err != nil {
		return nil, wrapError(ErrInvalidHeader, err.Error())
	}

	rawPayload, err := decodeStrictBase64URL(payloadB64, limits.MaxPayloadBytes)
	if err != nil {
		return nil, err
	}
	rawClaims, err := validateStrictJSONObject(rawPayload, limits.MaxJSONDepth)
	if err != nil {
		return nil, err
	}
	var claims T
	if err := json.Unmarshal(rawPayload, &claims); err != nil {
		return nil, wrapError(ErrMalformedToken, err.Error())
	}

	return &UnverifiedToken[T]{
		unverifiedHeader: hdr,
		unverifiedClaims: claims,
		rawClaims:        rawClaims,
	}, nil
}

func extractAndValidateRegisteredClaims(rawClaims map[string]json.RawMessage, hdr Header, policy ValidationPolicy, now time.Time) (RegisteredClaims, error) {
	// Check required claim presence and non-nullness first.
	for _, reqName := range policy.RequiredClaims {
		rawVal, ok := rawClaims[reqName]
		if !ok || isJSONNullOrEmpty(rawVal) {
			return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, reqName, "required claim is missing or null")
		}
	}

	var reg RegisteredClaims

	// Strictly validate standard claim JSON types when present in rawClaims.
	if rawIss, ok := rawClaims["iss"]; ok && !isJSONNull(rawIss) {
		s, err := parseStrictJSONString(rawIss, "iss")
		if err != nil {
			return RegisteredClaims{}, err
		}
		reg.Issuer = s
	}
	if rawSub, ok := rawClaims["sub"]; ok && !isJSONNull(rawSub) {
		s, err := parseStrictJSONString(rawSub, "sub")
		if err != nil {
			return RegisteredClaims{}, err
		}
		reg.Subject = s
	}
	if rawJTI, ok := rawClaims["jti"]; ok && !isJSONNull(rawJTI) {
		s, err := parseStrictJSONString(rawJTI, "jti")
		if err != nil {
			return RegisteredClaims{}, err
		}
		reg.ID = s
	}
	if rawTU, ok := rawClaims["tu"]; ok && !isJSONNull(rawTU) {
		s, err := parseStrictJSONString(rawTU, "tu")
		if err != nil {
			return RegisteredClaims{}, err
		}
		reg.Purpose = s
	}
	if rawAud, ok := rawClaims["aud"]; ok && !isJSONNull(rawAud) {
		var aud ClaimStrings
		if err := json.Unmarshal(rawAud, &aud); err != nil {
			return RegisteredClaims{}, err
		}
		reg.Audience = aud
	}
	if rawExp, ok := rawClaims["exp"]; ok && !isJSONNull(rawExp) {
		var nd NumericDate
		if err := json.Unmarshal(rawExp, &nd); err != nil {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidClaimType, "exp", err.Error())
		}
		reg.ExpiresAt = &nd
	}
	if rawNbf, ok := rawClaims["nbf"]; ok && !isJSONNull(rawNbf) {
		var nd NumericDate
		if err := json.Unmarshal(rawNbf, &nd); err != nil {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidClaimType, "nbf", err.Error())
		}
		reg.NotBefore = &nd
	}
	if rawIat, ok := rawClaims["iat"]; ok && !isJSONNull(rawIat) {
		var nd NumericDate
		if err := json.Unmarshal(rawIat, &nd); err != nil {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidClaimType, "iat", err.Error())
		}
		reg.IssuedAt = &nd
	}
	if rawCnf, ok := rawClaims["cnf"]; ok && !isJSONNull(rawCnf) {
		var cnf Confirmation
		if err := json.Unmarshal(rawCnf, &cnf); err != nil {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidClaimType, "cnf", "invalid confirmation object")
		}
		reg.Confirmation = &cnf
	}

	skew := policy.ClockSkew
	if skew < 0 {
		skew = 0
	}

	// Expiration ("exp") validation.
	if policy.RequireExpiresAt && reg.ExpiresAt == nil {
		return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, "exp", "expiration claim is required by policy")
	}
	if reg.ExpiresAt != nil {
		// RFC 7519 Section 4.1.4: current time MUST be before the expiration time
		// listed in the "exp" claim (allowing configured ClockSkew).
		if !now.Add(-skew).Before(reg.ExpiresAt.Time) {
			return RegisteredClaims{}, wrapClaimError(ErrTokenExpired, "exp", "token expiration time has passed")
		}
	}

	// NotBefore ("nbf") validation.
	if policy.RequireNotBefore && reg.NotBefore == nil {
		return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, "nbf", "not-before claim is required by policy")
	}
	if reg.NotBefore != nil {
		if now.Add(skew).Before(reg.NotBefore.Time) {
			return RegisteredClaims{}, wrapClaimError(ErrTokenNotValidYet, "nbf", "token is not active yet")
		}
	}

	// IssuedAt ("iat") and MaxTokenAge validation.
	if (policy.RequireIssuedAt || policy.MaxTokenAge > 0) && reg.IssuedAt == nil {
		return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, "iat", "issued-at claim is required by policy")
	}
	if reg.IssuedAt != nil {
		if policy.DisallowFutureIssuedAt && reg.IssuedAt.Time.After(now.Add(skew)) {
			return RegisteredClaims{}, wrapClaimError(ErrTokenIssuedInFuture, "iat", "token iat is in the future beyond allowed clock skew")
		}
		if policy.MaxTokenAge > 0 {
			age := now.Sub(reg.IssuedAt.Time)
			if age > policy.MaxTokenAge+skew {
				return RegisteredClaims{}, wrapClaimError(ErrTokenTooOld, "iat", "token age exceeds MaxTokenAge")
			}
		}
	}

	// Sanity check: if both exp and iat are present, exp must not precede iat.
	if reg.ExpiresAt != nil && reg.IssuedAt != nil && reg.ExpiresAt.Time.Before(reg.IssuedAt.Time) {
		return RegisteredClaims{}, wrapClaimError(ErrTokenExpired, "exp", "exp precedes iat")
	}
	if reg.ExpiresAt != nil && reg.NotBefore != nil && reg.ExpiresAt.Time.Before(reg.NotBefore.Time) {
		return RegisteredClaims{}, wrapClaimError(ErrTokenExpired, "exp", "exp precedes nbf")
	}

	// Issuer ("iss") validation.
	if policy.Issuer != "" || len(policy.AllowedIssuers) > 0 {
		if reg.Issuer == "" {
			return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, "iss", "issuer claim is missing")
		}
		matchedIss := false
		if policy.Issuer != "" && constantTimeStringEqual(reg.Issuer, policy.Issuer) {
			matchedIss = true
		}
		for _, allowedIss := range policy.AllowedIssuers {
			if constantTimeStringEqual(reg.Issuer, allowedIss) {
				matchedIss = true
				break
			}
		}
		if !matchedIss {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidIssuer, "iss", fmt.Sprintf("untrusted issuer %q", reg.Issuer))
		}
	}

	// Audience ("aud") validation.
	if policy.Audience != "" || len(policy.AllowedAudiences) > 0 {
		if len(reg.Audience) == 0 {
			return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, "aud", "audience claim is missing")
		}
		matchedAud := false
		if policy.Audience != "" && reg.Audience.Contains(policy.Audience) {
			matchedAud = true
		}
		for _, allowedAud := range policy.AllowedAudiences {
			if reg.Audience.Contains(allowedAud) {
				matchedAud = true
				break
			}
		}
		if !matchedAud {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidAudience, "aud", "token audience does not match expected recipient")
		}
	}

	// Subject ("sub") validation.
	if policy.Subject != "" {
		if reg.Subject == "" {
			return RegisteredClaims{}, wrapClaimError(ErrMissingRequiredClaim, "sub", "subject claim is missing")
		}
		if !constantTimeStringEqual(reg.Subject, policy.Subject) {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidSubject, "sub", "subject does not match expected value")
		}
	}

	// Purpose ("tu") validation.
	if policy.ExpectedPurpose != "" {
		if reg.Purpose == "" {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidTokenType, "tu", "missing token purpose (tu) claim")
		}
		if !constantTimeStringEqual(reg.Purpose, policy.ExpectedPurpose) {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidTokenType, "tu", fmt.Sprintf("got purpose %q, want %q", reg.Purpose, policy.ExpectedPurpose))
		}
	}

	// Proof-of-Possession Thumbprint ("cnf.jkt" / "cnf.x5t#S256") validation.
	if policy.ExpectedThumbprint != "" {
		if reg.Confirmation == nil {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidThumbprint, "cnf", "missing cnf confirmation claim")
		}
		matchedTP := constantTimeStringEqual(reg.Confirmation.JKT, policy.ExpectedThumbprint) ||
			constantTimeStringEqual(reg.Confirmation.X5TS256, policy.ExpectedThumbprint)
		if !matchedTP {
			return RegisteredClaims{}, wrapClaimError(ErrInvalidThumbprint, "cnf", "confirmation thumbprint mismatch")
		}
	}

	_ = hdr
	return reg, nil
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func isJSONNullOrEmpty(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte(`""`))
}

func parseStrictJSONString(raw json.RawMessage, claimName string) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' {
		return "", wrapClaimError(ErrInvalidClaimType, claimName, "claim must be a JSON string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", wrapClaimError(ErrInvalidClaimType, claimName, "invalid JSON string")
	}
	return s, nil
}

func constantTimeStringEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// equalMediaTypeTyp compares JOSE "typ" values per RFC 7515 Section 4.1.9:
// comparisons are case-insensitive and an optional "application/" prefix is
// normalized when no "/" appears in the short name.
func equalMediaTypeTyp(actual, expected string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if idx := strings.IndexByte(s, ';'); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		s = strings.TrimPrefix(s, "application/")
		return s
	}
	a := norm(actual)
	e := norm(expected)
	return a != "" && a == e
}
