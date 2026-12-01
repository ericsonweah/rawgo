package security

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// JWTAlgorithm identifies a cryptographic JWS signing algorithm (RFC 7518).
type JWTAlgorithm string

const (
	AlgHS256 JWTAlgorithm = "HS256"
	AlgHS384 JWTAlgorithm = "HS384"
	AlgHS512 JWTAlgorithm = "HS512"
	AlgEdDSA JWTAlgorithm = "EdDSA"
	AlgES256 JWTAlgorithm = "ES256"
	AlgES384 JWTAlgorithm = "ES384"
	AlgRS256 JWTAlgorithm = "RS256"
	AlgPS256 JWTAlgorithm = "PS256"
)

var (
	// ErrTokenExpired indicates the JWT exp claim has passed (accounting for leeway).
	ErrTokenExpired = fmt.Errorf("%w: token has expired", ErrInvalidToken)
	// ErrTokenNotValidYet indicates the JWT nbf or iat claim is in the future (accounting for leeway).
	ErrTokenNotValidYet = fmt.Errorf("%w: token is not valid yet", ErrInvalidToken)
	// ErrTokenRevoked indicates the JWT jti, token family, or subject has been revoked.
	ErrTokenRevoked = fmt.Errorf("%w: token has been revoked", ErrInvalidToken)
	// ErrRefreshTokenReused indicates a previously rotated refresh token was replayed,
	// triggering automatic revocation of the entire token family.
	ErrRefreshTokenReused = fmt.Errorf("%w: refresh token reuse detected; token family revoked", ErrInvalidToken)
	// ErrUnsupportedAlgorithm indicates the JWT header alg is disallowed, unknown, or mismatched with the key.
	ErrUnsupportedAlgorithm = fmt.Errorf("%w: unsupported or disallowed JWT algorithm", ErrInvalidToken)
	// ErrInvalidIssuer indicates the JWT iss claim does not match the required issuer.
	ErrInvalidIssuer = fmt.Errorf("%w: invalid token issuer", ErrInvalidToken)
	// ErrInvalidAudience indicates the JWT aud claim does not contain the required audience.
	ErrInvalidAudience = fmt.Errorf("%w: invalid token audience", ErrInvalidToken)
	// ErrInsufficientScope indicates the JWT lacks one or more required OAuth2 scopes.
	ErrInsufficientScope = fmt.Errorf("%w: insufficient token scope", ErrForbidden)
)

const jwtClaimsCtxKey ctxKey = 3

// JWTHeader represents an RFC 7515 JSON Web Signature header.
type JWTHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ,omitempty"`
	KID string `json:"kid,omitempty"`
	Enc string `json:"enc,omitempty"`
}

// ClaimStrings represents an RFC 7519 claim (such as "aud") that may be serialized
// either as a single JSON string or a JSON array of strings.
type ClaimStrings []string

// UnmarshalJSON decodes either a single string or a slice of strings.
func (cs *ClaimStrings) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*cs = nil
		return nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return err
		}
		*cs = ClaimStrings{single}
		return nil
	}
	var multi []string
	if err := json.Unmarshal(trimmed, &multi); err != nil {
		return err
	}
	*cs = ClaimStrings(multi)
	return nil
}

// MarshalJSON encodes a single-element slice as a string or multi-element slice as a JSON array.
func (cs ClaimStrings) MarshalJSON() ([]byte, error) {
	if len(cs) == 0 {
		return []byte("null"), nil
	}
	if len(cs) == 1 {
		return json.Marshal(cs[0])
	}
	return json.Marshal([]string(cs))
}

// Contains reports whether target is present in cs.
func (cs ClaimStrings) Contains(target string) bool {
	return slices.Contains(cs, target)
}

// JWTConfirmation holds RFC 7800 / RFC 9449 proof-of-possession confirmation claims.
type JWTConfirmation struct {
	JKT string `json:"jkt,omitempty"` // JWK SHA-256 Thumbprint (RFC 7638 / RFC 9449 DPoP)
}

// RegisteredClaims represents RFC 7519 registered claims plus standard RawGo identity extensions.
type RegisteredClaims struct {
	Issuer       string            `json:"iss,omitempty"`
	Subject      string            `json:"sub,omitempty"`
	Audience     ClaimStrings      `json:"aud,omitempty"`
	ExpiresAt    int64             `json:"exp,omitempty"`
	NotBefore    int64             `json:"nbf,omitempty"`
	IssuedAt     int64             `json:"iat,omitempty"`
	ID           string            `json:"jti,omitempty"`
	TokenUse     string            `json:"tu,omitempty"`  // "access" or "refresh"
	FamilyID     string            `json:"fid,omitempty"` // Refresh token rotation family ID
	Username     string            `json:"username,omitempty"`
	Email        string            `json:"email,omitempty"`
	Roles        []string          `json:"roles,omitempty"`
	Scopes       []string          `json:"scp,omitempty"`
	Attributes   map[string]string `json:"attr,omitempty"`
	Confirmation *JWTConfirmation  `json:"cnf,omitempty"`
}

// GetRegisteredClaims satisfies ClaimsCarrier so RegisteredClaims can be embedded in custom claim structs.
func (rc *RegisteredClaims) GetRegisteredClaims() *RegisteredClaims {
	return rc
}

// HasScope reports whether the token holds the given OAuth2 scope.
func (rc *RegisteredClaims) HasScope(scope string) bool {
	if rc == nil {
		return false
	}
	return slices.Contains(rc.Scopes, scope)
}

// HasRole reports whether the token holds the given role.
func (rc *RegisteredClaims) HasRole(role string) bool {
	if rc == nil {
		return false
	}
	return slices.Contains(rc.Roles, role)
}

// ToPrincipal converts RegisteredClaims into a RawGo security.Principal for seamless Gate RBAC integration.
func (rc *RegisteredClaims) ToPrincipal() *Principal {
	if rc == nil || rc.Subject == "" {
		return nil
	}
	var attrs map[string]string
	if len(rc.Attributes) > 0 {
		attrs = make(map[string]string, len(rc.Attributes))
		for k, v := range rc.Attributes {
			attrs[k] = v
		}
	}
	return &Principal{
		ID:         rc.Subject,
		Username:   rc.Username,
		Email:      rc.Email,
		Roles:      append([]string(nil), rc.Roles...),
		Attributes: attrs,
	}
}

// ClaimsCarrier is implemented by RegisteredClaims and any struct embedding RegisteredClaims.
type ClaimsCarrier interface {
	GetRegisteredClaims() *RegisteredClaims
}

// ============================================================================
// Pillar 1 & Pillar 3: Multi-Algorithm JWS Keys, KeyRing & RFC 7517 JWKS
// ============================================================================

// JWTKey represents a cryptographic key bound to a specific KID and JWTAlgorithm.
type JWTKey struct {
	KID        string
	Alg        JWTAlgorithm
	Secret     []byte
	PrivateKey crypto.PrivateKey
	PublicKey  crypto.PublicKey
	headerB64  string       // pre-encoded JWS header for fast-path signing
	fastHS256  *fastHMACKey // precomputed RFC 2104 key schedule for AlgHS256
}

// NewHMACKey creates a symmetric HMAC key (HS256, HS384, or HS512).
func NewHMACKey(kid string, alg JWTAlgorithm, secret []byte) (JWTKey, error) {
	switch alg {
	case AlgHS256, AlgHS384, AlgHS512:
	default:
		return JWTKey{}, fmt.Errorf("%w: %s is not an HMAC algorithm", ErrUnsupportedAlgorithm, alg)
	}
	if len(secret) < 16 {
		return JWTKey{}, errors.New("security: HMAC secret must be at least 16 bytes")
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)
	k := JWTKey{
		KID:    strings.TrimSpace(kid),
		Alg:    alg,
		Secret: cp,
	}
	if alg == AlgHS256 {
		fk := newFastHMACKey(cp)
		k.fastHS256 = &fk
	}
	k.headerB64 = encodeHeaderB64(JWTHeader{Alg: string(alg), Typ: "JWT", KID: k.KID})
	return k, nil
}

// NewEdDSAKey creates an Ed25519 asymmetric key (EdDSA). priv may be nil for verification-only keys.
func NewEdDSAKey(kid string, priv ed25519.PrivateKey, pub ed25519.PublicKey) (JWTKey, error) {
	if pub == nil && len(priv) == ed25519.PrivateKeySize {
		pub = priv.Public().(ed25519.PublicKey)
	}
	if len(pub) != ed25519.PublicKeySize {
		return JWTKey{}, errors.New("security: invalid Ed25519 public key size")
	}
	k := JWTKey{
		KID:        strings.TrimSpace(kid),
		Alg:        AlgEdDSA,
		PrivateKey: priv,
		PublicKey:  pub,
	}
	k.headerB64 = encodeHeaderB64(JWTHeader{Alg: string(AlgEdDSA), Typ: "JWT", KID: k.KID})
	return k, nil
}

// NewECDSAKey creates an ECDSA asymmetric key for ES256 (P-256) or ES384 (P-384).
func NewECDSAKey(kid string, alg JWTAlgorithm, priv *ecdsa.PrivateKey, pub *ecdsa.PublicKey) (JWTKey, error) {
	if pub == nil && priv != nil {
		pub = &priv.PublicKey
	}
	if pub == nil {
		return JWTKey{}, errors.New("security: ECDSA public key is required")
	}
	switch alg {
	case AlgES256:
		if pub.Curve != elliptic.P256() {
			return JWTKey{}, errors.New("security: ES256 requires elliptic.P256()")
		}
	case AlgES384:
		if pub.Curve != elliptic.P384() {
			return JWTKey{}, errors.New("security: ES384 requires elliptic.P384()")
		}
	default:
		return JWTKey{}, fmt.Errorf("%w: %s is not an ECDSA algorithm", ErrUnsupportedAlgorithm, alg)
	}
	k := JWTKey{
		KID:        strings.TrimSpace(kid),
		Alg:        alg,
		PrivateKey: priv,
		PublicKey:  pub,
	}
	k.headerB64 = encodeHeaderB64(JWTHeader{Alg: string(alg), Typ: "JWT", KID: k.KID})
	return k, nil
}

// NewRSAKey creates an RSA asymmetric key for RS256 (PKCS#1 v1.5) or PS256 (RSA-PSS).
func NewRSAKey(kid string, alg JWTAlgorithm, priv *rsa.PrivateKey, pub *rsa.PublicKey) (JWTKey, error) {
	if pub == nil && priv != nil {
		pub = &priv.PublicKey
	}
	if pub == nil || pub.N == nil || pub.N.BitLen() < 2048 {
		return JWTKey{}, errors.New("security: RSA key must be at least 2048 bits")
	}
	switch alg {
	case AlgRS256, AlgPS256:
	default:
		return JWTKey{}, fmt.Errorf("%w: %s is not an RSA algorithm", ErrUnsupportedAlgorithm, alg)
	}
	k := JWTKey{
		KID:        strings.TrimSpace(kid),
		Alg:        alg,
		PrivateKey: priv,
		PublicKey:  pub,
	}
	k.headerB64 = encodeHeaderB64(JWTHeader{Alg: string(alg), Typ: "JWT", KID: k.KID})
	return k, nil
}

func encodeHeaderB64(h JWTHeader) string {
	raw, _ := json.Marshal(h)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (k JWTKey) signRaw(signingInput []byte) ([]byte, error) {
	switch k.Alg {
	case AlgHS256:
		if len(k.Secret) == 0 {
			return nil, ErrUnsupportedAlgorithm
		}
		if k.fastHS256 != nil {
			sum := k.fastHS256.sumBytes(signingInput)
			return sum[:], nil
		}
		mac := hmac.New(sha256.New, k.Secret)
		mac.Write(signingInput)
		var sum [32]byte
		return mac.Sum(sum[:0]), nil
	case AlgHS384:
		if len(k.Secret) == 0 {
			return nil, ErrUnsupportedAlgorithm
		}
		mac := hmac.New(sha512.New384, k.Secret)
		mac.Write(signingInput)
		var sum [48]byte
		return mac.Sum(sum[:0]), nil
	case AlgHS512:
		if len(k.Secret) == 0 {
			return nil, ErrUnsupportedAlgorithm
		}
		mac := hmac.New(sha512.New, k.Secret)
		mac.Write(signingInput)
		var sum [64]byte
		return mac.Sum(sum[:0]), nil
	case AlgEdDSA:
		priv, ok := k.PrivateKey.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, errors.New("security: EdDSA signing requires ed25519.PrivateKey")
		}
		return ed25519.Sign(priv, signingInput), nil
	case AlgES256:
		priv, ok := k.PrivateKey.(*ecdsa.PrivateKey)
		if !ok || priv == nil || priv.Curve != elliptic.P256() {
			return nil, errors.New("security: ES256 signing requires P-256 *ecdsa.PrivateKey")
		}
		digest := sha256.Sum256(signingInput)
		r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
		if err != nil {
			return nil, err
		}
		out := make([]byte, 64)
		r.FillBytes(out[:32])
		s.FillBytes(out[32:])
		return out, nil
	case AlgES384:
		priv, ok := k.PrivateKey.(*ecdsa.PrivateKey)
		if !ok || priv == nil || priv.Curve != elliptic.P384() {
			return nil, errors.New("security: ES384 signing requires P-384 *ecdsa.PrivateKey")
		}
		digest := sha512.Sum384(signingInput)
		r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
		if err != nil {
			return nil, err
		}
		out := make([]byte, 96)
		r.FillBytes(out[:48])
		s.FillBytes(out[48:])
		return out, nil
	case AlgRS256:
		priv, ok := k.PrivateKey.(*rsa.PrivateKey)
		if !ok || priv == nil {
			return nil, errors.New("security: RS256 signing requires *rsa.PrivateKey")
		}
		digest := sha256.Sum256(signingInput)
		return rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	case AlgPS256:
		priv, ok := k.PrivateKey.(*rsa.PrivateKey)
		if !ok || priv == nil {
			return nil, errors.New("security: PS256 signing requires *rsa.PrivateKey")
		}
		digest := sha256.Sum256(signingInput)
		return rsa.SignPSS(rand.Reader, priv, crypto.SHA256, digest[:], &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthEqualsHash,
			Hash:       crypto.SHA256,
		})
	default:
		return nil, ErrUnsupportedAlgorithm
	}
}

func (k JWTKey) verifyRaw(signingInput, sig []byte) bool {
	switch k.Alg {
	case AlgHS256:
		if len(k.Secret) == 0 || len(sig) != 32 {
			return false
		}
		if k.fastHS256 != nil {
			expected := k.fastHS256.sumBytes(signingInput)
			return subtle.ConstantTimeCompare(sig, expected[:]) == 1
		}
		mac := hmac.New(sha256.New, k.Secret)
		mac.Write(signingInput)
		var expected [32]byte
		return subtle.ConstantTimeCompare(sig, mac.Sum(expected[:0])) == 1
	case AlgHS384:
		if len(k.Secret) == 0 || len(sig) != 48 {
			return false
		}
		mac := hmac.New(sha512.New384, k.Secret)
		mac.Write(signingInput)
		var expected [48]byte
		return subtle.ConstantTimeCompare(sig, mac.Sum(expected[:0])) == 1
	case AlgHS512:
		if len(k.Secret) == 0 || len(sig) != 64 {
			return false
		}
		mac := hmac.New(sha512.New, k.Secret)
		mac.Write(signingInput)
		var expected [64]byte
		return subtle.ConstantTimeCompare(sig, mac.Sum(expected[:0])) == 1
	case AlgEdDSA:
		pub, ok := k.PublicKey.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
			return false
		}
		return ed25519.Verify(pub, signingInput, sig)
	case AlgES256:
		pub, ok := k.PublicKey.(*ecdsa.PublicKey)
		if !ok || pub == nil || pub.Curve != elliptic.P256() || len(sig) != 64 {
			return false
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		digest := sha256.Sum256(signingInput)
		return ecdsa.Verify(pub, digest[:], r, s)
	case AlgES384:
		pub, ok := k.PublicKey.(*ecdsa.PublicKey)
		if !ok || pub == nil || pub.Curve != elliptic.P384() || len(sig) != 96 {
			return false
		}
		r := new(big.Int).SetBytes(sig[:48])
		s := new(big.Int).SetBytes(sig[48:])
		digest := sha512.Sum384(signingInput)
		return ecdsa.Verify(pub, digest[:], r, s)
	case AlgRS256:
		pub, ok := k.PublicKey.(*rsa.PublicKey)
		if !ok || pub == nil {
			return false
		}
		digest := sha256.Sum256(signingInput)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig) == nil
	case AlgPS256:
		pub, ok := k.PublicKey.(*rsa.PublicKey)
		if !ok || pub == nil {
			return false
		}
		digest := sha256.Sum256(signingInput)
		return rsa.VerifyPSS(pub, crypto.SHA256, digest[:], sig, &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthEqualsHash,
			Hash:       crypto.SHA256,
		}) == nil
	default:
		return false
	}
}

// JWK represents an RFC 7517 JSON Web Key for public key distribution.
type JWK struct {
	Kty string `json:"kty"`           // "OKP", "EC", or "RSA"
	Use string `json:"use,omitempty"` // "sig"
	Alg string `json:"alg,omitempty"` // "EdDSA", "ES256", "ES384", "RS256", "PS256"
	KID string `json:"kid,omitempty"`
	Crv string `json:"crv,omitempty"` // "Ed25519", "P-256", "P-384"
	X   string `json:"x,omitempty"`   // Base64URL coordinate / Ed25519 public key
	Y   string `json:"y,omitempty"`   // Base64URL Y coordinate for EC
	N   string `json:"n,omitempty"`   // Base64URL modulus for RSA
	E   string `json:"e,omitempty"`   // Base64URL public exponent for RSA
}

// Thumbprint computes the RFC 7638 JWK SHA-256 Thumbprint (base64url encoded) suitable for DPoP / cnf.jkt.
func (jwk JWK) Thumbprint() (string, error) {
	var canonical string
	switch jwk.Kty {
	case "OKP":
		canonical = fmt.Sprintf(`{"crv":%q,"kty":"OKP","x":%q}`, jwk.Crv, jwk.X)
	case "EC":
		canonical = fmt.Sprintf(`{"crv":%q,"kty":"EC","x":%q,"y":%q}`, jwk.Crv, jwk.X, jwk.Y)
	case "RSA":
		canonical = fmt.Sprintf(`{"e":%q,"kty":"RSA","n":%q}`, jwk.E, jwk.N)
	default:
		return "", errors.New("security: unsupported JWK kty for thumbprint")
	}
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// PublicJWK exports the asymmetric public key of k as an RFC 7517 JWK.
// Symmetric HMAC keys return an error so secret material is never exported in a JWKS.
func (k JWTKey) PublicJWK() (JWK, error) {
	switch k.Alg {
	case AlgEdDSA:
		pub, ok := k.PublicKey.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return JWK{}, errors.New("security: invalid EdDSA public key")
		}
		return JWK{
			Kty: "OKP",
			Use: "sig",
			Alg: string(k.Alg),
			KID: k.KID,
			Crv: "Ed25519",
			X:   base64.RawURLEncoding.EncodeToString(pub),
		}, nil
	case AlgES256, AlgES384:
		pub, ok := k.PublicKey.(*ecdsa.PublicKey)
		if !ok || pub == nil {
			return JWK{}, errors.New("security: invalid ECDSA public key")
		}
		coordLen := 32
		crv := "P-256"
		if k.Alg == AlgES384 {
			coordLen = 48
			crv = "P-384"
		}
		xBytes := make([]byte, coordLen)
		yBytes := make([]byte, coordLen)
		pub.X.FillBytes(xBytes)
		pub.Y.FillBytes(yBytes)
		return JWK{
			Kty: "EC",
			Use: "sig",
			Alg: string(k.Alg),
			KID: k.KID,
			Crv: crv,
			X:   base64.RawURLEncoding.EncodeToString(xBytes),
			Y:   base64.RawURLEncoding.EncodeToString(yBytes),
		}, nil
	case AlgRS256, AlgPS256:
		pub, ok := k.PublicKey.(*rsa.PublicKey)
		if !ok || pub == nil {
			return JWK{}, errors.New("security: invalid RSA public key")
		}
		eBytes := big.NewInt(int64(pub.E)).Bytes()
		return JWK{
			Kty: "RSA",
			Use: "sig",
			Alg: string(k.Alg),
			KID: k.KID,
			N:   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(eBytes),
		}, nil
	default:
		return JWK{}, errors.New("security: symmetric keys cannot be exported as public JWK")
	}
}

// ToJWTKey parses an RFC 7517 public JWK into a verification-ready JWTKey.
func (jwk JWK) ToJWTKey() (JWTKey, error) {
	switch jwk.Kty {
	case "OKP":
		if jwk.Crv != "Ed25519" {
			return JWTKey{}, fmt.Errorf("%w: unsupported OKP curve %q", ErrUnsupportedAlgorithm, jwk.Crv)
		}
		rawX, err := base64.RawURLEncoding.DecodeString(jwk.X)
		if err != nil || len(rawX) != ed25519.PublicKeySize {
			return JWTKey{}, errors.New("security: invalid Ed25519 JWK x coordinate")
		}
		return NewEdDSAKey(jwk.KID, nil, ed25519.PublicKey(rawX))
	case "EC":
		rawX, err1 := base64.RawURLEncoding.DecodeString(jwk.X)
		rawY, err2 := base64.RawURLEncoding.DecodeString(jwk.Y)
		if err1 != nil || err2 != nil {
			return JWTKey{}, errors.New("security: invalid EC JWK coordinates")
		}
		var curve elliptic.Curve
		var alg JWTAlgorithm
		switch jwk.Crv {
		case "P-256":
			curve = elliptic.P256()
			alg = AlgES256
		case "P-384":
			curve = elliptic.P384()
			alg = AlgES384
		default:
			return JWTKey{}, fmt.Errorf("%w: unsupported EC curve %q", ErrUnsupportedAlgorithm, jwk.Crv)
		}
		x := new(big.Int).SetBytes(rawX)
		y := new(big.Int).SetBytes(rawY)
		if !curve.IsOnCurve(x, y) {
			return JWTKey{}, errors.New("security: EC JWK point is not on curve")
		}
		return NewECDSAKey(jwk.KID, alg, nil, &ecdsa.PublicKey{Curve: curve, X: x, Y: y})
	case "RSA":
		rawN, err1 := base64.RawURLEncoding.DecodeString(jwk.N)
		rawE, err2 := base64.RawURLEncoding.DecodeString(jwk.E)
		if err1 != nil || err2 != nil || len(rawN) == 0 || len(rawE) == 0 {
			return JWTKey{}, errors.New("security: invalid RSA JWK parameters")
		}
		eInt := 0
		for _, b := range rawE {
			eInt = (eInt << 8) | int(b)
		}
		alg := JWTAlgorithm(jwk.Alg)
		if alg == "" {
			alg = AlgRS256
		}
		pub := &rsa.PublicKey{
			N: new(big.Int).SetBytes(rawN),
			E: eInt,
		}
		return NewRSAKey(jwk.KID, alg, nil, pub)
	default:
		return JWTKey{}, fmt.Errorf("%w: unsupported JWK kty %q", ErrUnsupportedAlgorithm, jwk.Kty)
	}
}

// JWKS represents an RFC 7517 JSON Web Key Set document.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// KeyRing manages an active primary signing key and any number of verification keys
// indexed by KID for zero-downtime key rotation.
type KeyRing struct {
	mu          sync.RWMutex
	primary     JWTKey
	byKID       map[string]JWTKey
	byHeaderB64 map[string]JWTKey
	order       []JWTKey
}

// NewKeyRing creates a KeyRing with primary as the active signing key and optional fallback verification keys.
func NewKeyRing(primary JWTKey, fallbacks ...JWTKey) *KeyRing {
	kr := &KeyRing{
		primary:     primary,
		byKID:       make(map[string]JWTKey, 1+len(fallbacks)),
		byHeaderB64: make(map[string]JWTKey, 1+len(fallbacks)),
	}
	kr.addLocked(primary)
	for _, fb := range fallbacks {
		kr.addLocked(fb)
	}
	return kr
}

func (kr *KeyRing) addLocked(k JWTKey) {
	if k.headerB64 == "" && k.Alg != "" {
		k.headerB64 = encodeHeaderB64(JWTHeader{Alg: string(k.Alg), Typ: "JWT", KID: k.KID})
	}
	if k.KID != "" {
		kr.byKID[k.KID] = k
	}
	if k.headerB64 != "" {
		kr.byHeaderB64[k.headerB64] = k
	}
	for i, existing := range kr.order {
		if existing.KID != "" && existing.KID == k.KID {
			kr.order[i] = k
			return
		}
	}
	kr.order = append(kr.order, k)
}

// RotatePrimary promotes newPrimary to the active signing key while retaining the previous primary key
// in the keyring for zero-downtime verification of in-flight tokens.
func (kr *KeyRing) RotatePrimary(newPrimary JWTKey) {
	kr.mu.Lock()
	defer kr.mu.Unlock()
	if newPrimary.headerB64 == "" && newPrimary.Alg != "" {
		newPrimary.headerB64 = encodeHeaderB64(JWTHeader{Alg: string(newPrimary.Alg), Typ: "JWT", KID: newPrimary.KID})
	}
	kr.primary = newPrimary
	kr.addLocked(newPrimary)
}

// AddKey registers an additional verification key in the KeyRing.
func (kr *KeyRing) AddKey(k JWTKey) {
	kr.mu.Lock()
	defer kr.mu.Unlock()
	kr.addLocked(k)
}

// RemoveKey removes a key by KID from the KeyRing.
func (kr *KeyRing) RemoveKey(kid string) {
	kr.mu.Lock()
	defer kr.mu.Unlock()
	if existing, ok := kr.byKID[kid]; ok && existing.headerB64 != "" {
		delete(kr.byHeaderB64, existing.headerB64)
	}
	delete(kr.byKID, kid)
	filtered := kr.order[:0]
	for _, k := range kr.order {
		if k.KID != kid {
			filtered = append(filtered, k)
		}
	}
	kr.order = filtered
}

// Primary returns the current primary signing key.
func (kr *KeyRing) Primary() JWTKey {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.primary
}

// ExportJWKS exports all asymmetric public keys in the KeyRing as an RFC 7517 JWKS.
func (kr *KeyRing) ExportJWKS() JWKS {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	out := JWKS{Keys: make([]JWK, 0, len(kr.order))}
	for _, k := range kr.order {
		if jwk, err := k.PublicJWK(); err == nil {
			out.Keys = append(out.Keys, jwk)
		}
	}
	return out
}

// ImportJWKS parses an RFC 7517 JWKS JSON payload and adds all valid public keys to the KeyRing.
func (kr *KeyRing) ImportJWKS(rawJSON []byte) (int, error) {
	var set JWKS
	if err := json.Unmarshal(rawJSON, &set); err != nil {
		return 0, fmt.Errorf("security: parse JWKS: %w", err)
	}
	added := 0
	for _, jwk := range set.Keys {
		k, err := jwk.ToJWTKey()
		if err != nil {
			continue
		}
		kr.AddKey(k)
		added++
	}
	return added, nil
}

// JWKSHandler returns an http.Handler serving the RFC 7517 JSON Web Key Set (`/.well-known/jwks.json`)
// with automatic SHA-256 ETag and Cache-Control headers.
func (kr *KeyRing) JWKSHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		payload, err := json.Marshal(kr.ExportJWKS())
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		sum := sha256.Sum256(payload)
		etag := `"` + hex.EncodeToString(sum[:16]) + `"`
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("ETag", etag)
		if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(payload)
		}
	})
}

// ============================================================================
// Pillar 2: Generic SignJWT[T], VerifyJWT[T], Encrypted JWT & Claim Validation
// ============================================================================

// VerifyOptions configures RFC 7519 claim and algorithm validation rules.
type VerifyOptions struct {
	Now               func() time.Time
	Leeway            time.Duration
	Issuer            string
	Audience          string
	Subject           string
	RequiredTokenUse  string
	RequiredScopes    []string
	RequiredRoles     []string
	MaxTokenAge       time.Duration
	AllowedAlgorithms []JWTAlgorithm
	ExpectedJKT       string     // Optional RFC 9449 DPoP / cnf.jkt thumbprint binding
	PayloadCipher     *AESCipher // Optional cipher to decrypt JWT+AEAD sealed claims
	RevocationChecker func(*RegisteredClaims) error
}

// SignJWT signs claims of any JSON-serializable type T using key and returns a compact RFC 7519 JWT string.
func SignJWT[T any](claims T, key JWTKey) (string, error) {
	return signJWTWithCipher(claims, key, nil)
}

// SealJWT encrypts the JSON-encoded claims payload with AES-256-GCM (using the JWS header as AAD)
// and signs the resulting envelope with key (`typ: "JWT+AEAD"`, `enc: "A256GCM"`).
func SealJWT[T any](claims T, key JWTKey, cipher *AESCipher) (string, error) {
	if cipher == nil {
		return "", errors.New("security: SealJWT requires a non-nil *AESCipher")
	}
	return signJWTWithCipher(claims, key, cipher)
}

func signJWTWithCipher[T any](claims T, key JWTKey, cipher *AESCipher) (string, error) {
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("security: marshal JWT claims: %w", err)
	}

	if cipher == nil && key.Alg == AlgHS256 && len(key.Secret) > 0 {
		hdrB64 := key.headerB64
		if hdrB64 == "" {
			hdrB64 = encodeHeaderB64(JWTHeader{
				Alg: string(key.Alg),
				Typ: "JWT",
				KID: key.KID,
			})
		}
		pLen := base64.RawURLEncoding.EncodedLen(len(payloadJSON))
		sigInLen := len(hdrB64) + 1 + pLen
		const sigLen = 43
		buf := make([]byte, sigInLen+1+sigLen)
		copy(buf, hdrB64)
		buf[len(hdrB64)] = '.'
		base64.RawURLEncoding.Encode(buf[len(hdrB64)+1:sigInLen], payloadJSON)
		buf[sigInLen] = '.'
		var sum [32]byte
		if key.fastHS256 != nil {
			sum = key.fastHS256.sumBytes(buf[:sigInLen])
		} else {
			fk := newFastHMACKey(key.Secret)
			sum = fk.sumBytes(buf[:sigInLen])
		}
		base64.RawURLEncoding.Encode(buf[sigInLen+1:], sum[:])
		return string(buf), nil
	}

	var hdrB64 string
	var payloadB64 string
	if cipher != nil {
		hdrB64 = encodeHeaderB64(JWTHeader{
			Alg: string(key.Alg),
			Typ: "JWT+AEAD",
			KID: key.KID,
			Enc: "A256GCM",
		})
		sealed, err := cipher.Seal(payloadJSON, []byte(hdrB64))
		if err != nil {
			return "", fmt.Errorf("security: seal encrypted JWT payload: %w", err)
		}
		payloadB64 = sealed
	} else {
		hdrB64 = key.headerB64
		if hdrB64 == "" {
			hdrB64 = encodeHeaderB64(JWTHeader{
				Alg: string(key.Alg),
				Typ: "JWT",
				KID: key.KID,
			})
		}
		payloadB64 = base64.RawURLEncoding.EncodeToString(payloadJSON)
	}

	signingInputLen := len(hdrB64) + 1 + len(payloadB64)
	signingInput := make([]byte, signingInputLen)
	copy(signingInput, hdrB64)
	signingInput[len(hdrB64)] = '.'
	copy(signingInput[len(hdrB64)+1:], payloadB64)

	sig, err := key.signRaw(signingInput)
	if err != nil {
		return "", err
	}
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)

	var out strings.Builder
	out.Grow(signingInputLen + 1 + len(sigB64))
	out.Write(signingInput)
	out.WriteByte('.')
	out.WriteString(sigB64)
	return out.String(), nil
}

// VerifyJWT verifies the cryptographic signature of token against ring, validates algorithm constraints,
// decodes the payload into T, and validates RFC 7519 registered claims according to opts.
func VerifyJWT[T any](token string, ring *KeyRing, opts VerifyOptions) (*T, JWTHeader, error) {
	var zeroHdr JWTHeader
	if ring == nil {
		return nil, zeroHdr, ErrInvalidToken
	}

	dot1 := strings.IndexByte(token, '.')
	if dot1 <= 0 {
		return nil, zeroHdr, ErrInvalidToken
	}
	rest := token[dot1+1:]
	dot2Rel := strings.IndexByte(rest, '.')
	if dot2Rel <= 0 || dot2Rel == len(rest)-1 {
		return nil, zeroHdr, ErrInvalidToken
	}
	dot2 := dot1 + 1 + dot2Rel
	if strings.IndexByte(token[dot2+1:], '.') >= 0 {
		return nil, zeroHdr, ErrInvalidToken
	}

	hdrB64 := token[:dot1]
	payloadB64 := token[dot1+1 : dot2]
	sigB64 := token[dot2+1:]

	var sigBuf [512]byte
	var sig []byte
	if maxSigLen := base64.RawURLEncoding.DecodedLen(len(sigB64)); maxSigLen <= len(sigBuf) {
		n, err := base64.RawURLEncoding.Decode(sigBuf[:], []byte(sigB64))
		if err != nil {
			return nil, zeroHdr, ErrInvalidToken
		}
		sig = sigBuf[:n]
	} else {
		var err error
		sig, err = base64.RawURLEncoding.DecodeString(sigB64)
		if err != nil {
			return nil, zeroHdr, ErrInvalidToken
		}
	}
	signingInputStr := token[:dot2]

	var hdr JWTHeader
	verified := false

	ring.mu.RLock()
	if fastKey, ok := ring.byHeaderB64[hdrB64]; ok {
		hdr = JWTHeader{Alg: string(fastKey.Alg), Typ: "JWT", KID: fastKey.KID}
		if len(opts.AllowedAlgorithms) > 0 && !slices.Contains(opts.AllowedAlgorithms, fastKey.Alg) {
			ring.mu.RUnlock()
			return nil, hdr, ErrUnsupportedAlgorithm
		}
		if fastKey.Alg == AlgHS256 && fastKey.fastHS256 != nil {
			verified = fastKey.fastHS256.verifyString(signingInputStr, sig)
		} else {
			verified = fastKey.verifyRaw([]byte(signingInputStr), sig)
		}
		ring.mu.RUnlock()
	} else {
		ring.mu.RUnlock()
		signingInput := []byte(signingInputStr)
		hdrJSON, err := base64.RawURLEncoding.DecodeString(hdrB64)
		if err != nil {
			return nil, zeroHdr, ErrInvalidToken
		}
		if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
			return nil, zeroHdr, ErrInvalidToken
		}
		if hdr.Alg == "" || strings.EqualFold(hdr.Alg, "none") {
			return nil, hdr, ErrUnsupportedAlgorithm
		}
		alg := JWTAlgorithm(hdr.Alg)
		if len(opts.AllowedAlgorithms) > 0 && !slices.Contains(opts.AllowedAlgorithms, alg) {
			return nil, hdr, ErrUnsupportedAlgorithm
		}
		ring.mu.RLock()
		if hdr.KID != "" {
			if k, ok := ring.byKID[hdr.KID]; ok {
				if k.Alg != alg {
					ring.mu.RUnlock()
					return nil, hdr, ErrUnsupportedAlgorithm
				}
				verified = k.verifyRaw(signingInput, sig)
			}
		} else {
			for _, k := range ring.order {
				if k.Alg == alg && k.verifyRaw(signingInput, sig) {
					verified = true
					break
				}
			}
		}
		ring.mu.RUnlock()
	}

	if !verified {
		return nil, hdr, ErrInvalidToken
	}

	var payloadBuf [1024]byte
	var payloadJSON []byte
	if hdr.Enc != "" || hdr.Typ == "JWT+AEAD" {
		if hdr.Enc != "A256GCM" || opts.PayloadCipher == nil {
			return nil, hdr, ErrInvalidToken
		}
		decrypted, err := opts.PayloadCipher.Open(payloadB64, []byte(hdrB64))
		if err != nil {
			return nil, hdr, ErrInvalidToken
		}
		payloadJSON = decrypted
	} else {
		if opts.PayloadCipher != nil && hdr.Typ != "JWT" {
			return nil, hdr, ErrInvalidToken
		}
		if maxPlLen := base64.RawURLEncoding.DecodedLen(len(payloadB64)); maxPlLen <= len(payloadBuf) {
			n, err := base64.RawURLEncoding.Decode(payloadBuf[:], []byte(payloadB64))
			if err != nil {
				return nil, hdr, ErrInvalidToken
			}
			payloadJSON = payloadBuf[:n]
		} else {
			decoded, err := base64.RawURLEncoding.DecodeString(payloadB64)
			if err != nil {
				return nil, hdr, ErrInvalidToken
			}
			payloadJSON = decoded
		}
	}

	var claims T
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, hdr, ErrInvalidToken
	}

	var reg *RegisteredClaims
	if carrier, ok := any(&claims).(ClaimsCarrier); ok {
		reg = carrier.GetRegisteredClaims()
	} else {
		var parsedReg RegisteredClaims
		if err := json.Unmarshal(payloadJSON, &parsedReg); err == nil {
			reg = &parsedReg
		}
	}

	if reg != nil {
		if err := validateRegisteredClaims(reg, opts); err != nil {
			return nil, hdr, err
		}
	}

	return &claims, hdr, nil
}

// OpenJWT verifies and decrypts a sealed JWT+AEAD token created by SealJWT.
func OpenJWT[T any](token string, ring *KeyRing, cipher *AESCipher, opts VerifyOptions) (*T, JWTHeader, error) {
	opts.PayloadCipher = cipher
	return VerifyJWT[T](token, ring, opts)
}

// ParseUnverifiedJWT decodes the header and claims of token WITHOUT verifying its signature.
// Useful only for pre-inspection (e.g., reading issuer/kid before selecting a KeyRing).
func ParseUnverifiedJWT[T any](token string) (*T, JWTHeader, error) {
	var zeroHdr JWTHeader
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, zeroHdr, ErrInvalidToken
	}
	hdrJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, zeroHdr, ErrInvalidToken
	}
	var hdr JWTHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		return nil, zeroHdr, ErrInvalidToken
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, hdr, ErrInvalidToken
	}
	var claims T
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, hdr, ErrInvalidToken
	}
	return &claims, hdr, nil
}

func validateRegisteredClaims(rc *RegisteredClaims, opts VerifyOptions) error {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()
	nowUnix := now.Unix()
	leewaySec := int64(opts.Leeway / time.Second)
	if leewaySec < 0 {
		leewaySec = 0
	}

	if rc.ExpiresAt > 0 && nowUnix > rc.ExpiresAt+leewaySec {
		return ErrTokenExpired
	}
	if rc.NotBefore > 0 && nowUnix < rc.NotBefore-leewaySec {
		return ErrTokenNotValidYet
	}
	if opts.MaxTokenAge > 0 && rc.IssuedAt > 0 {
		maxAgeSec := int64(opts.MaxTokenAge / time.Second)
		if nowUnix-rc.IssuedAt > maxAgeSec+leewaySec {
			return ErrTokenExpired
		}
	}
	if opts.Issuer != "" && rc.Issuer != opts.Issuer {
		return ErrInvalidIssuer
	}
	if opts.Subject != "" && rc.Subject != opts.Subject {
		return ErrInvalidToken
	}
	if opts.Audience != "" && !rc.Audience.Contains(opts.Audience) {
		return ErrInvalidAudience
	}
	if opts.RequiredTokenUse != "" && rc.TokenUse != opts.RequiredTokenUse {
		return ErrInvalidToken
	}
	if opts.ExpectedJKT != "" {
		if rc.Confirmation == nil || subtle.ConstantTimeCompare([]byte(rc.Confirmation.JKT), []byte(opts.ExpectedJKT)) != 1 {
			return ErrInvalidToken
		}
	}
	for _, reqScope := range opts.RequiredScopes {
		if !rc.HasScope(reqScope) {
			return ErrInsufficientScope
		}
	}
	for _, reqRole := range opts.RequiredRoles {
		if !rc.HasRole(reqRole) {
			return ErrForbidden
		}
	}
	if opts.RevocationChecker != nil {
		if err := opts.RevocationChecker(rc); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// Pillar 4: JWTManager, Access/Refresh Token Pair Rotation, Reuse Detection,
//           Revocation Store & HTTP Bearer / Cookie Guard Middleware
// ============================================================================

// TokenPair holds an issued Access JWT and Refresh JWT along with their metadata.
type TokenPair struct {
	AccessToken      string    `json:"access_token"`
	RefreshToken     string    `json:"refresh_token"`
	TokenType        string    `json:"token_type"`
	ExpiresIn        int64     `json:"expires_in"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	AccessJTI        string    `json:"access_jti"`
	RefreshJTI       string    `json:"refresh_jti"`
	FamilyID         string    `json:"family_id"`
}

// JWTManagerOptions configures a full-lifecycle JWTManager.
type JWTManagerOptions struct {
	KeyRing           *KeyRing
	Issuer            string
	Audience          string
	AccessTTL         time.Duration
	RefreshTTL        time.Duration
	Leeway            time.Duration
	AllowedAlgorithms []JWTAlgorithm
	PayloadCipher     *AESCipher
	MaxTrackedTokens  int
	Now               func() time.Time
}

type refreshFamilyState struct {
	subject      string
	principal    Principal
	scopes       []string
	activeJTI    string
	consumedJTIs map[string]bool
	revoked      bool
	expiresAt    int64
}

// JWTStats reports live operational metrics from JWTManager.
type JWTStats struct {
	IssuedPairs     uint64
	RefreshedPairs  uint64
	VerifiedTokens  uint64
	RejectedTokens  uint64
	RevokedJTIs     int
	RevokedFamilies int
	ReuseDetections uint64
}

// JWTManager coordinates JWT signing, KeyRing rotation, Access+Refresh token pair issuance,
// OAuth 2.1 refresh token reuse detection, JTI/Family/Subject revocation, and HTTP middleware.
type JWTManager struct {
	ring              *KeyRing
	issuer            string
	audience          string
	accessTTL         time.Duration
	refreshTTL        time.Duration
	leeway            time.Duration
	allowedAlgorithms []JWTAlgorithm
	payloadCipher     *AESCipher
	maxTracked        int
	nowFn             func() time.Time

	mu              sync.RWMutex
	revokedJTIs     map[string]int64 // jti -> expiresAt unix
	revokedSubjects map[string]int64 // sub -> revokedBefore unix
	families        map[string]*refreshFamilyState

	issuedPairs     atomic.Uint64
	refreshedPairs  atomic.Uint64
	verifiedTokens  atomic.Uint64
	rejectedTokens  atomic.Uint64
	reuseDetections atomic.Uint64
}

// NewJWTManager initializes a JWTManager from opts.
func NewJWTManager(opts JWTManagerOptions) (*JWTManager, error) {
	if opts.KeyRing == nil {
		return nil, errors.New("security: JWTManager requires a non-nil KeyRing")
	}
	issuer := strings.TrimSpace(opts.Issuer)
	if issuer == "" {
		issuer = "rawgo.local"
	}
	accessTTL := opts.AccessTTL
	if accessTTL <= 0 {
		accessTTL = 15 * time.Minute
	}
	refreshTTL := opts.RefreshTTL
	if refreshTTL <= 0 {
		refreshTTL = 7 * 24 * time.Hour
	}
	maxTracked := opts.MaxTrackedTokens
	if maxTracked <= 0 {
		maxTracked = 16384
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &JWTManager{
		ring:              opts.KeyRing,
		issuer:            issuer,
		audience:          strings.TrimSpace(opts.Audience),
		accessTTL:         accessTTL,
		refreshTTL:        refreshTTL,
		leeway:            opts.Leeway,
		allowedAlgorithms: append([]JWTAlgorithm(nil), opts.AllowedAlgorithms...),
		payloadCipher:     opts.PayloadCipher,
		maxTracked:        maxTracked,
		nowFn:             nowFn,
		revokedJTIs:       make(map[string]int64),
		revokedSubjects:   make(map[string]int64),
		families:          make(map[string]*refreshFamilyState),
	}, nil
}

// KeyRing returns the underlying KeyRing managed by m.
func (m *JWTManager) KeyRing() *KeyRing {
	return m.ring
}

// JWKSHandler returns an http.Handler serving `/.well-known/jwks.json` for m's KeyRing.
func (m *JWTManager) JWKSHandler() http.Handler {
	return m.ring.JWKSHandler()
}

func generateTokenID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

// SignRegistered signs RegisteredClaims with the manager's active primary key (and optional payload cipher).
func (m *JWTManager) SignRegistered(claims RegisteredClaims) (string, error) {
	now := m.nowFn().UTC()
	if claims.Issuer == "" {
		claims.Issuer = m.issuer
	}
	if len(claims.Audience) == 0 && m.audience != "" {
		claims.Audience = ClaimStrings{m.audience}
	}
	if claims.IssuedAt == 0 {
		claims.IssuedAt = now.Unix()
	}
	if claims.ExpiresAt == 0 {
		claims.ExpiresAt = now.Add(m.accessTTL).Unix()
	}
	if claims.ID == "" {
		id, err := generateTokenID("jti")
		if err != nil {
			return "", err
		}
		claims.ID = id
	}
	return signJWTWithCipher(claims, m.ring.Primary(), m.payloadCipher)
}

// VerifyRegistered verifies token and returns its validated RegisteredClaims and JWTHeader.
func (m *JWTManager) VerifyRegistered(token string) (*RegisteredClaims, JWTHeader, error) {
	claims, hdr, err := VerifyJWT[RegisteredClaims](token, m.ring, m.defaultVerifyOptions(""))
	if err != nil {
		m.rejectedTokens.Add(1)
		return nil, hdr, err
	}
	m.verifiedTokens.Add(1)
	return claims, hdr, nil
}

// IssueTokenPair issues a signed Access JWT and Refresh JWT bound to a new rotation FamilyID.
func (m *JWTManager) IssueTokenPair(p *Principal, scopes []string) (TokenPair, error) {
	if p == nil || strings.TrimSpace(p.ID) == "" {
		return TokenPair{}, errors.New("security: principal ID is required to issue token pair")
	}
	familyID, err := generateTokenID("fam")
	if err != nil {
		return TokenPair{}, err
	}
	pair, err := m.issuePairForFamily(p, scopes, familyID)
	if err != nil {
		return TokenPair{}, err
	}

	m.mu.Lock()
	m.pruneExpiredLocked(m.nowFn().UTC().Unix())
	m.families[familyID] = &refreshFamilyState{
		subject:      p.ID,
		principal:    clonePrincipal(*p),
		scopes:       append([]string(nil), scopes...),
		activeJTI:    pair.RefreshJTI,
		consumedJTIs: make(map[string]bool),
		expiresAt:    pair.RefreshExpiresAt.Unix(),
	}
	m.mu.Unlock()

	m.issuedPairs.Add(1)
	return pair, nil
}

func (m *JWTManager) issuePairForFamily(p *Principal, scopes []string, familyID string) (TokenPair, error) {
	now := m.nowFn().UTC()
	accessExp := now.Add(m.accessTTL)
	refreshExp := now.Add(m.refreshTTL)

	accessJTI, err := generateTokenID("at")
	if err != nil {
		return TokenPair{}, err
	}
	refreshJTI, err := generateTokenID("rt")
	if err != nil {
		return TokenPair{}, err
	}

	var aud ClaimStrings
	if m.audience != "" {
		aud = ClaimStrings{m.audience}
	}

	accessClaims := RegisteredClaims{
		Issuer:     m.issuer,
		Subject:    p.ID,
		Audience:   aud,
		IssuedAt:   now.Unix(),
		NotBefore:  now.Unix(),
		ExpiresAt:  accessExp.Unix(),
		ID:         accessJTI,
		TokenUse:   "access",
		FamilyID:   familyID,
		Username:   p.Username,
		Email:      p.Email,
		Roles:      append([]string(nil), p.Roles...),
		Scopes:     append([]string(nil), scopes...),
		Attributes: cloneStringMap(p.Attributes),
	}
	refreshClaims := RegisteredClaims{
		Issuer:    m.issuer,
		Subject:   p.ID,
		Audience:  aud,
		IssuedAt:  now.Unix(),
		NotBefore: now.Unix(),
		ExpiresAt: refreshExp.Unix(),
		ID:        refreshJTI,
		TokenUse:  "refresh",
		FamilyID:  familyID,
		Username:  p.Username,
		Email:     p.Email,
		Roles:     append([]string(nil), p.Roles...),
		Scopes:    append([]string(nil), scopes...),
	}

	primaryKey := m.ring.Primary()
	accessToken, err := signJWTWithCipher(accessClaims, primaryKey, m.payloadCipher)
	if err != nil {
		return TokenPair{}, err
	}
	refreshToken, err := signJWTWithCipher(refreshClaims, primaryKey, m.payloadCipher)
	if err != nil {
		return TokenPair{}, err
	}

	return TokenPair{
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		TokenType:        "Bearer",
		ExpiresIn:        int64(m.accessTTL / time.Second),
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
		AccessJTI:        accessJTI,
		RefreshJTI:       refreshJTI,
		FamilyID:         familyID,
	}, nil
}

// RefreshTokenPair validates refreshToken, checks for refresh token replay/reuse (revoking the entire
// token family on reuse), marks the refresh JTI as consumed, and issues a fresh TokenPair.
func (m *JWTManager) RefreshTokenPair(refreshToken string) (TokenPair, error) {
	opts := m.defaultVerifyOptions("refresh")
	opts.RevocationChecker = nil // Family & JTI revocation/reuse are inspected atomically below
	claims, _, err := VerifyJWT[RegisteredClaims](refreshToken, m.ring, opts)
	if err != nil {
		m.rejectedTokens.Add(1)
		return TokenPair{}, err
	}
	if claims.FamilyID == "" || claims.ID == "" {
		m.rejectedTokens.Add(1)
		return TokenPair{}, ErrInvalidToken
	}

	m.mu.Lock()
	if claims.Subject != "" {
		if cutoff, ok := m.revokedSubjects[claims.Subject]; ok && claims.IssuedAt <= cutoff {
			m.mu.Unlock()
			m.rejectedTokens.Add(1)
			return TokenPair{}, ErrTokenRevoked
		}
	}
	fam, ok := m.families[claims.FamilyID]
	if !ok {
		m.mu.Unlock()
		m.rejectedTokens.Add(1)
		return TokenPair{}, ErrTokenRevoked
	}
	if fam.revoked {
		m.mu.Unlock()
		m.rejectedTokens.Add(1)
		return TokenPair{}, ErrTokenRevoked
	}
	// Detect refresh token reuse: if this JTI was already rotated/consumed or does not match activeJTI,
	// immediately revoke the entire token family!
	if fam.consumedJTIs[claims.ID] || fam.activeJTI != claims.ID {
		fam.revoked = true
		m.reuseDetections.Add(1)
		m.rejectedTokens.Add(1)
		m.mu.Unlock()
		return TokenPair{}, ErrRefreshTokenReused
	}
	if _, explicitlyRevoked := m.revokedJTIs[claims.ID]; explicitlyRevoked {
		m.mu.Unlock()
		m.rejectedTokens.Add(1)
		return TokenPair{}, ErrTokenRevoked
	}

	principalCopy := clonePrincipal(fam.principal)
	scopesCopy := append([]string(nil), fam.scopes...)
	m.mu.Unlock()

	newPair, err := m.issuePairForFamily(&principalCopy, scopesCopy, claims.FamilyID)
	if err != nil {
		return TokenPair{}, err
	}

	m.mu.Lock()
	if famNow, exists := m.families[claims.FamilyID]; exists && !famNow.revoked {
		famNow.consumedJTIs[claims.ID] = true
		famNow.activeJTI = newPair.RefreshJTI
		famNow.expiresAt = newPair.RefreshExpiresAt.Unix()
		m.revokedJTIs[claims.ID] = claims.ExpiresAt
	} else {
		m.mu.Unlock()
		return TokenPair{}, ErrTokenRevoked
	}
	m.mu.Unlock()

	m.refreshedPairs.Add(1)
	return newPair, nil
}

// RevokeJTI immediately revokes a specific token ID until its expiration timestamp.
func (m *JWTManager) RevokeJTI(jti string, expiresAt time.Time) {
	jti = strings.TrimSpace(jti)
	if jti == "" {
		return
	}
	exp := expiresAt.UTC().Unix()
	if exp <= 0 {
		exp = m.nowFn().UTC().Add(m.refreshTTL).Unix()
	}
	m.mu.Lock()
	m.pruneExpiredLocked(m.nowFn().UTC().Unix())
	m.revokedJTIs[jti] = exp
	m.mu.Unlock()
}

// RevokeFamily immediately revokes all access and refresh tokens belonging to familyID.
func (m *JWTManager) RevokeFamily(familyID string) {
	familyID = strings.TrimSpace(familyID)
	if familyID == "" {
		return
	}
	m.mu.Lock()
	if fam, ok := m.families[familyID]; ok {
		fam.revoked = true
	} else {
		m.families[familyID] = &refreshFamilyState{
			revoked:   true,
			expiresAt: m.nowFn().UTC().Add(m.refreshTTL).Unix(),
		}
	}
	m.mu.Unlock()
}

// RevokeSubjectBefore revokes all tokens for subject issued at or before cutoff.
func (m *JWTManager) RevokeSubjectBefore(subject string, cutoff time.Time) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return
	}
	m.mu.Lock()
	m.revokedSubjects[subject] = cutoff.UTC().Unix()
	for _, fam := range m.families {
		if fam.subject == subject {
			fam.revoked = true
		}
	}
	m.mu.Unlock()
}

// checkRevocation verifies that rc has not been revoked by JTI, FamilyID, or Subject.
func (m *JWTManager) checkRevocation(rc *RegisteredClaims) error {
	if rc == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	if rc.ID != "" {
		if _, revoked := m.revokedJTIs[rc.ID]; revoked {
			return ErrTokenRevoked
		}
	}
	if rc.FamilyID != "" {
		if fam, ok := m.families[rc.FamilyID]; ok && fam.revoked {
			return ErrTokenRevoked
		}
	}
	if rc.Subject != "" {
		if cutoff, ok := m.revokedSubjects[rc.Subject]; ok && rc.IssuedAt <= cutoff {
			return ErrTokenRevoked
		}
	}
	return nil
}

func (m *JWTManager) defaultVerifyOptions(requiredUse string) VerifyOptions {
	return VerifyOptions{
		Now:               m.nowFn,
		Leeway:            m.leeway,
		Issuer:            m.issuer,
		Audience:          m.audience,
		RequiredTokenUse:  requiredUse,
		AllowedAlgorithms: m.allowedAlgorithms,
		PayloadCipher:     m.payloadCipher,
		RevocationChecker: m.checkRevocation,
	}
}

func (m *JWTManager) pruneExpiredLocked(nowUnix int64) {
	if len(m.revokedJTIs) >= m.maxTracked {
		for k, exp := range m.revokedJTIs {
			if nowUnix > exp {
				delete(m.revokedJTIs, k)
			}
		}
	}
	if len(m.families) >= m.maxTracked {
		for fid, fam := range m.families {
			if nowUnix > fam.expiresAt {
				delete(m.families, fid)
			}
		}
	}
}

// Stats returns a live snapshot of JWTManager operational counters.
func (m *JWTManager) Stats() JWTStats {
	m.mu.RLock()
	revJTIs := len(m.revokedJTIs)
	revFams := 0
	for _, fam := range m.families {
		if fam.revoked {
			revFams++
		}
	}
	m.mu.RUnlock()

	return JWTStats{
		IssuedPairs:     m.issuedPairs.Load(),
		RefreshedPairs:  m.refreshedPairs.Load(),
		VerifiedTokens:  m.verifiedTokens.Load(),
		RejectedTokens:  m.rejectedTokens.Load(),
		RevokedJTIs:     revJTIs,
		RevokedFamilies: revFams,
		ReuseDetections: m.reuseDetections.Load(),
	}
}

// JWTClaimsFromContext retrieves the verified *RegisteredClaims bound to ctx by JWTAuthMiddleware.
func JWTClaimsFromContext(ctx context.Context) (*RegisteredClaims, bool) {
	if ctx == nil {
		return nil, false
	}
	rc, ok := ctx.Value(jwtClaimsCtxKey).(*RegisteredClaims)
	return rc, ok && rc != nil
}

// WithJWTClaims binds verified *RegisteredClaims (and its corresponding *Principal) to ctx.
func WithJWTClaims(ctx context.Context, rc *RegisteredClaims) context.Context {
	ctx = context.WithValue(ctx, jwtClaimsCtxKey, rc)
	if p := rc.ToPrincipal(); p != nil {
		ctx = WithPrincipal(ctx, p)
	}
	return ctx
}

// JWTMiddlewareOptions configures HTTP request JWT extraction and validation.
type JWTMiddlewareOptions struct {
	CookieName     string // Optional fallback cookie name (e.g., "rawgo_access_token")
	QueryParam     string // Optional fallback query parameter (e.g., "access_token" for WebSockets/SSE)
	RequiredScopes []string
	RequiredRoles  []string
	Optional       bool // If true, unauthenticated requests proceed without a Principal
	ErrorHandler   func(w http.ResponseWriter, r *http.Request, err error)
}

// AuthMiddleware returns an http.Handler middleware that extracts a Bearer JWT (or configured cookie/query token),
// verifies its signature, claims, token_use="access", and revocation status, and populates both
// JWTClaimsFromContext(ctx) and PrincipalFromContext(ctx).
func (m *JWTManager) AuthMiddleware(opts JWTMiddlewareOptions) func(http.Handler) http.Handler {
	errH := opts.ErrorHandler
	if errH == nil {
		errH = func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, ErrInsufficientScope) || errors.Is(err, ErrForbidden) {
				w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawToken := extractRequestJWT(r, opts.CookieName, opts.QueryParam)
			if rawToken == "" {
				if opts.Optional {
					next.ServeHTTP(w, r)
					return
				}
				errH(w, r, ErrUnauthenticated)
				return
			}

			vOpts := m.defaultVerifyOptions("access")
			vOpts.RequiredScopes = opts.RequiredScopes
			vOpts.RequiredRoles = opts.RequiredRoles

			claims, _, err := VerifyJWT[RegisteredClaims](rawToken, m.ring, vOpts)
			if err != nil {
				// Allow tokens without explicit "tu" claim if signed via SignRegistered directly
				if vOpts.RequiredTokenUse == "access" {
					vOptsFallback := vOpts
					vOptsFallback.RequiredTokenUse = ""
					if c2, _, err2 := VerifyJWT[RegisteredClaims](rawToken, m.ring, vOptsFallback); err2 == nil && c2.TokenUse == "" {
						claims = c2
						err = nil
					}
				}
			}
			if err != nil {
				m.rejectedTokens.Add(1)
				if opts.Optional {
					next.ServeHTTP(w, r)
					return
				}
				errH(w, r, err)
				return
			}

			m.verifiedTokens.Add(1)
			ctx := WithJWTClaims(r.Context(), claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireScopesMiddleware enforces that the request's verified JWT contains all required OAuth2 scopes.
func RequireScopesMiddleware(scopes ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rc, ok := JWTClaimsFromContext(r.Context())
			if !ok || rc == nil {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			for _, sc := range scopes {
				if !rc.HasScope(sc) {
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, strings.Join(scopes, " ")))
					http.Error(w, "Forbidden: insufficient scope", http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func extractRequestJWT(r *http.Request, cookieName, queryParam string) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			if tok := strings.TrimSpace(auth[7:]); tok != "" {
				return tok
			}
		}
	}
	if cookieName != "" {
		if ck, err := r.Cookie(cookieName); err == nil && strings.TrimSpace(ck.Value) != "" {
			return strings.TrimSpace(ck.Value)
		}
	}
	if queryParam != "" {
		if qv := strings.TrimSpace(r.URL.Query().Get(queryParam)); qv != "" {
			return qv
		}
	}
	return ""
}

func clonePrincipal(p Principal) Principal {
	return Principal{
		ID:         p.ID,
		Username:   p.Username,
		Email:      p.Email,
		Roles:      append([]string(nil), p.Roles...),
		Attributes: cloneStringMap(p.Attributes),
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// suppress unused import warning if hash/binary are used in future extensions
var (
	_ hash.Hash
	_ = binary.BigEndian
)
