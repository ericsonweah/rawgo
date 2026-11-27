package iam

import (
	"container/list"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// OpenID Federation 1.0 and OAuth 2.0 Client Attestation media types, JWT typ values, and HTTP headers.
const (
	TypEntityStatement        = "entity-statement+jwt"
	TypTrustMark              = "trust-mark+jwt"
	TypResolveResponse        = "resolve-response+jwt"
	TypClientAttestation      = "oauth-client-attestation+jwt"
	TypClientAttestationPoP   = "oauth-client-attestation-pop+jwt"
	MediaTypeEntityStatement  = "application/entity-statement+jwt"
	MediaTypeResolveResponse  = "application/resolve-response+jwt"
	MediaTypeTrustMark        = "application/trust-mark+jwt"
	HeaderClientAttestation    = "OAuth-Client-Attestation"
	HeaderClientAttestationPoP = "OAuth-Client-Attestation-PoP"
	HeaderAttestationChallenge = "OAuth-Client-Attestation-Challenge"
)

// Sentinel errors for OpenID Federation 1.0 and OAuth 2.0 Attestation-Based Client Authentication.
var (
	ErrFederationInvalidJWT           = errors.New("iam: malformed or invalid federation JWT")
	ErrFederationInvalidSignature     = errors.New("iam: federation JWS signature verification failed")
	ErrFederationStatementExpired     = errors.New("iam: federation entity statement expired or not yet valid")
	ErrFederationChainBroken          = errors.New("iam: federation trust chain issuer/subject linkage broken")
	ErrFederationCycleDetected        = errors.New("iam: cycle detected in federation trust chain")
	ErrFederationPathLengthExceeded   = errors.New("iam: federation max_path_length constraint exceeded")
	ErrFederationNamingViolation      = errors.New("iam: federation naming_constraints violated")
	ErrFederationEntityTypeDisallowed = errors.New("iam: entity type disallowed by allowed_entity_types constraint")
	ErrFederationUntrustedAnchor      = errors.New("iam: trust chain does not terminate at pinned trust anchor")
	ErrMetadataPolicyConflict         = errors.New("iam: superior and subordinate metadata policies conflict")
	ErrMetadataPolicyViolation        = errors.New("iam: entity metadata violates effective federation metadata policy")
	ErrTrustMarkInvalid               = errors.New("iam: trust mark JWT invalid or expired")
	ErrTrustMarkUnauthorizedIssuer    = errors.New("iam: trust mark issuer not authorized by trust anchor trust_mark_issuers")

	ErrAttestationInvalid           = errors.New("iam: invalid OAuth client attestation JWT")
	ErrAttestationUntrustedIssuer   = errors.New("iam: untrusted OAuth client attester")
	ErrAttestationExpired           = errors.New("iam: OAuth client attestation or PoP expired or outside iat window")
	ErrAttestationPoPInvalid        = errors.New("iam: invalid OAuth client attestation PoP JWT")
	ErrAttestationAudienceMismatch  = errors.New("iam: OAuth client attestation PoP audience mismatch")
	ErrAttestationChallengeMismatch = errors.New("iam: OAuth client attestation PoP challenge mismatch")
	ErrAttestationPoPReplay         = errors.New("iam: OAuth client attestation PoP jti replay detected")
)

// BoolPtr returns a pointer to b for constructing MetadataAttributePolicy.Essential and constraints.
func BoolPtr(b bool) *bool { return &b }

// IntPtr returns a pointer to v for constructing FederationConstraints.MaxPathLength.
func IntPtr(v int) *int { return &v }

// -----------------------------------------------------------------------------
// RFC 7517 Minimal JWK / JWKS & JWS Compact Serialization (EdDSA + ES256)
// -----------------------------------------------------------------------------

// FederationJWK represents a minimal RFC 7517 JSON Web Key supporting Ed25519 (OKP) and ECDSA P-256 (EC).
type FederationJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x"`
	Y   string `json:"y,omitempty"`
	Kid string `json:"kid"`
	Alg string `json:"alg,omitempty"`
	Use string `json:"use,omitempty"`
}

// FederationJWKS represents an RFC 7517 JSON Web Key Set.
type FederationJWKS struct {
	Keys []FederationJWK `json:"keys"`
}

// FindKey looks up a key in the JWKS by its kid.
func (s FederationJWKS) FindKey(kid string) (FederationJWK, bool) {
	target := strings.TrimSpace(kid)
	for _, k := range s.Keys {
		if k.Kid == target && target != "" {
			return k, true
		}
	}
	return FederationJWK{}, false
}

// NewFederationJWKFromEd25519 builds an RFC 8037 OKP Ed25519 FederationJWK.
func NewFederationJWKFromEd25519(kid string, pub ed25519.PublicKey) (FederationJWK, error) {
	if len(pub) != ed25519.PublicKeySize {
		return FederationJWK{}, fmt.Errorf("%w: invalid Ed25519 public key length %d", ErrFederationInvalidSignature, len(pub))
	}
	if strings.TrimSpace(kid) == "" {
		return FederationJWK{}, fmt.Errorf("%w: empty kid", ErrFederationInvalidJWT)
	}
	return FederationJWK{
		Kty: "OKP",
		Crv: "Ed25519",
		X:   base64.RawURLEncoding.EncodeToString(pub),
		Kid: strings.TrimSpace(kid),
		Alg: "EdDSA",
		Use: "sig",
	}, nil
}

// NewFederationJWKFromECDSAP256 builds an RFC 7518 EC P-256 FederationJWK.
func NewFederationJWKFromECDSAP256(kid string, pub *ecdsa.PublicKey) (FederationJWK, error) {
	if pub == nil || pub.Curve != elliptic.P256() || pub.X == nil || pub.Y == nil {
		return FederationJWK{}, fmt.Errorf("%w: invalid P-256 ECDSA public key", ErrFederationInvalidSignature)
	}
	if strings.TrimSpace(kid) == "" {
		return FederationJWK{}, fmt.Errorf("%w: empty kid", ErrFederationInvalidJWT)
	}
	var xBuf, yBuf [32]byte
	pub.X.FillBytes(xBuf[:])
	pub.Y.FillBytes(yBuf[:])
	return FederationJWK{
		Kty: "EC",
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(xBuf[:]),
		Y:   base64.RawURLEncoding.EncodeToString(yBuf[:]),
		Kid: strings.TrimSpace(kid),
		Alg: "ES256",
		Use: "sig",
	}, nil
}

// NewFederationJWKFromPublicKey constructs a FederationJWK from either an ed25519.PublicKey or *ecdsa.PublicKey (P-256).
func NewFederationJWKFromPublicKey(kid string, pub crypto.PublicKey) (FederationJWK, error) {
	switch k := pub.(type) {
	case ed25519.PublicKey:
		return NewFederationJWKFromEd25519(kid, k)
	case *ecdsa.PublicKey:
		return NewFederationJWKFromECDSAP256(kid, k)
	default:
		return FederationJWK{}, fmt.Errorf("%w: unsupported public key type %T", ErrFederationInvalidSignature, pub)
	}
}

// PublicKey decodes and validates the cryptographic public key represented by the JWK.
func (k FederationJWK) PublicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "OKP":
		if k.Crv != "Ed25519" {
			return nil, fmt.Errorf("%w: unsupported OKP curve %q", ErrFederationInvalidSignature, k.Crv)
		}
		if k.Alg != "" && k.Alg != "EdDSA" {
			return nil, fmt.Errorf("%w: mismatched alg %q for Ed25519 JWK", ErrFederationInvalidSignature, k.Alg)
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("%w: invalid Ed25519 x coordinate", ErrFederationInvalidSignature)
		}
		return ed25519.PublicKey(xBytes), nil

	case "EC":
		if k.Crv != "P-256" {
			return nil, fmt.Errorf("%w: unsupported EC curve %q", ErrFederationInvalidSignature, k.Crv)
		}
		if k.Alg != "" && k.Alg != "ES256" {
			return nil, fmt.Errorf("%w: mismatched alg %q for P-256 JWK", ErrFederationInvalidSignature, k.Alg)
		}
		xBytes, errX := base64.RawURLEncoding.DecodeString(k.X)
		yBytes, errY := base64.RawURLEncoding.DecodeString(k.Y)
		if errX != nil || errY != nil || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, fmt.Errorf("%w: invalid P-256 x/y coordinates", ErrFederationInvalidSignature)
		}
		var uncompressed [65]byte
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		// Validate point lies on NIST P-256 curve and is not the point at infinity via crypto/ecdh.
		if _, err := ecdh.P256().NewPublicKey(uncompressed[:]); err != nil {
			return nil, fmt.Errorf("%w: P-256 point failed curve validation: %v", ErrFederationInvalidSignature, err)
		}
		return &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported JWK kty %q", ErrFederationInvalidSignature, k.Kty)
	}
}

type jwsHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid,omitempty"`
}

func signCompactJWS(typ, kid string, claims any, signer crypto.Signer) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("%w: nil signer", ErrFederationInvalidSignature)
	}
	var alg string
	switch k := signer.(type) {
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return "", fmt.Errorf("%w: invalid Ed25519 private key length", ErrFederationInvalidSignature)
		}
		alg = "EdDSA"
	case *ecdsa.PrivateKey:
		if k == nil || k.Curve != elliptic.P256() || k.D == nil {
			return "", fmt.Errorf("%w: invalid ECDSA P-256 private key", ErrFederationInvalidSignature)
		}
		alg = "ES256"
	default:
		return "", fmt.Errorf("%w: unsupported signer type %T (expected ed25519.PrivateKey or *ecdsa.PrivateKey P-256)", ErrFederationInvalidSignature, signer)
	}

	hdrBytes, err := json.Marshal(jwsHeader{
		Alg: alg,
		Typ: typ,
		Kid: strings.TrimSpace(kid),
	})
	if err != nil {
		return "", err
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	hdrB64 := base64.RawURLEncoding.EncodeToString(hdrBytes)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadBytes)
	signingInput := hdrB64 + "." + payloadB64

	var sigBytes []byte
	switch k := signer.(type) {
	case ed25519.PrivateKey:
		sigBytes = ed25519.Sign(k, []byte(signingInput))
	case *ecdsa.PrivateKey:
		digest := sha256.Sum256([]byte(signingInput))
		r, s, err := ecdsa.Sign(rand.Reader, k, digest[:])
		if err != nil {
			return "", err
		}
		sigBytes = make([]byte, 64)
		r.FillBytes(sigBytes[0:32])
		s.FillBytes(sigBytes[32:64])
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sigBytes), nil
}

func splitCompactJWS(compact string) (hdr jwsHeader, signingInput string, payloadBytes []byte, sigBytes []byte, err error) {
	firstDot := strings.IndexByte(compact, '.')
	if firstDot <= 0 {
		return hdr, "", nil, nil, ErrFederationInvalidJWT
	}
	secondDotRel := strings.IndexByte(compact[firstDot+1:], '.')
	if secondDotRel <= 0 {
		return hdr, "", nil, nil, ErrFederationInvalidJWT
	}
	secondDot := firstDot + 1 + secondDotRel
	if strings.IndexByte(compact[secondDot+1:], '.') != -1 || secondDot >= len(compact)-1 {
		return hdr, "", nil, nil, ErrFederationInvalidJWT
	}

	hdrRaw, err := base64.RawURLEncoding.DecodeString(compact[:firstDot])
	if err != nil {
		return hdr, "", nil, nil, fmt.Errorf("%w: invalid JWS header encoding", ErrFederationInvalidJWT)
	}
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil {
		return hdr, "", nil, nil, fmt.Errorf("%w: invalid JWS header JSON", ErrFederationInvalidJWT)
	}
	payloadBytes, err = base64.RawURLEncoding.DecodeString(compact[firstDot+1 : secondDot])
	if err != nil {
		return hdr, "", nil, nil, fmt.Errorf("%w: invalid JWS payload encoding", ErrFederationInvalidJWT)
	}
	sigBytes, err = base64.RawURLEncoding.DecodeString(compact[secondDot+1:])
	if err != nil {
		return hdr, "", nil, nil, fmt.Errorf("%w: invalid JWS signature encoding", ErrFederationInvalidJWT)
	}
	return hdr, compact[:secondDot], payloadBytes, sigBytes, nil
}

func verifyJWSSignatureWithJWK(hdr jwsHeader, signingInput string, sigBytes []byte, jwk FederationJWK) error {
	pub, err := jwk.PublicKey()
	if err != nil {
		return err
	}
	switch hdr.Alg {
	case "EdDSA":
		edPub, ok := pub.(ed25519.PublicKey)
		if !ok || len(sigBytes) != ed25519.SignatureSize {
			return ErrFederationInvalidSignature
		}
		if !ed25519.Verify(edPub, []byte(signingInput), sigBytes) {
			return ErrFederationInvalidSignature
		}
		return nil

	case "ES256":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok || len(sigBytes) != 64 {
			return ErrFederationInvalidSignature
		}
		r := new(big.Int).SetBytes(sigBytes[0:32])
		s := new(big.Int).SetBytes(sigBytes[32:64])
		n := elliptic.P256().Params().N
		if r.Sign() <= 0 || s.Sign() <= 0 || r.Cmp(n) >= 0 || s.Cmp(n) >= 0 {
			return ErrFederationInvalidSignature
		}
		digest := sha256.Sum256([]byte(signingInput))
		if !ecdsa.Verify(ecPub, digest[:], r, s) {
			return ErrFederationInvalidSignature
		}
		return nil

	default:
		return fmt.Errorf("%w: unsupported JWS alg %q", ErrFederationInvalidSignature, hdr.Alg)
	}
}

func verifyCompactJWS(compact, expectedTyp string, jwks FederationJWKS, requireKidMatch bool) (jwsHeader, []byte, error) {
	hdr, signingInput, payloadBytes, sigBytes, err := splitCompactJWS(compact)
	if err != nil {
		return jwsHeader{}, nil, err
	}
	normTyp := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	wantTyp := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(expectedTyp)), "application/")
	if normTyp != wantTyp {
		return jwsHeader{}, nil, fmt.Errorf("%w: expected typ %q, got %q", ErrFederationInvalidJWT, expectedTyp, hdr.Typ)
	}

	var jwk FederationJWK
	var found bool
	if strings.TrimSpace(hdr.Kid) != "" {
		jwk, found = jwks.FindKey(hdr.Kid)
	} else if !requireKidMatch && len(jwks.Keys) == 1 {
		jwk = jwks.Keys[0]
		found = true
	}
	if !found {
		return jwsHeader{}, nil, fmt.Errorf("%w: signing key kid %q not found in JWKS", ErrFederationInvalidSignature, hdr.Kid)
	}
	if err := verifyJWSSignatureWithJWK(hdr, signingInput, sigBytes, jwk); err != nil {
		return jwsHeader{}, nil, err
	}
	return hdr, payloadBytes, nil
}

// -----------------------------------------------------------------------------
// OpenID Federation 1.0 Entity Statements, Constraints & Metadata Policies
// -----------------------------------------------------------------------------

// NamingConstraints restricts subordinate DNS domain names per OpenID Federation 1.0 Section 6.2.2.
type NamingConstraints struct {
	Permitted []string `json:"permitted,omitempty"`
	Excluded  []string `json:"excluded,omitempty"`
}

// FederationConstraints defines trust chain constraints per OpenID Federation 1.0 Section 6.2.
type FederationConstraints struct {
	MaxPathLength      *int               `json:"max_path_length,omitempty"`
	NamingConstraints  *NamingConstraints `json:"naming_constraints,omitempty"`
	AllowedEntityTypes []string           `json:"allowed_entity_types,omitempty"`
}

// MetadataAttributePolicy represents the 7 normative OpenID Federation 1.0 metadata policy operators
// for a single metadata attribute.
type MetadataAttributePolicy struct {
	Value      any   `json:"value,omitempty"`
	Add        []any `json:"add,omitempty"`
	Default    any   `json:"default,omitempty"`
	OneOf      []any `json:"one_of,omitempty"`
	SubsetOf   []any `json:"subset_of,omitempty"`
	SupersetOf []any `json:"superset_of,omitempty"`
	Essential  *bool `json:"essential,omitempty"`
}

// EntityMetadataPolicy maps metadata parameter names to their MetadataAttributePolicy for a single entity type.
type EntityMetadataPolicy map[string]MetadataAttributePolicy

// MetadataPolicy maps OpenID Federation entity types (e.g. "openid_relying_party", "openid_provider",
// "oauth_client") to their EntityMetadataPolicy.
type MetadataPolicy map[string]EntityMetadataPolicy

// TrustMarkAttachment represents a trust mark embedded inside an Entity Statement's trust_marks array.
type TrustMarkAttachment struct {
	ID          string `json:"id,omitempty"`
	TrustMarkID string `json:"trust_mark_id,omitempty"`
	TrustMark   string `json:"trust_mark"`
}

// EffectiveID returns TrustMarkID if non-empty, otherwise ID.
func (t TrustMarkAttachment) EffectiveID() string {
	if s := strings.TrimSpace(t.TrustMarkID); s != "" {
		return s
	}
	return strings.TrimSpace(t.ID)
}

// EntityStatementClaims represents the JWT claims of an OpenID Federation 1.0 Entity Configuration
// (`iss == sub`) or Subordinate Statement (`iss != sub`) with `typ: "entity-statement+jwt"`.
type EntityStatementClaims struct {
	Iss              string                       `json:"iss"`
	Sub              string                       `json:"sub"`
	Iat              int64                        `json:"iat"`
	Exp              int64                        `json:"exp"`
	JWKS             FederationJWKS               `json:"jwks"`
	AuthorityHints   []string                     `json:"authority_hints,omitempty"`
	Metadata         map[string]map[string]any    `json:"metadata,omitempty"`
	MetadataPolicy   MetadataPolicy               `json:"metadata_policy,omitempty"`
	Constraints      *FederationConstraints       `json:"constraints,omitempty"`
	TrustMarks       []TrustMarkAttachment        `json:"trust_marks,omitempty"`
	TrustMarkIssuers map[string][]string          `json:"trust_mark_issuers,omitempty"`
}

// SignEntityStatement signs an OpenID Federation 1.0 Entity Statement JWT (`typ: "entity-statement+jwt"`).
func SignEntityStatement(claims EntityStatementClaims, kid string, signer crypto.Signer) (string, error) {
	if strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Sub) == "" {
		return "", fmt.Errorf("%w: iss and sub are required", ErrFederationInvalidJWT)
	}
	if strings.TrimSpace(kid) == "" {
		return "", fmt.Errorf("%w: kid is required", ErrFederationInvalidJWT)
	}
	if claims.Exp <= 0 || claims.Exp <= claims.Iat {
		return "", fmt.Errorf("%w: exp must be greater than iat", ErrFederationInvalidJWT)
	}
	return signCompactJWS(TypEntityStatement, kid, claims, signer)
}

// ParseAndVerifyEntityStatement parses and cryptographically verifies an Entity Statement JWT
// against jwks at time now. If jwks is empty and the statement is self-signed (iss == sub),
// callers must still supply the expected JWKS (or parse self-signed leaf via its embedded JWKS explicitly).
func ParseAndVerifyEntityStatement(compactJWT string, jwks FederationJWKS, now time.Time) (EntityStatementClaims, error) {
	_, payloadBytes, err := verifyCompactJWS(compactJWT, TypEntityStatement, jwks, true)
	if err != nil {
		return EntityStatementClaims{}, err
	}
	var claims EntityStatementClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return EntityStatementClaims{}, fmt.Errorf("%w: %v", ErrFederationInvalidJWT, err)
	}
	if strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Sub) == "" {
		return EntityStatementClaims{}, ErrFederationInvalidJWT
	}
	if err := checkFederationStatementTime(claims.Iat, claims.Exp, now); err != nil {
		return EntityStatementClaims{}, err
	}
	return claims, nil
}

func checkFederationStatementTime(iat, exp int64, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	unixNow := now.Unix()
	if exp <= 0 || unixNow >= exp || iat > unixNow {
		return ErrFederationStatementExpired
	}
	return nil
}

type parsedChainItem struct {
	hdr          jwsHeader
	signingInput string
	sigBytes     []byte
	claims       EntityStatementClaims
}

func parseUnverifiedEntityStatement(compactJWT string) (parsedChainItem, error) {
	hdr, signingInput, payloadBytes, sigBytes, err := splitCompactJWS(compactJWT)
	if err != nil {
		return parsedChainItem{}, err
	}
	normTyp := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	if normTyp != TypEntityStatement {
		return parsedChainItem{}, fmt.Errorf("%w: expected typ %q, got %q", ErrFederationInvalidJWT, TypEntityStatement, hdr.Typ)
	}
	if strings.TrimSpace(hdr.Kid) == "" {
		return parsedChainItem{}, fmt.Errorf("%w: missing kid in entity statement header", ErrFederationInvalidJWT)
	}
	var claims EntityStatementClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return parsedChainItem{}, fmt.Errorf("%w: %v", ErrFederationInvalidJWT, err)
	}
	if strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Sub) == "" {
		return parsedChainItem{}, ErrFederationInvalidJWT
	}
	return parsedChainItem{
		hdr:          hdr,
		signingInput: signingInput,
		sigBytes:     sigBytes,
		claims:       claims,
	}, nil
}

// VerifiedTrustChain holds the verified OpenID Federation 1.0 trust chain, resolved leaf metadata,
// effective combined metadata policy, and chain expiration time.
type VerifiedTrustChain struct {
	Subject          string                    `json:"subject"`
	TrustAnchor      string                    `json:"trust_anchor"`
	ResolvedMetadata map[string]map[string]any `json:"resolved_metadata"`
	EffectivePolicy  MetadataPolicy            `json:"effective_policy,omitempty"`
	Chain            []EntityStatementClaims   `json:"chain"`
	ExpiresAt        time.Time                 `json:"expires_at"`
}

// VerifyTrustChain validates an explicit OpenID Federation 1.0 trust chain:
//
//	[LeafConfigJWT, SubordinateStmt_1, ..., SubordinateStmt_k, TrustAnchorConfigJWT]
//
// against pinnedAnchorJWKS (and optional expectedAnchorID) at time now.
func VerifyTrustChain(chainJWTs []string, expectedAnchorID string, pinnedAnchorJWKS FederationJWKS, now time.Time) (VerifiedTrustChain, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if len(chainJWTs) < 3 {
		return VerifiedTrustChain{}, fmt.Errorf("%w: trust chain requires at least [LeafConfig, SubordinateStmt, TrustAnchorConfig], got %d statements", ErrFederationChainBroken, len(chainJWTs))
	}
	if len(pinnedAnchorJWKS.Keys) == 0 {
		return VerifiedTrustChain{}, fmt.Errorf("%w: empty pinned TrustAnchor JWKS", ErrFederationUntrustedAnchor)
	}

	items := make([]parsedChainItem, len(chainJWTs))
	minExp := int64(0)
	for i, raw := range chainJWTs {
		item, err := parseUnverifiedEntityStatement(raw)
		if err != nil {
			return VerifiedTrustChain{}, err
		}
		if err := checkFederationStatementTime(item.claims.Iat, item.claims.Exp, now); err != nil {
			return VerifiedTrustChain{}, err
		}
		if i == 0 || item.claims.Exp < minExp {
			minExp = item.claims.Exp
		}
		items[i] = item
	}

	lastIdx := len(items) - 1
	leaf := items[0]
	anchor := items[lastIdx]

	// 1. Self-signed Leaf Entity Configuration (iss == sub) & self-signed Trust Anchor Configuration (iss == sub).
	if leaf.claims.Iss != leaf.claims.Sub {
		return VerifiedTrustChain{}, fmt.Errorf("%w: leaf configuration must be self-signed (iss %q != sub %q)", ErrFederationChainBroken, leaf.claims.Iss, leaf.claims.Sub)
	}
	if anchor.claims.Iss != anchor.claims.Sub {
		return VerifiedTrustChain{}, fmt.Errorf("%w: trust anchor configuration must be self-signed (iss %q != sub %q)", ErrFederationChainBroken, anchor.claims.Iss, anchor.claims.Sub)
	}
	if strings.TrimSpace(expectedAnchorID) != "" && anchor.claims.Iss != strings.TrimSpace(expectedAnchorID) {
		return VerifiedTrustChain{}, fmt.Errorf("%w: anchor iss %q != expected %q", ErrFederationUntrustedAnchor, anchor.claims.Iss, expectedAnchorID)
	}

	// 2. Verify Trust Anchor Configuration against pinned TrustAnchor JWKS AND its own embedded JWKS.
	anchorKey, ok := pinnedAnchorJWKS.FindKey(anchor.hdr.Kid)
	if !ok {
		return VerifiedTrustChain{}, fmt.Errorf("%w: trust anchor kid %q not in pinned JWKS", ErrFederationUntrustedAnchor, anchor.hdr.Kid)
	}
	if err := verifyJWSSignatureWithJWK(anchor.hdr, anchor.signingInput, anchor.sigBytes, anchorKey); err != nil {
		return VerifiedTrustChain{}, fmt.Errorf("%w: trust anchor signature verification failed: %v", ErrFederationInvalidSignature, err)
	}

	// Verify Leaf Entity Configuration against its own embedded JWKS as well.
	if leafSelfKey, ok := leaf.claims.JWKS.FindKey(leaf.hdr.Kid); ok {
		if err := verifyJWSSignatureWithJWK(leaf.hdr, leaf.signingInput, leaf.sigBytes, leafSelfKey); err != nil {
			return VerifiedTrustChain{}, err
		}
	} else {
		return VerifiedTrustChain{}, fmt.Errorf("%w: leaf kid %q missing from leaf JWKS", ErrFederationInvalidSignature, leaf.hdr.Kid)
	}

	// 3. Verify subordinate statement linkage, loop/cycle freedom, and cryptographic key chain:
	//    - Every subordinate statement i (1 <= i <= lastIdx-1) must NOT be self-signed (iss != sub),
	//    - stmt[i].Sub MUST equal stmt[i-1].Iss,
	//    - stmt[i].JWKS MUST contain the key (kid) that signed stmt[i-1] and verify stmt[i-1]'s signature,
	//    - stmt[lastIdx-1] (topmost subordinate statement) MUST have Iss == anchor.claims.Sub and be signed by a key in anchor.claims.JWKS!
	seenEntities := make(map[string]bool, len(items))
	seenEntities[leaf.claims.Sub] = true

	for i := 1; i < lastIdx; i++ {
		cur := items[i]
		prev := items[i-1]

		if cur.claims.Iss == cur.claims.Sub {
			return VerifiedTrustChain{}, fmt.Errorf("%w: subordinate statement %d cannot be self-signed (%q)", ErrFederationCycleDetected, i, cur.claims.Iss)
		}
		if cur.claims.Sub != prev.claims.Iss {
			return VerifiedTrustChain{}, fmt.Errorf("%w: statement %d sub %q != statement %d iss %q", ErrFederationChainBroken, i, cur.claims.Sub, i-1, prev.claims.Iss)
		}
		if seenEntities[cur.claims.Iss] {
			return VerifiedTrustChain{}, fmt.Errorf("%w: entity %q appears multiple times in trust chain", ErrFederationCycleDetected, cur.claims.Iss)
		}
		seenEntities[cur.claims.Iss] = true

		certKey, found := cur.claims.JWKS.FindKey(prev.hdr.Kid)
		if !found {
			return VerifiedTrustChain{}, fmt.Errorf("%w: statement %d JWKS missing kid %q required to verify statement %d", ErrFederationInvalidSignature, i, prev.hdr.Kid, i-1)
		}
		if err := verifyJWSSignatureWithJWK(prev.hdr, prev.signingInput, prev.sigBytes, certKey); err != nil {
			return VerifiedTrustChain{}, err
		}
	}

	topSub := items[lastIdx-1]
	if topSub.claims.Iss != anchor.claims.Sub {
		return VerifiedTrustChain{}, fmt.Errorf("%w: top subordinate statement iss %q != trust anchor %q", ErrFederationChainBroken, topSub.claims.Iss, anchor.claims.Sub)
	}
	taCertKey, found := anchor.claims.JWKS.FindKey(topSub.hdr.Kid)
	if !found {
		// Fallback to pinnedAnchorJWKS if matching anchor key is pinned directly.
		taCertKey, found = pinnedAnchorJWKS.FindKey(topSub.hdr.Kid)
	}
	if !found {
		return VerifiedTrustChain{}, fmt.Errorf("%w: trust anchor JWKS missing kid %q required to verify top subordinate statement", ErrFederationInvalidSignature, topSub.hdr.Kid)
	}
	if err := verifyJWSSignatureWithJWK(topSub.hdr, topSub.signingInput, topSub.sigBytes, taCertKey); err != nil {
		return VerifiedTrustChain{}, err
	}

	// 4. Enforce FederationConstraints (max_path_length, naming_constraints, allowed_entity_types)
	//    across all authority statements (from TrustAnchor down to SubordinateStmt_1).
	for i := lastIdx; i >= 1; i-- {
		c := items[i].claims.Constraints
		if c == nil {
			continue
		}
		// max_path_length: number of intermediate entities strictly between items[i].Sub and Leaf.
		// For i >= 2, intermediates below items[i].Sub is (i - 2).
		if c.MaxPathLength != nil {
			if *c.MaxPathLength < 0 {
				return VerifiedTrustChain{}, ErrFederationPathLengthExceeded
			}
			if i >= 2 {
				intermediatesBelow := i - 2
				if intermediatesBelow > *c.MaxPathLength {
					return VerifiedTrustChain{}, fmt.Errorf("%w: %d intermediates below %q exceeds max_path_length %d",
						ErrFederationPathLengthExceeded, intermediatesBelow, items[i].claims.Sub, *c.MaxPathLength)
				}
			}
		}

		// naming_constraints: check all subordinate entities below items[i].Sub (and Leaf when i == 1).
		if c.NamingConstraints != nil {
			maxTarget := i - 2
			if i == 1 {
				maxTarget = 0
			}
			for j := 0; j <= maxTarget; j++ {
				if err := checkNamingConstraints(items[j].claims.Sub, *c.NamingConstraints); err != nil {
					return VerifiedTrustChain{}, err
				}
			}
		}

		// allowed_entity_types: verify every non-federation_entity type declared in Leaf metadata is permitted.
		if len(c.AllowedEntityTypes) > 0 {
			for entityType := range leaf.claims.Metadata {
				if entityType == "federation_entity" {
					continue
				}
				if !slices.Contains(c.AllowedEntityTypes, entityType) {
					return VerifiedTrustChain{}, fmt.Errorf("%w: leaf entity type %q not in allowed_entity_types %v",
						ErrFederationEntityTypeDisallowed, entityType, c.AllowedEntityTypes)
				}
			}
		}
	}

	// 5. Combine MetadataPolicies from top authority down to SubordinateStmt_1, then apply to Leaf metadata.
	var effectivePolicy MetadataPolicy
	for i := lastIdx; i >= 1; i-- {
		if len(items[i].claims.MetadataPolicy) == 0 {
			continue
		}
		combined, err := CombineMetadataPolicies(effectivePolicy, items[i].claims.MetadataPolicy)
		if err != nil {
			return VerifiedTrustChain{}, err
		}
		effectivePolicy = combined
	}

	// Merge any immediate superior metadata overrides from SubordinateStmt_1 onto a deep copy of Leaf metadata,
	// then apply effectivePolicy.
	baseMetadata := cloneEntityMetadataMap(leaf.claims.Metadata)
	if len(items[1].claims.Metadata) > 0 {
		for et, superAttrs := range items[1].claims.Metadata {
			if baseMetadata == nil {
				baseMetadata = make(map[string]map[string]any)
			}
			dst := baseMetadata[et]
			if dst == nil {
				dst = make(map[string]any, len(superAttrs))
				baseMetadata[et] = dst
			}
			for k, v := range superAttrs {
				dst[k] = cloneJSONValue(v)
			}
		}
	}

	resolvedMeta, err := ApplyMetadataPolicy(effectivePolicy, baseMetadata)
	if err != nil {
		return VerifiedTrustChain{}, err
	}

	// 6. If Leaf carries embedded TrustMarks and TrustAnchor defines trust_mark_issuers, verify delegation!
	for _, tm := range leaf.claims.TrustMarks {
		tmID := tm.EffectiveID()
		if len(anchor.claims.TrustMarkIssuers) > 0 && tmID != "" {
			if allowedIssuers, restricted := anchor.claims.TrustMarkIssuers[tmID]; restricted {
				_, _, tmPayload, _, pErr := splitCompactJWS(tm.TrustMark)
				if pErr != nil {
					return VerifiedTrustChain{}, ErrTrustMarkInvalid
				}
				var tmc TrustMarkClaims
				if err := json.Unmarshal(tmPayload, &tmc); err != nil {
					return VerifiedTrustChain{}, ErrTrustMarkInvalid
				}
				if !slices.Contains(allowedIssuers, "*") && !slices.Contains(allowedIssuers, tmc.Iss) {
					return VerifiedTrustChain{}, fmt.Errorf("%w: issuer %q not authorized for trust mark %q",
						ErrTrustMarkUnauthorizedIssuer, tmc.Iss, tmID)
				}
			}
		}
	}

	chainClaims := make([]EntityStatementClaims, len(items))
	for i := range items {
		chainClaims[i] = items[i].claims
	}

	return VerifiedTrustChain{
		Subject:          leaf.claims.Sub,
		TrustAnchor:      anchor.claims.Sub,
		ResolvedMetadata: resolvedMeta,
		EffectivePolicy:  effectivePolicy,
		Chain:            chainClaims,
		ExpiresAt:        time.Unix(minExp, 0).UTC(),
	}, nil
}

func extractEntityHost(entityID string) (string, error) {
	raw := strings.TrimSpace(entityID)
	if raw == "" {
		return "", ErrFederationNamingViolation
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", ErrFederationNamingViolation
		}
		h := u.Hostname()
		if h == "" {
			return "", ErrFederationNamingViolation
		}
		return strings.ToLower(strings.TrimSuffix(h, ".")), nil
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, ".")), nil
}

func domainMatchesConstraint(host, pattern string) bool {
	pat := strings.ToLower(strings.TrimSpace(pattern))
	pat = strings.TrimSuffix(pat, ".")
	if pat == "" {
		return false
	}
	if strings.HasPrefix(pat, ".") {
		// Leading dot (e.g. ".example.org") matches strict subdomains ("rp.example.org") on label boundary.
		return strings.HasSuffix(host, pat) && len(host) > len(pat)
	}
	return host == pat || strings.HasSuffix(host, "."+pat)
}

func checkNamingConstraints(entityID string, nc NamingConstraints) error {
	host, err := extractEntityHost(entityID)
	if err != nil {
		return err
	}
	for _, excl := range nc.Excluded {
		if domainMatchesConstraint(host, excl) {
			return fmt.Errorf("%w: entity %q (host %q) matches excluded domain %q", ErrFederationNamingViolation, entityID, host, excl)
		}
	}
	if len(nc.Permitted) > 0 {
		permitted := false
		for _, perm := range nc.Permitted {
			if domainMatchesConstraint(host, perm) {
				permitted = true
				break
			}
		}
		if !permitted {
			return fmt.Errorf("%w: entity %q (host %q) outside permitted domains %v", ErrFederationNamingViolation, entityID, host, nc.Permitted)
		}
	}
	return nil
}

// -----------------------------------------------------------------------------
// Normative 7-Operator OpenID Federation 1.0 Metadata Policy Engine
// -----------------------------------------------------------------------------

// CombineMetadataPolicies merges a superior authority's MetadataPolicy with a subordinate authority's
// MetadataPolicy across all entity types, enforcing all 7 OpenID Federation 1.0 policy operators
// (`value`, `add`, `default`, `one_of`, `subset_of`, `superset_of`, `essential`) and returning
// ErrMetadataPolicyConflict if any operator invariant is violated.
func CombineMetadataPolicies(superior, subordinate MetadataPolicy) (MetadataPolicy, error) {
	if len(superior) == 0 && len(subordinate) == 0 {
		return nil, nil
	}
	out := make(MetadataPolicy)
	entityTypes := make(map[string]struct{}, len(superior)+len(subordinate))
	for et := range superior {
		entityTypes[et] = struct{}{}
	}
	for et := range subordinate {
		entityTypes[et] = struct{}{}
	}

	sortedTypes := make([]string, 0, len(entityTypes))
	for et := range entityTypes {
		sortedTypes = append(sortedTypes, et)
	}
	sort.Strings(sortedTypes)

	for _, et := range sortedTypes {
		supPol := superior[et]
		subPol := subordinate[et]
		mergedEntityPol := make(EntityMetadataPolicy)

		attrs := make(map[string]struct{}, len(supPol)+len(subPol))
		for k := range supPol {
			attrs[k] = struct{}{}
		}
		for k := range subPol {
			attrs[k] = struct{}{}
		}
		sortedAttrs := make([]string, 0, len(attrs))
		for k := range attrs {
			sortedAttrs = append(sortedAttrs, k)
		}
		sort.Strings(sortedAttrs)

		for _, attr := range sortedAttrs {
			supAttr, hasSup := supPol[attr]
			subAttr, hasSub := subPol[attr]
			var combined MetadataAttributePolicy
			var err error
			switch {
			case hasSup && hasSub:
				combined, err = combineAttributePolicy(attr, supAttr, subAttr)
			case hasSup:
				combined, err = validateSingleAttributePolicy(attr, cloneAttributePolicy(supAttr))
			default:
				combined, err = validateSingleAttributePolicy(attr, cloneAttributePolicy(subAttr))
			}
			if err != nil {
				return nil, fmt.Errorf("entity %q attribute %q: %w", et, attr, err)
			}
			mergedEntityPol[attr] = combined
		}
		out[et] = mergedEntityPol
	}
	return out, nil
}

func combineAttributePolicy(attr string, sup, sub MetadataAttributePolicy) (MetadataAttributePolicy, error) {
	if _, err := validateSingleAttributePolicy(attr, sup); err != nil {
		return MetadataAttributePolicy{}, err
	}
	if _, err := validateSingleAttributePolicy(attr, sub); err != nil {
		return MetadataAttributePolicy{}, err
	}

	var res MetadataAttributePolicy

	// 1. value: if both specify value, they must be equal.
	if sup.Value != nil && sub.Value != nil {
		if !jsonValuesEqual(sup.Value, sub.Value) {
			return res, fmt.Errorf("%w: superior value %v != subordinate value %v", ErrMetadataPolicyConflict, sup.Value, sub.Value)
		}
		res.Value = cloneJSONValue(sup.Value)
	} else if sup.Value != nil {
		res.Value = cloneJSONValue(sup.Value)
	} else if sub.Value != nil {
		res.Value = cloneJSONValue(sub.Value)
	}

	// If superior sets value, subordinate cannot specify add or a conflicting default.
	if sup.Value != nil && len(sub.Add) > 0 {
		return res, fmt.Errorf("%w: subordinate cannot add to parameter fixed by superior value", ErrMetadataPolicyConflict)
	}
	if sub.Value != nil && len(sup.Add) > 0 {
		// Subordinate fixed value must contain everything superior required via add.
		valSlice, ok := toAnySlice(sub.Value)
		if !ok || !isSliceSuperset(valSlice, sup.Add) {
			return res, fmt.Errorf("%w: subordinate value does not include superior add values", ErrMetadataPolicyConflict)
		}
	}

	// 2. add: union of superior.Add and subordinate.Add (when value is not set).
	if res.Value == nil && (len(sup.Add) > 0 || len(sub.Add) > 0) {
		res.Add = sliceUnion(sup.Add, sub.Add)
	}

	// 3. default: if both specify default, they must be equal (unless overridden by value).
	if sup.Default != nil && sub.Default != nil {
		if !jsonValuesEqual(sup.Default, sub.Default) {
			return res, fmt.Errorf("%w: superior default %v != subordinate default %v", ErrMetadataPolicyConflict, sup.Default, sub.Default)
		}
		if res.Value == nil {
			res.Default = cloneJSONValue(sup.Default)
		}
	} else if res.Value == nil {
		if sup.Default != nil {
			res.Default = cloneJSONValue(sup.Default)
		} else if sub.Default != nil {
			res.Default = cloneJSONValue(sub.Default)
		}
	}
	if sup.Value != nil && sub.Default != nil && !jsonValuesEqual(sup.Value, sub.Default) {
		return res, fmt.Errorf("%w: subordinate default conflicts with superior value", ErrMetadataPolicyConflict)
	}

	// 4. one_of: intersection of superior.OneOf and subordinate.OneOf; empty intersection is a conflict!
	if sup.OneOf != nil && sub.OneOf != nil {
		inter := sliceIntersection(sup.OneOf, sub.OneOf)
		if len(inter) == 0 {
			return res, fmt.Errorf("%w: empty intersection for one_of", ErrMetadataPolicyConflict)
		}
		res.OneOf = inter
	} else if sup.OneOf != nil {
		if len(sup.OneOf) == 0 {
			return res, fmt.Errorf("%w: empty one_of", ErrMetadataPolicyConflict)
		}
		res.OneOf = cloneAnySlice(sup.OneOf)
	} else if sub.OneOf != nil {
		if len(sub.OneOf) == 0 {
			return res, fmt.Errorf("%w: empty one_of", ErrMetadataPolicyConflict)
		}
		res.OneOf = cloneAnySlice(sub.OneOf)
	}

	// 5. subset_of: intersection of superior.SubsetOf and subordinate.SubsetOf.
	if sup.SubsetOf != nil && sub.SubsetOf != nil {
		inter := sliceIntersection(sup.SubsetOf, sub.SubsetOf)
		if len(inter) == 0 && (len(sup.SubsetOf) > 0 || len(sub.SubsetOf) > 0) {
			return res, fmt.Errorf("%w: disjoint subset_of operators yield empty allowed set", ErrMetadataPolicyConflict)
		}
		res.SubsetOf = inter
	} else if sup.SubsetOf != nil {
		res.SubsetOf = cloneAnySlice(sup.SubsetOf)
	} else if sub.SubsetOf != nil {
		res.SubsetOf = cloneAnySlice(sub.SubsetOf)
	}

	// 6. superset_of: union of superior.SupersetOf and subordinate.SupersetOf.
	if sup.SupersetOf != nil || sub.SupersetOf != nil {
		res.SupersetOf = sliceUnion(sup.SupersetOf, sub.SupersetOf)
	}

	// 7. essential: subordinate cannot downgrade superior essential=true to false,
	//    but subordinate CAN tighten superior essential=false (or nil) to true!
	if sup.Essential != nil && *sup.Essential {
		if sub.Essential != nil && !*sub.Essential {
			return res, fmt.Errorf("%w: subordinate cannot downgrade essential=true to false", ErrMetadataPolicyConflict)
		}
		res.Essential = BoolPtr(true)
	} else if sub.Essential != nil {
		res.Essential = BoolPtr(*sub.Essential)
	} else if sup.Essential != nil {
		res.Essential = BoolPtr(*sup.Essential)
	}

	return validateSingleAttributePolicy(attr, res)
}

func validateSingleAttributePolicy(attr string, p MetadataAttributePolicy) (MetadataAttributePolicy, error) {
	// Scalar vs array operator mutual exclusion: one_of applies only to single values, whereas
	// add, subset_of, and superset_of apply only to array values.
	if p.OneOf != nil && (len(p.Add) > 0 || p.SubsetOf != nil || p.SupersetOf != nil) {
		return p, fmt.Errorf("%w: scalar operator one_of cannot be combined with array operators on %q", ErrMetadataPolicyConflict, attr)
	}
	if p.OneOf != nil && len(p.OneOf) == 0 {
		return p, fmt.Errorf("%w: one_of on %q cannot be empty", ErrMetadataPolicyConflict, attr)
	}

	// Cross-check superset_of against subset_of: every mandatory element in superset_of must be allowed by subset_of.
	if p.SubsetOf != nil && len(p.SupersetOf) > 0 {
		if !isSliceSuperset(p.SubsetOf, p.SupersetOf) {
			return p, fmt.Errorf("%w: superset_of contains values excluded by subset_of on %q", ErrMetadataPolicyConflict, attr)
		}
	}

	// Cross-check add against subset_of: added values must be allowed by subset_of.
	if p.SubsetOf != nil && len(p.Add) > 0 {
		if !isSliceSuperset(p.SubsetOf, p.Add) {
			return p, fmt.Errorf("%w: add contains values excluded by subset_of on %q", ErrMetadataPolicyConflict, attr)
		}
	}

	// Cross-check value against one_of, subset_of, superset_of.
	if p.Value != nil {
		if p.OneOf != nil && !sliceContainsJSON(p.OneOf, p.Value) {
			return p, fmt.Errorf("%w: fixed value %v not in one_of on %q", ErrMetadataPolicyConflict, p.Value, attr)
		}
		if p.SubsetOf != nil {
			valSlice, ok := toAnySlice(p.Value)
			if !ok || !isSliceSuperset(p.SubsetOf, valSlice) {
				return p, fmt.Errorf("%w: fixed value %v violates subset_of on %q", ErrMetadataPolicyConflict, p.Value, attr)
			}
		}
		if len(p.SupersetOf) > 0 {
			valSlice, ok := toAnySlice(p.Value)
			if !ok || !isSliceSuperset(valSlice, p.SupersetOf) {
				return p, fmt.Errorf("%w: fixed value %v violates superset_of on %q", ErrMetadataPolicyConflict, p.Value, attr)
			}
		}
	}

	// Cross-check default against one_of, subset_of, superset_of.
	if p.Default != nil {
		if p.OneOf != nil && !sliceContainsJSON(p.OneOf, p.Default) {
			return p, fmt.Errorf("%w: default %v not in one_of on %q", ErrMetadataPolicyConflict, p.Default, attr)
		}
		if p.SubsetOf != nil {
			defSlice, ok := toAnySlice(p.Default)
			if !ok || !isSliceSuperset(p.SubsetOf, defSlice) {
				return p, fmt.Errorf("%w: default %v violates subset_of on %q", ErrMetadataPolicyConflict, p.Default, attr)
			}
		}
		if len(p.SupersetOf) > 0 {
			defSlice, ok := toAnySlice(p.Default)
			if !ok || !isSliceSuperset(defSlice, p.SupersetOf) {
				return p, fmt.Errorf("%w: default %v violates superset_of on %q", ErrMetadataPolicyConflict, p.Default, attr)
			}
		}
	}

	// If essential=true and subset_of is explicitly empty with no value override, no non-empty array can satisfy it.
	if p.Essential != nil && *p.Essential && p.SubsetOf != nil && len(p.SubsetOf) == 0 && p.Value == nil {
		return p, fmt.Errorf("%w: essential=true conflicts with empty subset_of on %q", ErrMetadataPolicyConflict, attr)
	}

	return p, nil
}

// ApplyMetadataPolicy applies a combined MetadataPolicy to leafMetadata (keyed by entity type),
// returning a new resolved metadata map or ErrMetadataPolicyViolation if any leaf attribute
// violates one_of, subset_of, superset_of, or essential.
func ApplyMetadataPolicy(policy MetadataPolicy, leafMetadata map[string]map[string]any) (map[string]map[string]any, error) {
	resolved := cloneEntityMetadataMap(leafMetadata)
	if resolved == nil {
		resolved = make(map[string]map[string]any)
	}
	if len(policy) == 0 {
		return resolved, nil
	}

	entityTypes := make([]string, 0, len(policy))
	for et := range policy {
		entityTypes = append(entityTypes, et)
	}
	sort.Strings(entityTypes)

	for _, et := range entityTypes {
		entityMeta, exists := resolved[et]
		if !exists {
			// Per OpenID Federation 1.0 Section 6.1.4, a policy for an entity type applies
			// only when the leaf entity possesses metadata for that entity type.
			continue
		}
		entityPol := policy[et]
		attrs := make([]string, 0, len(entityPol))
		for k := range entityPol {
			attrs = append(attrs, k)
		}
		sort.Strings(attrs)

		for _, attr := range attrs {
			p := entityPol[attr]
			if _, err := validateSingleAttributePolicy(attr, p); err != nil {
				return nil, err
			}

			val, present := entityMeta[attr]

			// Step 1: value operator unconditionally sets/replaces the parameter.
			if p.Value != nil {
				val = cloneJSONValue(p.Value)
				present = true
				entityMeta[attr] = val
			}

			// Step 2: add operator appends missing values to array parameter (or initializes it).
			if len(p.Add) > 0 && p.Value == nil {
				if !present || val == nil {
					val = cloneAnySlice(p.Add)
					present = true
					entityMeta[attr] = val
				} else {
					curSlice, ok := toAnySlice(val)
					if !ok {
						return nil, fmt.Errorf("%w: %s.%s expected array for add operator", ErrMetadataPolicyViolation, et, attr)
					}
					val = sliceUnion(curSlice, p.Add)
					entityMeta[attr] = val
				}
			}

			// Step 3: default operator populates the parameter if still absent.
			if (!present || val == nil) && p.Default != nil {
				val = cloneJSONValue(p.Default)
				present = true
				entityMeta[attr] = val
			}

			// Step 4: essential check.
			isEssential := p.Essential != nil && *p.Essential
			if !present || val == nil || isEmptyMetadataValue(val) {
				if isEssential {
					return nil, fmt.Errorf("%w: missing essential metadata parameter %s.%s", ErrMetadataPolicyViolation, et, attr)
				}
				continue
			}

			// Step 5: one_of check (scalar).
			if p.OneOf != nil {
				if _, isSlice := toAnySlice(val); isSlice {
					return nil, fmt.Errorf("%w: %s.%s must be scalar for one_of", ErrMetadataPolicyViolation, et, attr)
				}
				if !sliceContainsJSON(p.OneOf, val) {
					return nil, fmt.Errorf("%w: %s.%s value %v not in one_of %v", ErrMetadataPolicyViolation, et, attr, val, p.OneOf)
				}
			}

			// Step 6: subset_of check (every element in leaf array must be in p.SubsetOf).
			if p.SubsetOf != nil {
				curSlice, ok := toAnySlice(val)
				if !ok {
					return nil, fmt.Errorf("%w: %s.%s must be an array for subset_of", ErrMetadataPolicyViolation, et, attr)
				}
				if !isSliceSuperset(p.SubsetOf, curSlice) {
					return nil, fmt.Errorf("%w: %s.%s values %v violate subset_of %v", ErrMetadataPolicyViolation, et, attr, curSlice, p.SubsetOf)
				}
				entityMeta[attr] = curSlice
			}

			// Step 7: superset_of check (leaf array must contain every element of p.SupersetOf).
			if len(p.SupersetOf) > 0 {
				curSlice, ok := toAnySlice(val)
				if !ok {
					return nil, fmt.Errorf("%w: %s.%s must be an array for superset_of", ErrMetadataPolicyViolation, et, attr)
				}
				if !isSliceSuperset(curSlice, p.SupersetOf) {
					return nil, fmt.Errorf("%w: %s.%s values %v missing required superset_of elements %v", ErrMetadataPolicyViolation, et, attr, curSlice, p.SupersetOf)
				}
				entityMeta[attr] = curSlice
			}
		}
	}

	return resolved, nil
}

func isEmptyMetadataValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return s == ""
	}
	if sl, ok := toAnySlice(v); ok {
		return len(sl) == 0
	}
	return false
}

func toAnySlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return cloneAnySlice(s), true
	case []string:
		out := make([]any, len(s))
		for i := range s {
			out[i] = s[i]
		}
		return out, true
	case []int:
		out := make([]any, len(s))
		for i := range s {
			out[i] = s[i]
		}
		return out, true
	default:
		return nil, false
	}
}

func cloneAttributePolicy(p MetadataAttributePolicy) MetadataAttributePolicy {
	cp := MetadataAttributePolicy{
		Value:      cloneJSONValue(p.Value),
		Add:        cloneAnySlice(p.Add),
		Default:    cloneJSONValue(p.Default),
		OneOf:      cloneAnySlice(p.OneOf),
		SubsetOf:   cloneAnySlice(p.SubsetOf),
		SupersetOf: cloneAnySlice(p.SupersetOf),
	}
	if p.Essential != nil {
		cp.Essential = BoolPtr(*p.Essential)
	}
	return cp
}

func cloneEntityMetadataMap(m map[string]map[string]any) map[string]map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(m))
	for et, attrs := range m {
		if attrs == nil {
			out[et] = nil
			continue
		}
		sub := make(map[string]any, len(attrs))
		for k, v := range attrs {
			sub[k] = cloneJSONValue(v)
		}
		out[et] = sub
	}
	return out
}

func cloneAnySlice(in []any) []any {
	if in == nil {
		return nil
	}
	out := make([]any, len(in))
	for i := range in {
		out[i] = cloneJSONValue(in[i])
	}
	return out
}

func cloneJSONValue(v any) any {
	switch val := v.(type) {
	case nil:
		return nil
	case []any:
		return cloneAnySlice(val)
	case []string:
		out := make([]any, len(val))
		for i := range val {
			out[i] = val[i]
		}
		return out
	case map[string]any:
		cp := make(map[string]any, len(val))
		for k, elem := range val {
			cp[k] = cloneJSONValue(elem)
		}
		return cp
	default:
		return val
	}
}

func toFloat64Number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func jsonValuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if fa, okA := toFloat64Number(a); okA {
		if fb, okB := toFloat64Number(b); okB {
			return fa == fb
		}
		return false
	}
	if sa, okA := a.(string); okA {
		sb, okB := b.(string)
		return okB && sa == sb
	}
	if ba, okA := a.(bool); okA {
		bb, okB := b.(bool)
		return okB && ba == bb
	}
	if sla, okA := toAnySlice(a); okA {
		slb, okB := toAnySlice(b)
		if !okB || len(sla) != len(slb) {
			return false
		}
		for i := range sla {
			if !jsonValuesEqual(sla[i], slb[i]) {
				return false
			}
		}
		return true
	}
	ma, okA := a.(map[string]any)
	mb, okB := b.(map[string]any)
	if okA && okB {
		if len(ma) != len(mb) {
			return false
		}
		for k, va := range ma {
			vb, exists := mb[k]
			if !exists || !jsonValuesEqual(va, vb) {
				return false
			}
		}
		return true
	}
	return false
}

func sliceContainsJSON(haystack []any, needle any) bool {
	for _, item := range haystack {
		if jsonValuesEqual(item, needle) {
			return true
		}
	}
	return false
}

func sliceUnion(a, b []any) []any {
	out := make([]any, 0, len(a)+len(b))
	for _, item := range a {
		if !sliceContainsJSON(out, item) {
			out = append(out, cloneJSONValue(item))
		}
	}
	for _, item := range b {
		if !sliceContainsJSON(out, item) {
			out = append(out, cloneJSONValue(item))
		}
	}
	return out
}

func sliceIntersection(a, b []any) []any {
	out := make([]any, 0, min(len(a), len(b)))
	for _, item := range a {
		if sliceContainsJSON(b, item) && !sliceContainsJSON(out, item) {
			out = append(out, cloneJSONValue(item))
		}
	}
	return out
}

func isSliceSuperset(superset, subset []any) bool {
	for _, item := range subset {
		if !sliceContainsJSON(superset, item) {
			return false
		}
	}
	return true
}

// -----------------------------------------------------------------------------
// OpenID Federation 1.0 Trust Marks (`trust-mark+jwt`) & Authority HTTP Server
// -----------------------------------------------------------------------------

// TrustMarkClaims represents an OpenID Federation 1.0 Trust Mark (`typ: "trust-mark+jwt"`).
// Supports both `trust_mark_id` and `id` claim names across OpenID Federation 1.0 drafts/final.
type TrustMarkClaims struct {
	TrustMarkID string `json:"trust_mark_id,omitempty"`
	ID          string `json:"id,omitempty"`
	Iss         string `json:"iss"`
	Sub         string `json:"sub"`
	Iat         int64  `json:"iat"`
	Exp         int64  `json:"exp,omitempty"`
	LogoURI     string `json:"logo_uri,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Delegation  string `json:"delegation,omitempty"`
}

// EffectiveID returns TrustMarkID if present, otherwise ID.
func (c TrustMarkClaims) EffectiveID() string {
	if s := strings.TrimSpace(c.TrustMarkID); s != "" {
		return s
	}
	return strings.TrimSpace(c.ID)
}

// IssueTrustMark signs an OpenID Federation 1.0 Trust Mark JWT (`typ: "trust-mark+jwt"`).
func IssueTrustMark(claims TrustMarkClaims, kid string, signer crypto.Signer) (string, error) {
	tmID := claims.EffectiveID()
	if tmID == "" || strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Sub) == "" {
		return "", fmt.Errorf("%w: trust_mark_id/id, iss, and sub are required", ErrTrustMarkInvalid)
	}
	if claims.TrustMarkID == "" {
		claims.TrustMarkID = tmID
	}
	if claims.ID == "" {
		claims.ID = tmID
	}
	if claims.Iat <= 0 {
		claims.Iat = time.Now().UTC().Unix()
	}
	if claims.Exp != 0 && claims.Exp <= claims.Iat {
		return "", fmt.Errorf("%w: exp must be greater than iat", ErrTrustMarkInvalid)
	}
	return signCompactJWS(TypTrustMark, kid, claims, signer)
}

// VerifyTrustMark verifies a `trust-mark+jwt` against issuerJWKS, checks temporal validity at now,
// and (when trustAnchor is provided) enforces `trust_mark_issuers` delegation on the Trust Anchor.
func VerifyTrustMark(compactJWT string, issuerJWKS FederationJWKS, trustAnchor *EntityStatementClaims, now time.Time) (TrustMarkClaims, error) {
	_, payloadBytes, err := verifyCompactJWS(compactJWT, TypTrustMark, issuerJWKS, true)
	if err != nil {
		return TrustMarkClaims{}, fmt.Errorf("%w: %v", ErrTrustMarkInvalid, err)
	}
	var claims TrustMarkClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return TrustMarkClaims{}, fmt.Errorf("%w: %v", ErrTrustMarkInvalid, err)
	}
	tmID := claims.EffectiveID()
	if tmID == "" || strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Sub) == "" {
		return TrustMarkClaims{}, ErrTrustMarkInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	unixNow := now.Unix()
	if claims.Iat > unixNow || (claims.Exp > 0 && unixNow >= claims.Exp) {
		return TrustMarkClaims{}, fmt.Errorf("%w: trust mark expired or future-dated", ErrTrustMarkInvalid)
	}
	if claims.TrustMarkID == "" {
		claims.TrustMarkID = tmID
	}
	if claims.ID == "" {
		claims.ID = tmID
	}

	if trustAnchor != nil && len(trustAnchor.TrustMarkIssuers) > 0 {
		allowedIssuers, restricted := trustAnchor.TrustMarkIssuers[tmID]
		if restricted {
			if !slices.Contains(allowedIssuers, "*") && !slices.Contains(allowedIssuers, claims.Iss) {
				return TrustMarkClaims{}, fmt.Errorf("%w: issuer %q not delegated for %q", ErrTrustMarkUnauthorizedIssuer, claims.Iss, tmID)
			}
		} else if claims.Iss != trustAnchor.Sub {
			return TrustMarkClaims{}, fmt.Errorf("%w: trust mark %q not listed in trust_mark_issuers for third-party issuer %q",
				ErrTrustMarkUnauthorizedIssuer, tmID, claims.Iss)
		}
	}

	return claims, nil
}

// ResolveResponseClaims represents the signed `application/resolve-response+jwt` returned by GET /federation/resolve.
type ResolveResponseClaims struct {
	Iss        string                    `json:"iss"`
	Sub        string                    `json:"sub"`
	Iat        int64                     `json:"iat"`
	Exp        int64                     `json:"exp"`
	Metadata   map[string]map[string]any `json:"metadata"`
	TrustMarks []TrustMarkAttachment     `json:"trust_marks,omitempty"`
	TrustChain []string                  `json:"trust_chain"`
}

// ParseAndVerifyResolveResponse verifies a signed `resolve-response+jwt` returned by `/federation/resolve`.
func ParseAndVerifyResolveResponse(compactJWT string, resolverJWKS FederationJWKS, now time.Time) (ResolveResponseClaims, error) {
	_, payloadBytes, err := verifyCompactJWS(compactJWT, TypResolveResponse, resolverJWKS, true)
	if err != nil {
		return ResolveResponseClaims{}, err
	}
	var claims ResolveResponseClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return ResolveResponseClaims{}, fmt.Errorf("%w: %v", ErrFederationInvalidJWT, err)
	}
	if err := checkFederationStatementTime(claims.Iat, claims.Exp, now); err != nil {
		return ResolveResponseClaims{}, err
	}
	return claims, nil
}

type subordinateRecord struct {
	sub            string
	statementJWT   string
	claims         EntityStatementClaims
	entityTypes    []string
	trustMarkIDs   []string
	trustChainJWTs map[string][]string // anchorID -> full chain [LeafConfig, ..., AnchorConfig]
}

// FederationAuthorityServer implements an OpenID Federation 1.0 Trust Anchor / Intermediate Authority HTTP server:
//   - GET /.well-known/openid-federation (`application/entity-statement+jwt`)
//   - GET /federation/fetch              (`application/entity-statement+jwt`)
//   - GET /federation/list               (`application/json`)
//   - GET /federation/resolve            (`application/resolve-response+jwt`)
//   - GET /federation/trust_mark_status  (`application/json`)
type FederationAuthorityServer struct {
	mu               sync.RWMutex
	entityID         string
	kid              string
	signer           crypto.Signer
	jwks             FederationJWKS
	clock            func() time.Time
	entityConfig     EntityStatementClaims
	entityConfigJWT  string
	subordinates     map[string]subordinateRecord
	pinnedAnchors    map[string]FederationJWKS
	issuedTrustMarks map[string]TrustMarkClaims // "sub|tmID" -> claims
	revokedMarks     map[string]bool            // "sub|tmID" -> true
}

// NewFederationAuthorityServer creates an OpenID Federation 1.0 authority server for entityID.
func NewFederationAuthorityServer(entityID, kid string, signer crypto.Signer, pubJWK FederationJWK, clock func() time.Time) (*FederationAuthorityServer, error) {
	eid := strings.TrimRight(strings.TrimSpace(entityID), "/")
	if eid == "" || strings.TrimSpace(kid) == "" || signer == nil {
		return nil, ErrFederationInvalidJWT
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	jwks := FederationJWKS{Keys: []FederationJWK{pubJWK}}
	now := clock()
	cfgClaims := EntityStatementClaims{
		Iss:  eid,
		Sub:  eid,
		Iat:  now.Unix(),
		Exp:  now.Add(24 * time.Hour).Unix(),
		JWKS: jwks,
		Metadata: map[string]map[string]any{
			"federation_entity": {
				"federation_fetch_endpoint":             eid + "/federation/fetch",
				"federation_list_endpoint":              eid + "/federation/list",
				"federation_resolve_endpoint":           eid + "/federation/resolve",
				"federation_trust_mark_status_endpoint": eid + "/federation/trust_mark_status",
			},
		},
	}
	cfgJWT, err := SignEntityStatement(cfgClaims, kid, signer)
	if err != nil {
		return nil, err
	}
	srv := &FederationAuthorityServer{
		entityID:         eid,
		kid:              kid,
		signer:           signer,
		jwks:             jwks,
		clock:            clock,
		entityConfig:     cfgClaims,
		entityConfigJWT:  cfgJWT,
		subordinates:     make(map[string]subordinateRecord),
		pinnedAnchors:    map[string]FederationJWKS{eid: jwks},
		issuedTrustMarks: make(map[string]TrustMarkClaims),
		revokedMarks:     make(map[string]bool),
	}
	return srv, nil
}

// EntityConfigurationJWT returns the server's current signed `/.well-known/openid-federation` JWT.
func (s *FederationAuthorityServer) EntityConfigurationJWT() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.entityConfigJWT
}

// SetEntityConfiguration updates and re-signs the authority's self-issued Entity Configuration.
func (s *FederationAuthorityServer) SetEntityConfiguration(claims EntityStatementClaims) error {
	claims.Iss = s.entityID
	claims.Sub = s.entityID
	if len(claims.JWKS.Keys) == 0 {
		claims.JWKS = s.jwks
	}
	jwtStr, err := SignEntityStatement(claims, s.kid, s.signer)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.entityConfig = claims
	s.entityConfigJWT = jwtStr
	s.pinnedAnchors[s.entityID] = claims.JWKS
	s.mu.Unlock()
	return nil
}

// PinTrustAnchor registers a trusted Trust Anchor's JWKS for `/federation/resolve`.
func (s *FederationAuthorityServer) PinTrustAnchor(anchorEntityID string, jwks FederationJWKS) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pinnedAnchors[strings.TrimRight(strings.TrimSpace(anchorEntityID), "/")] = jwks
}

// RegisterSubordinate signs and stores a Subordinate Statement for `claims.Sub`, along with optional
// leaf entity types/trust marks for `/federation/list` and optional pre-assembled trust chain for `/federation/resolve`.
func (s *FederationAuthorityServer) RegisterSubordinate(claims EntityStatementClaims, entityTypes []string, trustMarkIDs []string, leafConfigJWT string) (string, error) {
	claims.Iss = s.entityID
	sub := strings.TrimSpace(claims.Sub)
	if sub == "" || sub == s.entityID {
		return "", ErrFederationInvalidJWT
	}
	stmtJWT, err := SignEntityStatement(claims, s.kid, s.signer)
	if err != nil {
		return "", err
	}

	s.mu.Lock()
	rec := s.subordinates[sub]
	rec.sub = sub
	rec.statementJWT = stmtJWT
	rec.claims = claims
	rec.entityTypes = slices.Clone(entityTypes)
	rec.trustMarkIDs = slices.Clone(trustMarkIDs)
	if rec.trustChainJWTs == nil {
		rec.trustChainJWTs = make(map[string][]string)
	}
	if strings.TrimSpace(leafConfigJWT) != "" {
		rec.trustChainJWTs[s.entityID] = []string{leafConfigJWT, stmtJWT, s.entityConfigJWT}
	}
	s.subordinates[sub] = rec
	s.mu.Unlock()
	return stmtJWT, nil
}

// RegisterTrustChain associates an explicit trust chain `[LeafConfigJWT, ..., TrustAnchorConfigJWT]`
// for `(leafSub, anchorID)` to be verified and served by `GET /federation/resolve`.
func (s *FederationAuthorityServer) RegisterTrustChain(leafSub, anchorID string, chainJWTs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := strings.TrimSpace(leafSub)
	anc := strings.TrimRight(strings.TrimSpace(anchorID), "/")
	rec := s.subordinates[sub]
	rec.sub = sub
	if rec.trustChainJWTs == nil {
		rec.trustChainJWTs = make(map[string][]string)
	}
	rec.trustChainJWTs[anc] = slices.Clone(chainJWTs)
	s.subordinates[sub] = rec
}

// IssueAndRecordTrustMark signs a Trust Mark and records its active status on this authority server.
func (s *FederationAuthorityServer) IssueAndRecordTrustMark(claims TrustMarkClaims) (string, error) {
	claims.Iss = s.entityID
	tmJWT, err := IssueTrustMark(claims, s.kid, s.signer)
	if err != nil {
		return "", err
	}
	tmID := claims.EffectiveID()
	key := strings.TrimSpace(claims.Sub) + "|" + tmID
	s.mu.Lock()
	s.issuedTrustMarks[key] = claims
	delete(s.revokedMarks, key)
	s.mu.Unlock()
	return tmJWT, nil
}

// RevokeTrustMark marks a previously issued trust mark for `(sub, trustMarkID)` as revoked.
func (s *FederationAuthorityServer) RevokeTrustMark(sub, trustMarkID string) {
	key := strings.TrimSpace(sub) + "|" + strings.TrimSpace(trustMarkID)
	s.mu.Lock()
	s.revokedMarks[key] = true
	s.mu.Unlock()
}

// Handler returns an `http.Handler` serving the 5 OpenID Federation 1.0 endpoints.
func (s *FederationAuthorityServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-federation", s.handleEntityConfiguration)
	mux.HandleFunc("/federation/fetch", s.handleFetch)
	mux.HandleFunc("/federation/list", s.handleList)
	mux.HandleFunc("/federation/resolve", s.handleResolve)
	mux.HandleFunc("/federation/trust_mark_status", s.handleTrustMarkStatus)
	return mux
}

func writeFederationJSONError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

func (s *FederationAuthorityServer) handleEntityConfiguration(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFederationJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
		return
	}
	s.mu.RLock()
	jwtStr := s.entityConfigJWT
	s.mu.RUnlock()

	w.Header().Set("Content-Type", MediaTypeEntityStatement)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(jwtStr))
}

func (s *FederationAuthorityServer) handleFetch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFederationJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
		return
	}
	sub := strings.TrimSpace(r.URL.Query().Get("sub"))
	iss := strings.TrimRight(strings.TrimSpace(r.URL.Query().Get("iss")), "/")
	if sub == "" {
		writeFederationJSONError(w, http.StatusBadRequest, "invalid_request", "missing sub query parameter")
		return
	}
	if iss != "" && iss != s.entityID {
		writeFederationJSONError(w, http.StatusNotFound, "not_found", "issuer mismatch")
		return
	}

	s.mu.RLock()
	rec, ok := s.subordinates[sub]
	s.mu.RUnlock()
	if !ok || rec.statementJWT == "" {
		writeFederationJSONError(w, http.StatusNotFound, "not_found", "subordinate statement not found")
		return
	}

	w.Header().Set("Content-Type", MediaTypeEntityStatement)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(rec.statementJWT))
}

func (s *FederationAuthorityServer) handleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFederationJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
		return
	}
	filterType := strings.TrimSpace(r.URL.Query().Get("entity_type"))
	filterTM := strings.TrimSpace(r.URL.Query().Get("trust_mark_id"))
	trustMarkedOnly := r.URL.Query().Get("trust_marked") == "true"

	s.mu.RLock()
	out := make([]string, 0, len(s.subordinates))
	for sub, rec := range s.subordinates {
		if rec.statementJWT == "" {
			continue
		}
		if filterType != "" && !slices.Contains(rec.entityTypes, filterType) {
			continue
		}
		if filterTM != "" && !slices.Contains(rec.trustMarkIDs, filterTM) {
			continue
		}
		if trustMarkedOnly && len(rec.trustMarkIDs) == 0 {
			continue
		}
		out = append(out, sub)
	}
	s.mu.RUnlock()
	sort.Strings(out)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}

func (s *FederationAuthorityServer) handleResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFederationJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
		return
	}
	sub := strings.TrimSpace(r.URL.Query().Get("sub"))
	anchor := strings.TrimRight(strings.TrimSpace(r.URL.Query().Get("anchor")), "/")
	if anchor == "" {
		anchor = strings.TrimRight(strings.TrimSpace(r.URL.Query().Get("trust_anchor")), "/")
	}
	entityTypeFilter := strings.TrimSpace(r.URL.Query().Get("type"))
	if sub == "" || anchor == "" {
		writeFederationJSONError(w, http.StatusBadRequest, "invalid_request", "sub and anchor parameters are required")
		return
	}

	s.mu.RLock()
	rec, hasSub := s.subordinates[sub]
	chainJWTs := rec.trustChainJWTs[anchor]
	anchorJWKS, hasAnchor := s.pinnedAnchors[anchor]
	now := s.clock()
	s.mu.RUnlock()

	if !hasAnchor {
		writeFederationJSONError(w, http.StatusBadRequest, "invalid_trust_anchor", "untrusted anchor")
		return
	}
	if !hasSub || len(chainJWTs) == 0 {
		writeFederationJSONError(w, http.StatusNotFound, "not_found", "no resolvable trust chain for subject")
		return
	}

	verified, err := VerifyTrustChain(chainJWTs, anchor, anchorJWKS, now)
	if err != nil {
		writeFederationJSONError(w, http.StatusBadRequest, "invalid_trust_chain", err.Error())
		return
	}

	meta := verified.ResolvedMetadata
	if entityTypeFilter != "" {
		filtered := make(map[string]map[string]any, 1)
		if m, ok := verified.ResolvedMetadata[entityTypeFilter]; ok {
			filtered[entityTypeFilter] = m
		}
		meta = filtered
	}

	respClaims := ResolveResponseClaims{
		Iss:        s.entityID,
		Sub:        sub,
		Iat:        now.Unix(),
		Exp:        verified.ExpiresAt.Unix(),
		Metadata:   meta,
		TrustMarks: verified.Chain[0].TrustMarks,
		TrustChain: chainJWTs,
	}
	signedResp, err := signCompactJWS(TypResolveResponse, s.kid, respClaims, s.signer)
	if err != nil {
		writeFederationJSONError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}

	w.Header().Set("Content-Type", MediaTypeResolveResponse)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(signedResp))
}

func (s *FederationAuthorityServer) handleTrustMarkStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeFederationJSONError(w, http.StatusMethodNotAllowed, "invalid_request", "GET or POST required")
		return
	}
	tmJWT := strings.TrimSpace(r.URL.Query().Get("trust_mark"))
	sub := strings.TrimSpace(r.URL.Query().Get("sub"))
	tmID := strings.TrimSpace(r.URL.Query().Get("trust_mark_id"))
	if tmID == "" {
		tmID = strings.TrimSpace(r.URL.Query().Get("id"))
	}

	now := s.clock()
	active := false
	statusLabel := "not_found"

	if tmJWT != "" {
		s.mu.RLock()
		jwks := s.jwks
		taCfg := s.entityConfig
		s.mu.RUnlock()

		claims, err := VerifyTrustMark(tmJWT, jwks, &taCfg, now)
		if err == nil {
			key := claims.Sub + "|" + claims.EffectiveID()
			s.mu.RLock()
			revoked := s.revokedMarks[key]
			s.mu.RUnlock()
			if revoked {
				statusLabel = "revoked"
			} else {
				active = true
				statusLabel = "active"
			}
		} else {
			statusLabel = "invalid"
		}
	} else if sub != "" && tmID != "" {
		key := sub + "|" + tmID
		s.mu.RLock()
		claims, issued := s.issuedTrustMarks[key]
		revoked := s.revokedMarks[key]
		s.mu.RUnlock()

		switch {
		case revoked:
			statusLabel = "revoked"
		case !issued:
			statusLabel = "not_found"
		case claims.Exp > 0 && now.Unix() >= claims.Exp:
			statusLabel = "expired"
		default:
			active = true
			statusLabel = "active"
		}
	} else {
		writeFederationJSONError(w, http.StatusBadRequest, "invalid_request", "provide trust_mark JWT or (sub, trust_mark_id)")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"active": active,
		"status": statusLabel,
	})
}

// -----------------------------------------------------------------------------
// IETF OAuth 2.0 Attestation-Based Client Authentication
// (`OAuth-Client-Attestation` + `OAuth-Client-Attestation-PoP`)
// -----------------------------------------------------------------------------

// AttestationConfirmation holds the `cnf` key confirmation object binding a client instance public key.
type AttestationConfirmation struct {
	JWK FederationJWK `json:"jwk"`
}

// ClientAttestationClaims represents the JWT payload of `OAuth-Client-Attestation` (`typ: "oauth-client-attestation+jwt"`).
type ClientAttestationClaims struct {
	Iss     string                  `json:"iss"`               // Trusted Attester identifier
	Sub     string                  `json:"sub"`               // OAuth 2.0 client_id
	Iat     int64                   `json:"iat"`
	Nbf     int64                   `json:"nbf,omitempty"`
	Exp     int64                   `json:"exp"`
	Cnf     AttestationConfirmation `json:"cnf"`               // Bound client instance public key
	Posture map[string]any          `json:"posture,omitempty"` // Attested hardware/OS/app posture claims
}

// ClientAttestationPoPClaims represents the JWT payload of `OAuth-Client-Attestation-PoP` (`typ: "oauth-client-attestation-pop+jwt"`).
type ClientAttestationPoPClaims struct {
	Iss       string `json:"iss"`                 // Must equal client_id (`sub` of attestation)
	Aud       string `json:"aud"`                 // Authorization server issuer identifier
	Jti       string `json:"jti"`                 // Anti-replay unique token ID
	Iat       int64  `json:"iat"`
	Exp       int64  `json:"exp,omitempty"`
	Challenge string `json:"challenge,omitempty"` // Optional AS-issued nonce challenge
}

// VerifiedClientAttestation holds the authenticated client identity, bound public JWK, and attested posture.
type VerifiedClientAttestation struct {
	ClientID   string         `json:"client_id"`
	Attester   string         `json:"attester"`
	InstanceJWK FederationJWK `json:"instance_jwk"`
	PoPJTI     string         `json:"pop_jti"`
	Challenge  string         `json:"challenge,omitempty"`
	Posture    map[string]any `json:"posture,omitempty"`
	ExpiresAt  time.Time      `json:"expires_at"`
}

// IssueClientAttestation signs an `oauth-client-attestation+jwt` with the Attester's private key.
func IssueClientAttestation(claims ClientAttestationClaims, attesterKid string, attesterSigner crypto.Signer) (string, error) {
	if strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Sub) == "" {
		return "", fmt.Errorf("%w: iss and sub (client_id) are required", ErrAttestationInvalid)
	}
	if _, err := claims.Cnf.JWK.PublicKey(); err != nil {
		return "", fmt.Errorf("%w: invalid cnf.jwk: %v", ErrAttestationInvalid, err)
	}
	if claims.Exp <= 0 || claims.Exp <= claims.Iat {
		return "", fmt.Errorf("%w: exp must be greater than iat", ErrAttestationInvalid)
	}
	return signCompactJWS(TypClientAttestation, attesterKid, claims, attesterSigner)
}

// CreateClientAttestationPoP signs an `oauth-client-attestation-pop+jwt` with the client instance's private key.
func CreateClientAttestationPoP(claims ClientAttestationPoPClaims, instanceKid string, instanceSigner crypto.Signer) (string, error) {
	if strings.TrimSpace(claims.Iss) == "" || strings.TrimSpace(claims.Aud) == "" || strings.TrimSpace(claims.Jti) == "" {
		return "", fmt.Errorf("%w: iss, aud, and jti are required", ErrAttestationPoPInvalid)
	}
	if claims.Iat <= 0 {
		return "", fmt.Errorf("%w: iat is required", ErrAttestationPoPInvalid)
	}
	return signCompactJWS(TypClientAttestationPoP, instanceKid, claims, instanceSigner)
}

type jtiReplayItem struct {
	key       string
	expiresAt time.Time
}

type boundedJTIStrikeRegister struct {
	mu      sync.Mutex
	maxSize int
	ll      *list.List               // front = most recently inserted, back = oldest/LRU
	index   map[string]*list.Element // key -> element
}

func newBoundedJTIStrikeRegister(maxSize int) *boundedJTIStrikeRegister {
	if maxSize <= 0 {
		maxSize = 16384
	}
	return &boundedJTIStrikeRegister{
		maxSize: maxSize,
		ll:      list.New(),
		index:   make(map[string]*list.Element, min(maxSize, 1024)),
	}
}

// checkAndRecord returns false if key is already active (replay detected!), otherwise records it with expiresAt.
func (r *boundedJTIStrikeRegister) checkAndRecord(key string, now, expiresAt time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	if elem, exists := r.index[key]; exists {
		item := elem.Value.(jtiReplayItem)
		if now.Before(item.expiresAt) {
			return false
		}
		r.ll.Remove(elem)
		delete(r.index, key)
	}

	// Evict expired entries from the back first; if still full, evict oldest LRU entry.
	for r.ll.Len() >= r.maxSize {
		back := r.ll.Back()
		if back == nil {
			break
		}
		old := back.Value.(jtiReplayItem)
		r.ll.Remove(back)
		delete(r.index, old.key)
	}

	elem := r.ll.PushFront(jtiReplayItem{key: key, expiresAt: expiresAt})
	r.index[key] = elem
	return true
}

// ClientAttestationVerifierConfig configures ClientAttestationVerifier.
type ClientAttestationVerifierConfig struct {
	AuthorizationServerIssuer string
	TrustedAttesters          map[string]FederationJWKS
	MaxPoPAge                 time.Duration
	ClockSkew                 time.Duration
	MaxReplayEntries          int
	RequireChallenge          bool
	Clock                     func() time.Time
}

// ClientAttestationVerifier validates IETF OAuth 2.0 `OAuth-Client-Attestation` and
// `OAuth-Client-Attestation-PoP` HTTP headers with anti-replay `jti` strike protection.
type ClientAttestationVerifier struct {
	mu               sync.RWMutex
	asIssuer         string
	trustedAttesters map[string]FederationJWKS
	maxPoPAge        time.Duration
	clockSkew        time.Duration
	requireChallenge bool
	clock            func() time.Time
	replay           *boundedJTIStrikeRegister
	challenges       *boundedJTIStrikeRegister
}

// NewClientAttestationVerifier constructs a configured ClientAttestationVerifier.
func NewClientAttestationVerifier(cfg ClientAttestationVerifierConfig) *ClientAttestationVerifier {
	maxAge := cfg.MaxPoPAge
	if maxAge <= 0 {
		maxAge = 5 * time.Minute
	}
	skew := cfg.ClockSkew
	if skew < 0 {
		skew = 0
	}
	if cfg.Clock == nil {
		cfg.Clock = func() time.Time { return time.Now().UTC() }
	}
	attesters := make(map[string]FederationJWKS, len(cfg.TrustedAttesters))
	for k, v := range cfg.TrustedAttesters {
		attesters[strings.TrimSpace(k)] = v
	}
	return &ClientAttestationVerifier{
		asIssuer:         strings.TrimSpace(cfg.AuthorizationServerIssuer),
		trustedAttesters: attesters,
		maxPoPAge:        maxAge,
		clockSkew:        skew,
		requireChallenge: cfg.RequireChallenge,
		clock:            cfg.Clock,
		replay:           newBoundedJTIStrikeRegister(cfg.MaxReplayEntries),
		challenges:       newBoundedJTIStrikeRegister(cfg.MaxReplayEntries),
	}
}

// AddTrustedAttester registers or updates a trusted Client Attester's JWKS.
func (v *ClientAttestationVerifier) AddTrustedAttester(attesterIssuer string, jwks FederationJWKS) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.trustedAttesters[strings.TrimSpace(attesterIssuer)] = jwks
}

// IssueChallenge generates and records a fresh cryptographic challenge nonce valid for maxPoPAge.
func (v *ClientAttestationVerifier) IssueChallenge() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	nonce := "chal-" + hex.EncodeToString(raw[:])
	now := v.clock()
	v.challenges.checkAndRecord(nonce, now, now.Add(v.maxPoPAge+v.clockSkew))
	return nonce
}

// VerifyHeaders validates `OAuth-Client-Attestation` and `OAuth-Client-Attestation-PoP` from HTTP headers.
// If expectedChallenge is non-empty, `pop.challenge` must match expectedChallenge.
func (v *ClientAttestationVerifier) VerifyHeaders(h http.Header, expectedChallenge string) (VerifiedClientAttestation, error) {
	if h == nil {
		return VerifiedClientAttestation{}, ErrAttestationInvalid
	}
	attJWT := strings.TrimSpace(h.Get(HeaderClientAttestation))
	popJWT := strings.TrimSpace(h.Get(HeaderClientAttestationPoP))
	if attJWT == "" {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: missing %s header", ErrAttestationInvalid, HeaderClientAttestation)
	}
	if popJWT == "" {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: missing %s header", ErrAttestationPoPInvalid, HeaderClientAttestationPoP)
	}
	return v.VerifyTokens(attJWT, popJWT, expectedChallenge, v.clock())
}

// VerifyTokens validates an `OAuth-Client-Attestation` JWT and its companion `OAuth-Client-Attestation-PoP` JWT at time now.
func (v *ClientAttestationVerifier) VerifyTokens(attestationJWT, popJWT, expectedChallenge string, now time.Time) (VerifiedClientAttestation, error) {
	if now.IsZero() {
		now = v.clock()
	}
	unixNow := now.Unix()
	skewSec := int64(v.clockSkew / time.Second)

	// 1. Inspect Attestation JWT to determine Attester `iss`, look up trusted Attester JWKS, and verify signature.
	_, _, attPayloadPreview, _, err := splitCompactJWS(attestationJWT)
	if err != nil {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: %v", ErrAttestationInvalid, err)
	}
	var attClaims ClientAttestationClaims
	if err := json.Unmarshal(attPayloadPreview, &attClaims); err != nil {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: %v", ErrAttestationInvalid, err)
	}
	attesterIss := strings.TrimSpace(attClaims.Iss)
	clientID := strings.TrimSpace(attClaims.Sub)
	if attesterIss == "" || clientID == "" {
		return VerifiedClientAttestation{}, ErrAttestationInvalid
	}

	v.mu.RLock()
	attesterJWKS, trusted := v.trustedAttesters[attesterIss]
	asIssuer := v.asIssuer
	maxPoPAge := v.maxPoPAge
	requireChal := v.requireChallenge
	v.mu.RUnlock()

	if !trusted {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: %q", ErrAttestationUntrustedIssuer, attesterIss)
	}

	if _, _, err := verifyCompactJWS(attestationJWT, TypClientAttestation, attesterJWKS, true); err != nil {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: %v", ErrAttestationInvalid, err)
	}

	// Check Attestation temporal validity (iat, nbf, exp).
	if attClaims.Exp <= 0 || unixNow-skewSec >= attClaims.Exp || attClaims.Iat > unixNow+skewSec {
		return VerifiedClientAttestation{}, ErrAttestationExpired
	}
	if attClaims.Nbf > 0 && unixNow+skewSec < attClaims.Nbf {
		return VerifiedClientAttestation{}, ErrAttestationExpired
	}

	// Validate cnf.jwk public key inside attestation.
	if _, err := attClaims.Cnf.JWK.PublicKey(); err != nil {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: invalid cnf.jwk: %v", ErrAttestationInvalid, err)
	}

	// 2. Verify PoP JWT signature using the bound client instance key (`cnf.jwk`)!
	cnfJWKS := FederationJWKS{Keys: []FederationJWK{attClaims.Cnf.JWK}}
	_, popPayloadBytes, err := verifyCompactJWS(popJWT, TypClientAttestationPoP, cnfJWKS, false)
	if err != nil {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: %v", ErrAttestationPoPInvalid, err)
	}

	var popClaims ClientAttestationPoPClaims
	if err := json.Unmarshal(popPayloadBytes, &popClaims); err != nil {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: %v", ErrAttestationPoPInvalid, err)
	}

	// Verify PoP `iss` == Attestation `sub` (client_id), `aud` == Authorization Server issuer, and `jti` non-empty.
	if strings.TrimSpace(popClaims.Iss) != clientID {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: PoP iss %q != attested sub %q", ErrAttestationPoPInvalid, popClaims.Iss, clientID)
	}
	if asIssuer != "" && strings.TrimSpace(popClaims.Aud) != asIssuer {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: PoP aud %q != expected %q", ErrAttestationAudienceMismatch, popClaims.Aud, asIssuer)
	}
	jti := strings.TrimSpace(popClaims.Jti)
	if jti == "" {
		return VerifiedClientAttestation{}, fmt.Errorf("%w: missing PoP jti", ErrAttestationPoPInvalid)
	}

	// Enforce bounded `iat` freshness window and optional `exp` on PoP.
	maxAgeSec := int64(maxPoPAge / time.Second)
	if popClaims.Iat <= 0 || popClaims.Iat > unixNow+skewSec || unixNow-popClaims.Iat > maxAgeSec+skewSec {
		return VerifiedClientAttestation{}, ErrAttestationExpired
	}
	if popClaims.Exp > 0 && unixNow-skewSec >= popClaims.Exp {
		return VerifiedClientAttestation{}, ErrAttestationExpired
	}

	// Enforce optional server-issued challenge nonce.
	expChal := strings.TrimSpace(expectedChallenge)
	if expChal != "" {
		if popClaims.Challenge != expChal {
			return VerifiedClientAttestation{}, ErrAttestationChallengeMismatch
		}
	} else if requireChal {
		if strings.TrimSpace(popClaims.Challenge) == "" {
			return VerifiedClientAttestation{}, ErrAttestationChallengeMismatch
		}
		// Consume single-use server-issued challenge from v.challenges:
		// IssueChallenge inserted it into v.challenges, so checkAndRecord will return false if valid & unexpired,
		// and we remove it so a challenge cannot be reused across distinct PoPs if single-use, OR verify presence:
		v.challenges.mu.Lock()
		elem, exists := v.challenges.index[popClaims.Challenge]
		validChal := false
		if exists {
			item := elem.Value.(jtiReplayItem)
			if now.Before(item.expiresAt) {
				validChal = true
			}
			v.challenges.ll.Remove(elem)
			delete(v.challenges.index, popClaims.Challenge)
		}
		v.challenges.mu.Unlock()
		if !validChal {
			return VerifiedClientAttestation{}, ErrAttestationChallengeMismatch
		}
	}

	// 3. Enforce bounded LRU/TTL `jti` anti-replay strike register!
	replayKey := clientID + "|" + jti
	ttlExpiry := now.Add(maxPoPAge + v.clockSkew)
	if !v.replay.checkAndRecord(replayKey, now, ttlExpiry) {
		return VerifiedClientAttestation{}, ErrAttestationPoPReplay
	}

	var postureCopy map[string]any
	if attClaims.Posture != nil {
		postureCopy = cloneJSONValue(attClaims.Posture).(map[string]any)
	}

	return VerifiedClientAttestation{
		ClientID:    clientID,
		Attester:    attesterIss,
		InstanceJWK: attClaims.Cnf.JWK,
		PoPJTI:      jti,
		Challenge:   popClaims.Challenge,
		Posture:     postureCopy,
		ExpiresAt:   time.Unix(attClaims.Exp, 0).UTC(),
	}, nil
}

type attestedClientContextKey struct{}

// AttestedClientFromContext retrieves the VerifiedClientAttestation attached by ClientAttestationVerifier.Middleware.
func AttestedClientFromContext(ctx context.Context) (VerifiedClientAttestation, bool) {
	if ctx == nil {
		return VerifiedClientAttestation{}, false
	}
	val, ok := ctx.Value(attestedClientContextKey{}).(VerifiedClientAttestation)
	return val, ok
}

// Middleware returns an `http.Handler` enforcing OAuth 2.0 Attestation-Based Client Authentication
// on incoming HTTP requests via `OAuth-Client-Attestation` and `OAuth-Client-Attestation-PoP` headers.
func (v *ClientAttestationVerifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expectedChallenge := strings.TrimSpace(r.Header.Get(HeaderAttestationChallenge))
		verified, err := v.VerifyHeaders(r.Header, expectedChallenge)
		if err != nil {
			errCode := "invalid_client"
			if errors.Is(err, ErrAttestationChallengeMismatch) {
				errCode = "use_attestation_challenge"
			}
			writeFederationJSONError(w, http.StatusUnauthorized, errCode, err.Error())
			return
		}
		ctx := context.WithValue(r.Context(), attestedClientContextKey{}, verified)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
