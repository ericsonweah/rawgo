package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. IETF JOSE Composite Hybrid Post-Quantum Signatures (MLDSA65-Ed25519)
//    (draft-ietf-jose-pq-composite-sigs / FIPS 204 ML-DSA-65 + RFC 8032 Ed25519)
// ============================================================================

const (
	// AlgMLDSA65Ed25519 is the JOSE `alg` header identifier for composite FIPS 204 ML-DSA-65 + Ed25519.
	AlgMLDSA65Ed25519 = "MLDSA65-Ed25519"

	// CompositePQJWKKty is the RFC 9864 Algorithm Key Pair (`AKP`) key type used for composite PQ JWKs.
	CompositePQJWKKty = "AKP"

	// CompositePQPrefix is the 32-byte ASCII domain-separation prefix per draft-ietf-jose-pq-composite-sigs.
	CompositePQPrefix = "CompositeAlgorithmSignatures2025"

	// CompositePQDomainMLDSA65Ed25519 is the domain label bound into both ML-DSA-65 and Ed25519 signatures.
	CompositePQDomainMLDSA65Ed25519 = "JOSE-MLDSA65-Ed25519"

	// CompositePQSeedSize is the 64-byte deterministic seed length (`mldsa65_seed[32] || ed25519_seed[32]`).
	CompositePQSeedSize = mldsa.PrivateKeySize + ed25519.SeedSize // 64

	// CompositePQMLDSA65PublicKeySize is the FIPS 204 ML-DSA-65 public key byte length (1952).
	CompositePQMLDSA65PublicKeySize = mldsa.MLDSA65PublicKeySize // 1952

	// CompositePQEd25519PublicKeySize is the RFC 8032 Ed25519 public key byte length (32).
	CompositePQEd25519PublicKeySize = ed25519.PublicKeySize // 32

	// CompositePQPublicKeySize is the combined raw composite public key byte length (1984).
	CompositePQPublicKeySize = CompositePQMLDSA65PublicKeySize + CompositePQEd25519PublicKeySize // 1984

	// CompositePQMLDSA65SignatureSize is the FIPS 204 ML-DSA-65 signature byte length (3309).
	CompositePQMLDSA65SignatureSize = mldsa.MLDSA65SignatureSize // 3309

	// CompositePQEd25519SignatureSize is the RFC 8032 Ed25519 signature byte length (64).
	CompositePQEd25519SignatureSize = ed25519.SignatureSize // 64

	// CompositePQSignatureSize is the combined `sig_mldsa65 (3309B) || sig_ed25519 (64B)` byte length (3373).
	CompositePQSignatureSize = CompositePQMLDSA65SignatureSize + CompositePQEd25519SignatureSize // 3373

	maxCompositePQJWTBytes = 65536
)

var forbiddenCompositeJWKPrivateMembers = []string{
	"d", "p", "q", "dp", "dq", "qi", "oth", "k",
	"priv", "seed", "d_mldsa65", "d_ed25519", "private_key",
}

// CompositePQPublicKeyProvider is implemented by both *CompositePQPublicKey and *CompositePQKeyPair.
type CompositePQPublicKeyProvider interface {
	CompositePublicKey() *CompositePQPublicKey
}

// CompositePQPublicKey holds the public halves of an `MLDSA65-Ed25519` composite key.
type CompositePQPublicKey struct {
	KID              string
	MLDSAPublicKey   *mldsa.PublicKey
	Ed25519PublicKey ed25519.PublicKey
}

// CompositePublicKey satisfies CompositePQPublicKeyProvider.
func (pk *CompositePQPublicKey) CompositePublicKey() *CompositePQPublicKey {
	if pk == nil {
		return nil
	}
	return pk.Clone()
}

// Clone returns an independent copy of CompositePQPublicKey.
func (pk *CompositePQPublicKey) Clone() *CompositePQPublicKey {
	if pk == nil || pk.MLDSAPublicKey == nil || len(pk.Ed25519PublicKey) != ed25519.PublicKeySize {
		return nil
	}
	return &CompositePQPublicKey{
		KID:              pk.KID,
		MLDSAPublicKey:   pk.MLDSAPublicKey, // mldsa.PublicKey is immutable & concurrency-safe
		Ed25519PublicKey: bytes.Clone(pk.Ed25519PublicKey),
	}
}

// Bytes returns the 1984-byte concatenation `pk_mldsa65 (1952B) || pk_ed25519 (32B)`.
func (pk *CompositePQPublicKey) Bytes() ([]byte, error) {
	if pk == nil || pk.MLDSAPublicKey == nil || len(pk.Ed25519PublicKey) != ed25519.PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	mlBytes := pk.MLDSAPublicKey.Bytes()
	if len(mlBytes) != CompositePQMLDSA65PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	out := make([]byte, CompositePQPublicKeySize)
	copy(out[:CompositePQMLDSA65PublicKeySize], mlBytes)
	copy(out[CompositePQMLDSA65PublicKeySize:], pk.Ed25519PublicKey)
	return out, nil
}

// Thumbprint computes the canonical RFC 7638 SHA-256 JWK Thumbprint (`jkt`) for pk.
func (pk *CompositePQPublicKey) Thumbprint() (string, error) {
	jwk, err := ExportCompositePQJWK(pk)
	if err != nil {
		return "", err
	}
	return ComputeCompositePQJWKThumbprint(jwk)
}

// CompositePQKeyPair combines Go 1.27 stdlib `crypto/mldsa` (`ML-DSA-65`) and `crypto/ed25519`
// into a single domain-separated hybrid post-quantum signing identity.
// String(), GoString(), and MarshalJSON() redact secret material.
type CompositePQKeyPair struct {
	KID         string
	mldsaPriv   *mldsa.PrivateKey
	ed25519Priv ed25519.PrivateKey
	pub         *CompositePQPublicKey
}

// String redacts secret key material from logs and formatted strings.
func (kp *CompositePQKeyPair) String() string {
	if kp == nil {
		return "<nil>"
	}
	return fmt.Sprintf("CompositePQKeyPair{KID:%q, Alg:%q, [REDACTED]}", kp.KID, AlgMLDSA65Ed25519)
}

// GoString redacts secret key material from `%#v` formatting.
func (kp *CompositePQKeyPair) GoString() string { return kp.String() }

// MarshalJSON exports only safe public metadata and redacts private seeds.
func (kp *CompositePQKeyPair) MarshalJSON() ([]byte, error) {
	if kp == nil {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any{
		"kid":     kp.KID,
		"alg":     AlgMLDSA65Ed25519,
		"private": "[REDACTED]",
	})
}

// CompositePublicKey satisfies CompositePQPublicKeyProvider.
func (kp *CompositePQKeyPair) CompositePublicKey() *CompositePQPublicKey {
	if kp == nil || kp.pub == nil {
		return nil
	}
	cp := kp.pub.Clone()
	if cp != nil && strings.TrimSpace(kp.KID) != "" {
		cp.KID = strings.TrimSpace(kp.KID)
	}
	return cp
}

// PublicKey returns a cloned CompositePQPublicKey for verification and JWK export.
func (kp *CompositePQKeyPair) PublicKey() *CompositePQPublicKey {
	return kp.CompositePublicKey()
}

// Thumbprint returns the RFC 7638 SHA-256 JWK thumbprint (`jkt`) for kp's public key.
func (kp *CompositePQKeyPair) Thumbprint() (string, error) {
	pub := kp.CompositePublicKey()
	if pub == nil {
		return "", ErrInvalidCompositePQKey
	}
	return pub.Thumbprint()
}

// Seed exports a fresh copy of the 64-byte `mldsa65_seed (32B) || ed25519_seed (32B)` seed.
func (kp *CompositePQKeyPair) Seed() ([]byte, error) {
	if kp == nil || kp.mldsaPriv == nil || len(kp.ed25519Priv) != ed25519.PrivateKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	out := make([]byte, CompositePQSeedSize)
	copy(out[:mldsa.PrivateKeySize], kp.mldsaPriv.Bytes())
	copy(out[mldsa.PrivateKeySize:], kp.ed25519Priv.Seed())
	return out, nil
}

// GenerateCompositePQKeyPair generates a fresh `MLDSA65-Ed25519` hybrid key pair using `crypto/rand`.
func GenerateCompositePQKeyPair() (*CompositePQKeyPair, error) {
	var seed64 [CompositePQSeedSize]byte
	if _, err := io.ReadFull(rand.Reader, seed64[:]); err != nil {
		return nil, fmt.Errorf("auth: composite PQ CSPRNG read failed: %w", err)
	}
	defer clear(seed64[:])
	return DeriveCompositePQKeyPair(seed64[:])
}

// DeriveCompositePQKeyPair deterministically derives an `MLDSA65-Ed25519` hybrid key pair
// from a 64-byte seed (`seed64[0:32]` -> `mldsa.MLDSA65()`, `seed64[32:64]` -> `ed25519`).
func DeriveCompositePQKeyPair(seed64 []byte) (*CompositePQKeyPair, error) {
	if len(seed64) != CompositePQSeedSize {
		return nil, fmt.Errorf("%w: expected %d seed bytes, got %d", ErrInvalidCompositePQKey, CompositePQSeedSize, len(seed64))
	}
	mlPriv, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed64[:mldsa.PrivateKeySize])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ML-DSA-65 seed: %v", ErrInvalidCompositePQKey, err)
	}
	edPriv := ed25519.NewKeyFromSeed(seed64[mldsa.PrivateKeySize:])
	edPub, ok := edPriv.Public().(ed25519.PublicKey)
	if !ok || len(edPub) != ed25519.PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	mlPub := mlPriv.PublicKey()

	canonicalJKT, err := pqCompThumbprintRaw(mlPub.Bytes(), edPub)
	if err != nil {
		return nil, err
	}
	pub := &CompositePQPublicKey{
		KID:              canonicalJKT,
		MLDSAPublicKey:   mlPub,
		Ed25519PublicKey: bytes.Clone(edPub),
	}
	return &CompositePQKeyPair{
		KID:         canonicalJKT,
		mldsaPriv:   mlPriv,
		ed25519Priv: edPriv,
		pub:         pub,
	}, nil
}

type canonicalCompositePQJWK struct {
	Alg      string `json:"alg"`
	Kty      string `json:"kty"`
	XEd25519 string `json:"x_ed25519"`
	XMLDSA65 string `json:"x_mldsa65"`
}

func pqCompThumbprintRaw(mlPubBytes, edPubBytes []byte) (string, error) {
	if len(mlPubBytes) != CompositePQMLDSA65PublicKeySize || len(edPubBytes) != CompositePQEd25519PublicKeySize {
		return "", ErrInvalidCompositePQKey
	}
	canonicalJSON, err := json.Marshal(canonicalCompositePQJWK{
		Alg:      AlgMLDSA65Ed25519,
		Kty:      CompositePQJWKKty,
		XEd25519: base64.RawURLEncoding.EncodeToString(edPubBytes),
		XMLDSA65: base64.RawURLEncoding.EncodeToString(mlPubBytes),
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonicalJSON)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// ExportCompositePQJWK exports the public `MLDSA65-Ed25519` JWK (`kty: "AKP"`, `alg: "MLDSA65-Ed25519"`,
// `x_mldsa65`, `x_ed25519`, `use: "sig"`, and optional `kid`).
func ExportCompositePQJWK(key CompositePQPublicKeyProvider) (map[string]any, error) {
	if key == nil {
		return nil, ErrInvalidCompositePQKey
	}
	pub := key.CompositePublicKey()
	if pub == nil || pub.MLDSAPublicKey == nil || len(pub.Ed25519PublicKey) != CompositePQEd25519PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	mlBytes := pub.MLDSAPublicKey.Bytes()
	if len(mlBytes) != CompositePQMLDSA65PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	jwk := map[string]any{
		"kty":       CompositePQJWKKty,
		"alg":       AlgMLDSA65Ed25519,
		"use":       "sig",
		"x_mldsa65": base64.RawURLEncoding.EncodeToString(mlBytes),
		"x_ed25519": base64.RawURLEncoding.EncodeToString(pub.Ed25519PublicKey),
	}
	if kid := strings.TrimSpace(pub.KID); kid != "" {
		jwk["kid"] = kid
	}
	return jwk, nil
}

func pqCompExportMinimalDPoPJWK(pub *CompositePQPublicKey) (map[string]any, error) {
	if pub == nil || pub.MLDSAPublicKey == nil || len(pub.Ed25519PublicKey) != CompositePQEd25519PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	mlBytes := pub.MLDSAPublicKey.Bytes()
	if len(mlBytes) != CompositePQMLDSA65PublicKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	return map[string]any{
		"kty":       CompositePQJWKKty,
		"alg":       AlgMLDSA65Ed25519,
		"x_mldsa65": base64.RawURLEncoding.EncodeToString(mlBytes),
		"x_ed25519": base64.RawURLEncoding.EncodeToString(pub.Ed25519PublicKey),
	}, nil
}

// ParseCompositePQJWK validates and parses a public `kty: "AKP"` / `alg: "MLDSA65-Ed25519"` composite JWK,
// strictly rejecting any embedded private or symmetric key parameters.
func ParseCompositePQJWK(jwk map[string]any) (*CompositePQPublicKey, error) {
	if len(jwk) == 0 {
		return nil, ErrInvalidCompositePQKey
	}
	for _, forbidden := range forbiddenCompositeJWKPrivateMembers {
		if _, exists := jwk[forbidden]; exists {
			return nil, fmt.Errorf("%w: public composite JWK must not contain private member %q", ErrInvalidCompositePQKey, forbidden)
		}
	}
	kty, _ := jwk["kty"].(string)
	alg, _ := jwk["alg"].(string)
	if kty != CompositePQJWKKty || alg != AlgMLDSA65Ed25519 {
		return nil, fmt.Errorf("%w: expected kty=%q alg=%q, got kty=%q alg=%q",
			ErrInvalidCompositePQKey, CompositePQJWKKty, AlgMLDSA65Ed25519, kty, alg)
	}
	xMLStr, okML := jwk["x_mldsa65"].(string)
	xEdStr, okEd := jwk["x_ed25519"].(string)
	if !okML || !okEd || xMLStr == "" || xEdStr == "" {
		return nil, fmt.Errorf("%w: missing x_mldsa65 or x_ed25519", ErrInvalidCompositePQKey)
	}
	mlBytes, err := pqCompDecodeStrictB64URL(xMLStr)
	if err != nil || len(mlBytes) != CompositePQMLDSA65PublicKeySize {
		return nil, fmt.Errorf("%w: invalid x_mldsa65 length (want %d)", ErrInvalidCompositePQKey, CompositePQMLDSA65PublicKeySize)
	}
	edBytes, err := pqCompDecodeStrictB64URL(xEdStr)
	if err != nil || len(edBytes) != CompositePQEd25519PublicKeySize {
		return nil, fmt.Errorf("%w: invalid x_ed25519 length (want %d)", ErrInvalidCompositePQKey, CompositePQEd25519PublicKeySize)
	}
	mlPub, err := mldsa.NewPublicKey(mldsa.MLDSA65(), mlBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ML-DSA-65 public key: %v", ErrInvalidCompositePQKey, err)
	}
	kid, _ := jwk["kid"].(string)
	kid = strings.TrimSpace(kid)
	if kid == "" {
		kid, _ = pqCompThumbprintRaw(mlBytes, edBytes)
	}
	return &CompositePQPublicKey{
		KID:              kid,
		MLDSAPublicKey:   mlPub,
		Ed25519PublicKey: edBytes,
	}, nil
}

// ComputeCompositePQJWKThumbprint computes the RFC 7638 canonical SHA-256 JWK Thumbprint
// over `{"alg":"MLDSA65-Ed25519","kty":"AKP","x_ed25519":"...","x_mldsa65":"..."}`.
func ComputeCompositePQJWKThumbprint(jwk map[string]any) (string, error) {
	pub, err := ParseCompositePQJWK(jwk)
	if err != nil {
		return "", err
	}
	return pqCompThumbprintRaw(pub.MLDSAPublicKey.Bytes(), pub.Ed25519PublicKey)
}

// BuildCompositePQSigningInput constructs the domain-separated composite message `M'`:
// `Prefix ("CompositeAlgorithmSignatures2025") || Domain ("JOSE-MLDSA65-Ed25519") || byte(len(ctx)) || ctx || signingInput`
// per draft-ietf-jose-pq-composite-sigs, preventing cross-protocol component signature stripping.
func BuildCompositePQSigningInput(signingInput []byte, context string) ([]byte, error) {
	if len(context) > 255 {
		return nil, fmt.Errorf("%w: composite signature context exceeds 255 bytes", ErrInvalidCompositePQSignature)
	}
	total := len(CompositePQPrefix) + len(CompositePQDomainMLDSA65Ed25519) + 1 + len(context) + len(signingInput)
	out := make([]byte, 0, total)
	out = append(out, CompositePQPrefix...)
	out = append(out, CompositePQDomainMLDSA65Ed25519...)
	out = append(out, byte(len(context)))
	out = append(out, context...)
	out = append(out, signingInput...)
	return out, nil
}

func pqCompSignInput(kp *CompositePQKeyPair, signingInput []byte, context string, deterministic bool) ([]byte, error) {
	if kp == nil || kp.mldsaPriv == nil || len(kp.ed25519Priv) != ed25519.PrivateKeySize {
		return nil, ErrInvalidCompositePQKey
	}
	mPrime, err := BuildCompositePQSigningInput(signingInput, context)
	if err != nil {
		return nil, err
	}
	mlOpts := &mldsa.Options{Context: CompositePQDomainMLDSA65Ed25519}
	var sigMLDSA []byte
	if deterministic {
		sigMLDSA, err = kp.mldsaPriv.SignDeterministic(mPrime, mlOpts)
	} else {
		sigMLDSA, err = kp.mldsaPriv.Sign(rand.Reader, mPrime, mlOpts)
	}
	if err != nil {
		return nil, fmt.Errorf("auth: ML-DSA-65 sign failed: %w", err)
	}
	sigEd := ed25519.Sign(kp.ed25519Priv, mPrime)
	if len(sigMLDSA) != CompositePQMLDSA65SignatureSize || len(sigEd) != CompositePQEd25519SignatureSize {
		return nil, ErrInvalidCompositePQSignature
	}
	combined := make([]byte, CompositePQSignatureSize)
	copy(combined[:CompositePQMLDSA65SignatureSize], sigMLDSA)
	copy(combined[CompositePQMLDSA65SignatureSize:], sigEd)
	return combined, nil
}

func pqCompVerifyInput(pub *CompositePQPublicKey, signingInput, sigBytes []byte, context string) error {
	if pub == nil || pub.MLDSAPublicKey == nil || len(pub.Ed25519PublicKey) != CompositePQEd25519PublicKeySize {
		return ErrInvalidCompositePQKey
	}
	if len(sigBytes) != CompositePQSignatureSize {
		return fmt.Errorf("%w: expected %d composite signature bytes, got %d",
			ErrInvalidCompositePQSignature, CompositePQSignatureSize, len(sigBytes))
	}
	mPrime, err := BuildCompositePQSigningInput(signingInput, context)
	if err != nil {
		return err
	}
	sigMLDSA := sigBytes[:CompositePQMLDSA65SignatureSize]
	sigEd := sigBytes[CompositePQMLDSA65SignatureSize:]

	// Always evaluate BOTH cryptographic verifications before returning so neither half can be bypassed or stripped.
	errPQ := mldsa.Verify(pub.MLDSAPublicKey, mPrime, sigMLDSA, &mldsa.Options{Context: CompositePQDomainMLDSA65Ed25519})
	okEd := ed25519.Verify(pub.Ed25519PublicKey, mPrime, sigEd)
	if errPQ != nil || !okEd {
		return ErrInvalidCompositePQSignature
	}
	return nil
}

// CompositePQSignOptions configures `SignCompositePQJWT`.
type CompositePQSignOptions struct {
	Typ           string
	KeyID         string
	Context       string
	EmbedJWK      bool
	Deterministic bool
	ExtraHeaders  map[string]any
}

// CompositePQVerifyOptions configures `VerifyCompositePQJWT`.
type CompositePQVerifyOptions struct {
	ExpectedTyp        string
	ExpectedIssuer     string
	ExpectedAudience   string
	Context            string
	ClockSkew          time.Duration
	SkipTimeValidation bool
	TrustedJWKS        []map[string]any
	Now                func() time.Time
}

// VerifiedCompositePQJWT holds the verified header, claims, and thumbprint of an `MLDSA65-Ed25519` JWT.
type VerifiedCompositePQJWT struct {
	Header    map[string]any `json:"header"`
	Claims    map[string]any `json:"claims"`
	Alg       string         `json:"alg"`
	Typ       string         `json:"typ"`
	KID       string         `json:"kid,omitempty"`
	JKT       string         `json:"jkt"`
	Issuer    string         `json:"iss,omitempty"`
	Subject   string         `json:"sub,omitempty"`
	Audience  []string       `json:"aud,omitempty"`
	JWTID     string         `json:"jti,omitempty"`
	IssuedAt  time.Time      `json:"iat,omitempty"`
	NotBefore time.Time      `json:"nbf,omitempty"`
	ExpiresAt time.Time      `json:"exp,omitempty"`
}

// SignCompositePQJWT signs a compact JWS/JWT with `alg: "MLDSA65-Ed25519"` using domain-separated
// FIPS 204 ML-DSA-65 + Ed25519 composite signatures.
func SignCompositePQJWT(kp *CompositePQKeyPair, claims map[string]any, opts *CompositePQSignOptions) (string, error) {
	if kp == nil || kp.mldsaPriv == nil || len(kp.ed25519Priv) != ed25519.PrivateKeySize {
		return "", ErrInvalidCompositePQKey
	}
	if claims == nil {
		claims = map[string]any{}
	}
	var cfg CompositePQSignOptions
	if opts != nil {
		cfg = *opts
	}
	typ := strings.TrimSpace(cfg.Typ)
	if typ == "" {
		typ = "JWT"
	}
	kid := strings.TrimSpace(cfg.KeyID)
	if kid == "" {
		kid = strings.TrimSpace(kp.KID)
	}

	header := make(map[string]any, len(cfg.ExtraHeaders)+4)
	for k, v := range cfg.ExtraHeaders {
		if k == "alg" || k == "crit" {
			continue
		}
		header[k] = v
	}
	header["alg"] = AlgMLDSA65Ed25519
	header["typ"] = typ
	if kid != "" {
		header["kid"] = kid
	}
	if cfg.EmbedJWK {
		jwk, err := pqCompExportMinimalDPoPJWK(kp.pub)
		if err != nil {
			return "", err
		}
		header["jwk"] = jwk
	}

	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	b64Hdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	b64Payload := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := []byte(b64Hdr + "." + b64Payload)

	sigBytes, err := pqCompSignInput(kp, signingInput, cfg.Context, cfg.Deterministic)
	if err != nil {
		return "", err
	}
	return b64Hdr + "." + b64Payload + "." + base64.RawURLEncoding.EncodeToString(sigBytes), nil
}

// VerifyCompositePQJWT parses and verifies a compact `MLDSA65-Ed25519` JWT, failing closed if EITHER
// the classical Ed25519 signature OR the post-quantum FIPS 204 ML-DSA-65 signature is invalid or stripped.
func VerifyCompositePQJWT(compactJWT string, pub CompositePQPublicKeyProvider, opts CompositePQVerifyOptions) (*VerifiedCompositePQJWT, error) {
	trimmed := strings.TrimSpace(compactJWT)
	if trimmed == "" || len(trimmed) > maxCompositePQJWTBytes || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, fmt.Errorf("%w: empty or oversized composite JWT", ErrInvalidToken)
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, fmt.Errorf("%w: malformed 3-part JWS structure", ErrInvalidToken)
	}

	hdrBytes, err := pqCompDecodeStrictB64URL(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64url header", ErrInvalidToken)
	}
	payloadBytes, err := pqCompDecodeStrictB64URL(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64url payload", ErrInvalidToken)
	}
	sigBytes, err := pqCompDecodeStrictB64URL(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid base64url signature", ErrInvalidCompositePQSignature)
	}

	var hdrMap map[string]any
	if err := json.Unmarshal(hdrBytes, &hdrMap); err != nil {
		return nil, fmt.Errorf("%w: malformed header JSON", ErrInvalidToken)
	}
	if _, hasCrit := hdrMap["crit"]; hasCrit {
		return nil, fmt.Errorf("%w: unsupported critical header extension", ErrInvalidToken)
	}
	alg, _ := hdrMap["alg"].(string)
	if alg != AlgMLDSA65Ed25519 {
		return nil, fmt.Errorf("%w: unexpected alg %q (want %q)", ErrInvalidCompositePQSignature, alg, AlgMLDSA65Ed25519)
	}
	typ, _ := hdrMap["typ"].(string)
	if expTyp := strings.TrimSpace(opts.ExpectedTyp); expTyp != "" && !strings.EqualFold(typ, expTyp) {
		return nil, fmt.Errorf("%w: unexpected typ %q (want %q)", ErrInvalidToken, typ, expTyp)
	}
	kid, _ := hdrMap["kid"].(string)

	resolvedPub, err := pqCompResolvePublicKey(pub, kid, opts.TrustedJWKS)
	if err != nil {
		return nil, err
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	if err := pqCompVerifyInput(resolvedPub, signingInput, sigBytes, opts.Context); err != nil {
		return nil, err
	}

	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	var claims map[string]any
	if err := dec.Decode(&claims); err != nil || claims == nil {
		return nil, fmt.Errorf("%w: malformed payload claims JSON", ErrInvalidToken)
	}

	iss, _ := claims["iss"].(string)
	sub, _ := claims["sub"].(string)
	jti, _ := claims["jti"].(string)
	audList := pqCompExtractAudience(claims["aud"])

	if expIss := strings.TrimSpace(opts.ExpectedIssuer); expIss != "" && iss != expIss {
		return nil, ErrInvalidIssuer
	}
	if expAud := strings.TrimSpace(opts.ExpectedAudience); expAud != "" && !slices.Contains(audList, expAud) {
		return nil, ErrInvalidAudience
	}

	var iatTime, nbfTime, expTime time.Time
	if iatSec, ok := pqHybridJSONInt64(claims["iat"]); ok {
		iatTime = time.Unix(iatSec, 0).UTC()
	}
	if nbfSec, ok := pqHybridJSONInt64(claims["nbf"]); ok {
		nbfTime = time.Unix(nbfSec, 0).UTC()
	}
	if expSec, ok := pqHybridJSONInt64(claims["exp"]); ok {
		expTime = time.Unix(expSec, 0).UTC()
	}

	if !opts.SkipTimeValidation {
		now := time.Now().UTC()
		if opts.Now != nil {
			now = opts.Now().UTC()
		}
		skew := opts.ClockSkew
		if skew <= 0 {
			skew = 60 * time.Second
		}
		if !expTime.IsZero() && now.After(expTime.Add(skew)) {
			return nil, ErrTokenExpired
		}
		if !nbfTime.IsZero() && now.Add(skew).Before(nbfTime) {
			return nil, fmt.Errorf("%w: token is not yet valid (nbf)", ErrInvalidToken)
		}
		if !iatTime.IsZero() && iatTime.After(now.Add(skew)) {
			return nil, fmt.Errorf("%w: token iat is in the future", ErrInvalidToken)
		}
	}

	jkt, err := resolvedPub.Thumbprint()
	if err != nil {
		return nil, err
	}

	return &VerifiedCompositePQJWT{
		Header:    hdrMap,
		Claims:    claims,
		Alg:       alg,
		Typ:       typ,
		KID:       kid,
		JKT:       jkt,
		Issuer:    iss,
		Subject:   sub,
		Audience:  audList,
		JWTID:     jti,
		IssuedAt:  iatTime,
		NotBefore: nbfTime,
		ExpiresAt: expTime,
	}, nil
}

func pqCompResolvePublicKey(pub CompositePQPublicKeyProvider, kid string, trustedJWKS []map[string]any) (*CompositePQPublicKey, error) {
	if pub != nil {
		if resolved := pub.CompositePublicKey(); resolved != nil {
			return resolved, nil
		}
	}
	for _, rawJWK := range trustedJWKS {
		candidate, err := ParseCompositePQJWK(rawJWK)
		if err != nil {
			continue
		}
		if kid == "" || candidate.KID == kid {
			return candidate, nil
		}
	}
	return nil, ErrInvalidCompositePQKey
}

func pqCompExtractAudience(raw any) []string {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{v}
	case []string:
		return slices.Clone(v)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func pqCompDecodeStrictB64URL(s string) ([]byte, error) {
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "=+/\r\n\t ") {
		return nil, ErrInvalidToken
	}
	return base64.RawURLEncoding.DecodeString(s)
}

// ============================================================================
// 2. Post-Quantum Sender-Constrained RFC 9449 DPoP (MLDSA65-Ed25519)
// ============================================================================

// PQDPoPProofOptions configures `CreatePQDPoPProof`.
type PQDPoPProofOptions struct {
	Method        string
	TargetURI     string
	AccessToken   string
	Nonce         string
	JWTID         string
	IssuedAt      time.Time
	Deterministic bool
}

// PQDPoPVerifyOptions configures `VerifyPQDPoPProof` and `VerifyPQDPoPProofString`.
type PQDPoPVerifyOptions struct {
	ExpectedMethod        string
	ExpectedHTU           string
	ExpectedAccessToken   string
	ExpectedJKT           string
	ExpectedTokenClaims   map[string]any
	RequireNonce          bool
	ExpectedNonce         string
	NonceSecret           []byte
	NonceTTL              time.Duration
	NonceVerifier         func(nonce string, now time.Time) bool
	MaxClockSkew          time.Duration
	ReplayCache           *DPoPReplayCache
	DisableReplayCache    bool
	TrustForwardedHeaders bool
	Now                   func() time.Time
}

// BindCompositePQConfirmationJKT computes the RFC 7638 composite PQ JWK thumbprint for `key`
// and binds `claims["cnf"] = {"jkt": jkt}` for sender-constrained access tokens.
func BindCompositePQConfirmationJKT(claims map[string]any, key CompositePQPublicKeyProvider) (string, error) {
	if claims == nil {
		return "", fmt.Errorf("%w: nil claims map", ErrInvalidToken)
	}
	if key == nil || key.CompositePublicKey() == nil {
		return "", ErrInvalidCompositePQKey
	}
	jkt, err := key.CompositePublicKey().Thumbprint()
	if err != nil {
		return "", err
	}
	cnf, ok := claims["cnf"].(map[string]any)
	if !ok || cnf == nil {
		cnf = make(map[string]any, 1)
	}
	cnf["jkt"] = jkt
	claims["cnf"] = cnf
	return jkt, nil
}

// VerifyCompositePQTokenConfirmation verifies in constant time that `tokenClaims["cnf"]["jkt"]`
// is present and matches `proofJKT`.
func VerifyCompositePQTokenConfirmation(tokenClaims map[string]any, proofJKT string) error {
	if len(tokenClaims) == 0 || !isValidJWKThumbprint(proofJKT) {
		return ErrInvalidDPoPProof
	}
	cnf, ok := tokenClaims["cnf"].(map[string]any)
	if !ok {
		return ErrInvalidDPoPProof
	}
	tokenJKT, _ := cnf["jkt"].(string)
	if !isValidJWKThumbprint(tokenJKT) {
		return ErrInvalidDPoPProof
	}
	if subtle.ConstantTimeCompare([]byte(tokenJKT), []byte(proofJKT)) != 1 {
		return ErrInvalidDPoPProof
	}
	return nil
}

// CreatePQDPoPProof issues an RFC 9449 `typ: "dpop+jwt"` sender-constrained proof signed with
// `alg: "MLDSA65-Ed25519"`, embedding the public `AKP` composite JWK and binding `htm`, `htu`, `iat`, `jti`,
// optional `ath` (SHA-256 access-token hash), and optional server `nonce`.
func CreatePQDPoPProof(kp *CompositePQKeyPair, opts PQDPoPProofOptions) (string, error) {
	if kp == nil || kp.pub == nil || kp.mldsaPriv == nil || len(kp.ed25519Priv) != ed25519.PrivateKeySize {
		return "", ErrInvalidCompositePQKey
	}
	htm := strings.ToUpper(strings.TrimSpace(opts.Method))
	if htm == "" {
		return "", fmt.Errorf("%w: HTTP method (htm) is required", ErrInvalidDPoPProof)
	}
	normHTU, err := NormalizeDPoPHTU(opts.TargetURI)
	if err != nil {
		return "", err
	}
	iat := opts.IssuedAt
	if iat.IsZero() {
		iat = time.Now().UTC()
	} else {
		iat = iat.UTC()
	}
	jti := strings.TrimSpace(opts.JWTID)
	if jti == "" {
		var rnd [16]byte
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			return "", err
		}
		jti = base64.RawURLEncoding.EncodeToString(rnd[:])
	}

	pubJWK, err := pqCompExportMinimalDPoPJWK(kp.pub)
	if err != nil {
		return "", err
	}
	header := map[string]any{
		"typ": "dpop+jwt",
		"alg": AlgMLDSA65Ed25519,
		"jwk": pubJWK,
	}
	claims := map[string]any{
		"htm": htm,
		"htu": normHTU,
		"iat": iat.Unix(),
		"jti": jti,
	}
	if opts.AccessToken != "" {
		claims["ath"] = ComputeDPoPATH(opts.AccessToken)
	}
	if nonce := strings.TrimSpace(opts.Nonce); nonce != "" {
		claims["nonce"] = nonce
	}

	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	b64Hdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	b64Claims := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := []byte(b64Hdr + "." + b64Claims)

	sigBytes, err := pqCompSignInput(kp, signingInput, "", opts.Deterministic)
	if err != nil {
		return "", err
	}
	return b64Hdr + "." + b64Claims + "." + base64.RawURLEncoding.EncodeToString(sigBytes), nil
}

// VerifyPQDPoPProof validates the HTTP `DPoP` header on `r` signed with `MLDSA65-Ed25519` per RFC 9449 §4.3,
// verifying both the ML-DSA-65 and Ed25519 signatures, `htm`, `htu`, `iat`, `jti` replay cache, `ath`, and `cnf.jkt`.
func VerifyPQDPoPProof(r *http.Request, opts PQDPoPVerifyOptions) (*DPoPProofClaims, error) {
	if r == nil {
		return nil, ErrInvalidDPoPProof
	}
	vals := r.Header.Values("DPoP")
	if len(vals) == 0 {
		return nil, ErrDPoPRequired
	}
	if len(vals) > 1 {
		return nil, ErrInvalidDPoPProof
	}
	resolved := opts
	if strings.TrimSpace(resolved.ExpectedMethod) == "" {
		resolved.ExpectedMethod = r.Method
	}
	if strings.TrimSpace(resolved.ExpectedHTU) == "" {
		htu, err := ExtractRequestDPoPHTU(r, opts.TrustForwardedHeaders)
		if err != nil {
			return nil, ErrInvalidDPoPProof
		}
		resolved.ExpectedHTU = htu
	}
	return VerifyPQDPoPProofString(vals[0], resolved)
}

// VerifyPQDPoPProofString validates a compact `typ: "dpop+jwt"` proof string signed with `MLDSA65-Ed25519`.
func VerifyPQDPoPProofString(rawProof string, opts PQDPoPVerifyOptions) (*DPoPProofClaims, error) {
	trimmed := strings.TrimSpace(rawProof)
	if trimmed == "" || len(trimmed) > maxCompositePQJWTBytes || strings.ContainsAny(trimmed, " \t\r\n,") {
		return nil, ErrInvalidDPoPProof
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidDPoPProof
	}

	hdrBytes, err := pqCompDecodeStrictB64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	var hdr struct {
		Typ  string         `json:"typ"`
		Alg  string         `json:"alg"`
		JWK  map[string]any `json:"jwk"`
		Crit any            `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if hdr.Crit != nil || hdr.Typ != "dpop+jwt" || hdr.Alg != AlgMLDSA65Ed25519 || len(hdr.JWK) == 0 {
		return nil, ErrInvalidDPoPProof
	}

	compPub, err := ParseCompositePQJWK(hdr.JWK)
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	jkt, err := ComputeCompositePQJWKThumbprint(hdr.JWK)
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}

	sigBytes, err := pqCompDecodeStrictB64URL(parts[2])
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if err := pqCompVerifyInput(compPub, signingInput, sigBytes, ""); err != nil {
		return nil, ErrInvalidDPoPProof
	}

	payloadBytes, err := pqCompDecodeStrictB64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	var claims DPoPProofClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if claims.JWTID == "" || len(claims.JWTID) > 512 {
		return nil, ErrInvalidDPoPProof
	}

	expectedMethod := strings.ToUpper(strings.TrimSpace(opts.ExpectedMethod))
	if expectedMethod == "" || claims.HTTPMethod == "" ||
		subtle.ConstantTimeCompare([]byte(claims.HTTPMethod), []byte(expectedMethod)) != 1 {
		return nil, ErrInvalidDPoPProof
	}

	// RFC 9449 §4.3: proof htu MUST NOT include query or fragment components.
	if claims.HTTPTargetURI == "" || strings.ContainsAny(claims.HTTPTargetURI, "?#") {
		return nil, ErrInvalidDPoPProof
	}
	normProofHTU, err := NormalizeDPoPHTU(claims.HTTPTargetURI)
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	normExpectedHTU, err := NormalizeDPoPHTU(opts.ExpectedHTU)
	if err != nil {
		return nil, ErrInvalidDPoPProof
	}
	if len(normProofHTU) != len(normExpectedHTU) ||
		subtle.ConstantTimeCompare([]byte(normProofHTU), []byte(normExpectedHTU)) != 1 {
		return nil, ErrInvalidDPoPProof
	}

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	maxSkew := opts.MaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	if claims.IssuedAt <= 0 {
		return nil, ErrInvalidDPoPProof
	}
	iatTime := time.Unix(claims.IssuedAt, 0).UTC()
	if now.Sub(iatTime) > maxSkew || iatTime.Sub(now) > maxSkew {
		return nil, ErrInvalidDPoPProof
	}

	if opts.ExpectedAccessToken != "" {
		if claims.AccessTokenHash == "" {
			return nil, ErrInvalidDPoPProof
		}
		expectedATH := ComputeDPoPATH(opts.ExpectedAccessToken)
		if len(claims.AccessTokenHash) != len(expectedATH) ||
			subtle.ConstantTimeCompare([]byte(claims.AccessTokenHash), []byte(expectedATH)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
	}

	if expJKT := strings.TrimSpace(opts.ExpectedJKT); expJKT != "" {
		if len(jkt) != len(expJKT) || subtle.ConstantTimeCompare([]byte(jkt), []byte(expJKT)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
	}
	if len(opts.ExpectedTokenClaims) > 0 {
		if err := VerifyCompositePQTokenConfirmation(opts.ExpectedTokenClaims, jkt); err != nil {
			return nil, err
		}
	}

	if opts.RequireNonce {
		if claims.Nonce == "" {
			return nil, ErrDPoPNonceRequired
		}
		nonceValid := false
		switch {
		case opts.ExpectedNonce != "":
			nonceValid = len(claims.Nonce) == len(opts.ExpectedNonce) &&
				subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(opts.ExpectedNonce)) == 1
		case opts.NonceVerifier != nil:
			nonceValid = opts.NonceVerifier(claims.Nonce, now)
		case len(opts.NonceSecret) > 0:
			nonceValid = VerifyDPoPNonce(opts.NonceSecret, claims.Nonce, now, opts.NonceTTL, maxSkew)
		}
		if !nonceValid {
			return nil, ErrDPoPNonceRequired
		}
	}

	if !opts.DisableReplayCache {
		cache := opts.ReplayCache
		if cache == nil {
			cache = defaultDPoPReplayCache
		}
		replayKey := "pqdpop:" + jkt + ":" + claims.JWTID
		if !cache.CheckAndRecord(replayKey, now, now.Add(2*maxSkew+time.Minute)) {
			return nil, ErrInvalidDPoPProof
		}
	}

	pubJWKCopy, _ := pqCompExportMinimalDPoPJWK(compPub)
	claims.JKT = jkt
	claims.Alg = hdr.Alg
	claims.PublicJWK = pubJWKCopy
	return &claims, nil
}

// ============================================================================
// 3. RFC 9180 HPKE Encrypted Token / Assertion Envelopes (Go 1.27 crypto/hpke)
// ============================================================================

const (
	// HPKETokenEnvelopeVersion identifies the RFC 9180 HPKE confidential token envelope format.
	HPKETokenEnvelopeVersion = "hpke-v1"

	hpkeCompactPrefix    = "hpke1"
	hpkeContextInfoLabel = "rawgo-auth-hpke-envelope-v1"
)

// HPKETokenContext binds `issuer|audience|purpose` (plus optional extra context bytes)
// as authenticated additional data (`aad`) on RFC 9180 HPKE token/assertion envelopes.
type HPKETokenContext struct {
	Issuer     string
	Audience   string
	Purpose    string
	Additional []byte
}

// BuildHPKETokenAAD constructs the canonical length-framed `issuer|audience|purpose` AAD byte slice,
// preventing empty fields and delimiter-collision attacks.
func BuildHPKETokenAAD(ctx HPKETokenContext) ([]byte, error) {
	iss := strings.TrimSpace(ctx.Issuer)
	aud := strings.TrimSpace(ctx.Audience)
	purp := strings.TrimSpace(ctx.Purpose)
	if iss == "" || aud == "" || purp == "" {
		return nil, fmt.Errorf("%w: HPKETokenContext requires non-empty Issuer, Audience, and Purpose", ErrInvalidHPKEEnvelope)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "rawgo-hpke-aad-v1|%d:%s|%d:%s|%d:%s|", len(iss), iss, len(aud), aud, len(purp), purp)
	// Also append human-auditable `issuer|audience|purpose` tuple after length-framed binding.
	b.WriteString(iss)
	b.WriteByte('|')
	b.WriteString(aud)
	b.WriteByte('|')
	b.WriteString(purp)
	if len(ctx.Additional) > 0 {
		b.WriteByte('|')
		b.Write(ctx.Additional)
	}
	return b.Bytes(), nil
}

func hpkeBuildSuiteInfo(kid string, kemID, kdfID, aeadID uint16) []byte {
	return fmt.Appendf(nil, "%s|kid=%s|kem=0x%04x|kdf=0x%04x|aead=0x%04x",
		hpkeContextInfoLabel, strings.TrimSpace(kid), kemID, kdfID, aeadID)
}

// GenerateHPKERecipientKeyPair generates an RFC 9180 HPKE recipient key pair for `kem`
// (defaulting to the post-quantum hybrid `hpke.MLKEM768X25519()` X-Wing KEM when `kem == nil`).
func GenerateHPKERecipientKeyPair(kem hpke.KEM) (hpke.PublicKey, hpke.PrivateKey, error) {
	if kem == nil {
		kem = hpke.MLKEM768X25519()
	}
	priv, err := kem.GenerateKey()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidHPKEKey, err)
	}
	return priv.PublicKey(), priv, nil
}

// DeriveHPKERecipientKeyPair deterministically derives an RFC 9180 HPKE recipient key pair from `ikm`.
func DeriveHPKERecipientKeyPair(kem hpke.KEM, ikm []byte) (hpke.PublicKey, hpke.PrivateKey, error) {
	if kem == nil {
		kem = hpke.MLKEM768X25519()
	}
	if len(ikm) < 32 {
		return nil, nil, fmt.Errorf("%w: HPKE DeriveKeyPair requires at least 32 bytes of IKM", ErrInvalidHPKEKey)
	}
	priv, err := kem.DeriveKeyPair(ikm)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidHPKEKey, err)
	}
	return priv.PublicKey(), priv, nil
}

// HPKESealOptions configures optional KDF, AEAD, and key ID metadata for `SealHPKETokenEnvelope`.
type HPKESealOptions struct {
	KID  string
	KDF  hpke.KDF  // defaults to hpke.HKDFSHA256()
	AEAD hpke.AEAD // defaults to hpke.AES256GCM()
}

// HPKETokenEnvelope holds an RFC 9180 HPKE encapsulated key (`enc`) and AEAD-authenticated ciphertext (`ct`).
type HPKETokenEnvelope struct {
	Version         string `json:"v"`
	KID             string `json:"kid,omitempty"`
	KEMID           uint16 `json:"kem_id"`
	KDFID           uint16 `json:"kdf_id"`
	AEADID          uint16 `json:"aead_id"`
	EncapsulatedKey []byte `json:"enc"`
	Ciphertext      []byte `json:"ct"`
}

// Clone returns a deep copy of the HPKE token envelope.
func (e *HPKETokenEnvelope) Clone() *HPKETokenEnvelope {
	if e == nil {
		return nil
	}
	return &HPKETokenEnvelope{
		Version:         e.Version,
		KID:             e.KID,
		KEMID:           e.KEMID,
		KDFID:           e.KDFID,
		AEADID:          e.AEADID,
		EncapsulatedKey: bytes.Clone(e.EncapsulatedKey),
		Ciphertext:      bytes.Clone(e.Ciphertext),
	}
}

// EncodeCompact serializes an HPKETokenEnvelope into URL-safe compact notation:
// `hpke1.<kemHex>.<kdfHex>.<aeadHex>.<b64url(kid)>.<b64url(enc)>.<b64url(ct)>`.
func (e *HPKETokenEnvelope) EncodeCompact() (string, error) {
	if e == nil || e.Version != HPKETokenEnvelopeVersion || len(e.EncapsulatedKey) == 0 || len(e.Ciphertext) < 16 {
		return "", ErrInvalidHPKEEnvelope
	}
	return strings.Join([]string{
		hpkeCompactPrefix,
		fmt.Sprintf("%04x", e.KEMID),
		fmt.Sprintf("%04x", e.KDFID),
		fmt.Sprintf("%04x", e.AEADID),
		base64.RawURLEncoding.EncodeToString([]byte(e.KID)),
		base64.RawURLEncoding.EncodeToString(e.EncapsulatedKey),
		base64.RawURLEncoding.EncodeToString(e.Ciphertext),
	}, "."), nil
}

// DecodeHPKETokenEnvelopeCompact parses a compact `hpke1...` string into an `HPKETokenEnvelope`.
func DecodeHPKETokenEnvelopeCompact(compact string) (*HPKETokenEnvelope, error) {
	parts := strings.Split(strings.TrimSpace(compact), ".")
	if len(parts) != 7 || parts[0] != hpkeCompactPrefix {
		return nil, fmt.Errorf("%w: malformed hpke1 compact envelope", ErrInvalidHPKEEnvelope)
	}
	kemID, err1 := strconv.ParseUint(parts[1], 16, 16)
	kdfID, err2 := strconv.ParseUint(parts[2], 16, 16)
	aeadID, err3 := strconv.ParseUint(parts[3], 16, 16)
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, fmt.Errorf("%w: invalid HPKE suite hex identifiers", ErrInvalidHPKEEnvelope)
	}
	var kidBytes []byte
	if parts[4] != "" {
		var err error
		kidBytes, err = pqCompDecodeStrictB64URL(parts[4])
		if err != nil {
			return nil, fmt.Errorf("%w: invalid HPKE kid encoding", ErrInvalidHPKEEnvelope)
		}
	}
	enc, err := pqCompDecodeStrictB64URL(parts[5])
	if err != nil || len(enc) == 0 {
		return nil, fmt.Errorf("%w: invalid HPKE encapsulated key", ErrInvalidHPKEEnvelope)
	}
	ct, err := pqCompDecodeStrictB64URL(parts[6])
	if err != nil || len(ct) < 16 {
		return nil, fmt.Errorf("%w: invalid HPKE ciphertext", ErrInvalidHPKEEnvelope)
	}
	// Ensure hex strings were lowercase/canonical hex without sign prefixes.
	if _, err := hex.DecodeString(parts[1]); err != nil || len(parts[1]) != 4 {
		return nil, ErrInvalidHPKEEnvelope
	}
	return &HPKETokenEnvelope{
		Version:         HPKETokenEnvelopeVersion,
		KID:             string(kidBytes),
		KEMID:           uint16(kemID),
		KDFID:           uint16(kdfID),
		AEADID:          uint16(aeadID),
		EncapsulatedKey: enc,
		Ciphertext:      ct,
	}, nil
}

// SealHPKETokenEnvelope seals a confidential token or identity assertion to `recipientPub`
// using Go 1.27 stdlib `crypto/hpke` (`hpke.NewSender` + `Sender.Seal`) with authenticated `aad`
// context binding (`issuer|audience|purpose`).
func SealHPKETokenEnvelope(
	recipientPub hpke.PublicKey,
	plaintext []byte,
	tokenCtx HPKETokenContext,
	opts *HPKESealOptions,
) (*HPKETokenEnvelope, error) {
	if recipientPub == nil || recipientPub.KEM() == nil {
		return nil, ErrInvalidHPKEKey
	}
	if len(plaintext) == 0 {
		return nil, fmt.Errorf("%w: plaintext token/assertion cannot be empty", ErrInvalidHPKEEnvelope)
	}
	aad, err := BuildHPKETokenAAD(tokenCtx)
	if err != nil {
		return nil, err
	}

	kdf := hpke.HKDFSHA256()
	aead := hpke.AES256GCM()
	var kid string
	if opts != nil {
		kid = strings.TrimSpace(opts.KID)
		if opts.KDF != nil {
			kdf = opts.KDF
		}
		if opts.AEAD != nil {
			aead = opts.AEAD
		}
	}
	if aead.ID() == hpke.ExportOnly().ID() {
		return nil, fmt.Errorf("%w: ExportOnly AEAD cannot seal token envelopes", ErrInvalidHPKEEnvelope)
	}

	kemID := recipientPub.KEM().ID()
	info := hpkeBuildSuiteInfo(kid, kemID, kdf.ID(), aead.ID())
	enc, sender, err := hpke.NewSender(recipientPub, kdf, aead, info)
	if err != nil {
		return nil, fmt.Errorf("%w: hpke.NewSender failed: %v", ErrInvalidHPKEKey, err)
	}
	ct, err := sender.Seal(aad, plaintext)
	if err != nil {
		return nil, fmt.Errorf("%w: hpke Sender.Seal failed: %v", ErrInvalidHPKEEnvelope, err)
	}

	return &HPKETokenEnvelope{
		Version:         HPKETokenEnvelopeVersion,
		KID:             kid,
		KEMID:           kemID,
		KDFID:           kdf.ID(),
		AEADID:          aead.ID(),
		EncapsulatedKey: enc,
		Ciphertext:      ct,
	}, nil
}

// OpenHPKETokenEnvelope decapsulates and authenticates an `HPKETokenEnvelope` using Go 1.27 stdlib
// `crypto/hpke` (`hpke.NewRecipient` + `Recipient.Open`), rejecting tampered ciphertexts, mismatched KEMs,
// or mismatched `issuer|audience|purpose` `aad`.
func OpenHPKETokenEnvelope(
	recipientPriv hpke.PrivateKey,
	env *HPKETokenEnvelope,
	tokenCtx HPKETokenContext,
) ([]byte, error) {
	if recipientPriv == nil || recipientPriv.KEM() == nil {
		return nil, ErrInvalidHPKEKey
	}
	if env == nil || env.Version != HPKETokenEnvelopeVersion || len(env.EncapsulatedKey) == 0 || len(env.Ciphertext) < 16 {
		return nil, ErrInvalidHPKEEnvelope
	}
	if recipientPriv.KEM().ID() != env.KEMID {
		return nil, fmt.Errorf("%w: recipient KEM 0x%04x does not match envelope KEM 0x%04x",
			ErrInvalidHPKEEnvelope, recipientPriv.KEM().ID(), env.KEMID)
	}
	if env.AEADID == hpke.ExportOnly().ID() {
		return nil, ErrInvalidHPKEEnvelope
	}

	aad, err := BuildHPKETokenAAD(tokenCtx)
	if err != nil {
		return nil, err
	}
	kdf, err := hpke.NewKDF(env.KDFID)
	if err != nil {
		return nil, fmt.Errorf("%w: unsupported HPKE KDF 0x%04x", ErrInvalidHPKEEnvelope, env.KDFID)
	}
	aead, err := hpke.NewAEAD(env.AEADID)
	if err != nil {
		return nil, fmt.Errorf("%w: unsupported HPKE AEAD 0x%04x", ErrInvalidHPKEEnvelope, env.AEADID)
	}

	info := hpkeBuildSuiteInfo(env.KID, env.KEMID, env.KDFID, env.AEADID)
	recipient, err := hpke.NewRecipient(env.EncapsulatedKey, recipientPriv, kdf, aead, info)
	if err != nil {
		return nil, fmt.Errorf("%w: hpke.NewRecipient failed", ErrInvalidHPKEEnvelope)
	}
	plaintext, err := recipient.Open(aad, env.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: HPKE AEAD authentication failed", ErrInvalidHPKEEnvelope)
	}
	return plaintext, nil
}
