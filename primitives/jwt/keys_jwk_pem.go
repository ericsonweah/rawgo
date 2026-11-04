package jwt

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Key represents a strongly-typed cryptographic signing and/or verification key
// bound to a specific JWS Algorithm and Key ID (kid).
//
// Key intentionally hides raw symmetric secret bytes from fmt.Sprint / %v / %#v
// formatting to prevent accidental credential leakage in logs.
type Key struct {
	KID        string
	Alg        Algorithm
	Use        string    // Optional JWK "use" ("sig")
	KeyOps     []string  // Optional JWK "key_ops" ("sign", "verify")
	NotBefore  time.Time // Optional activation timestamp
	ExpiresAt  time.Time // Optional expiration/retirement timestamp
	VerifyOnly bool      // True when key is restricted to signature verification

	secret    []byte
	rsaPriv   *rsa.PrivateKey
	rsaPub    *rsa.PublicKey
	ecdsaPriv *ecdsa.PrivateKey
	ecdsaPub  *ecdsa.PublicKey
	edPriv    ed25519.PrivateKey
	edPub     ed25519.PublicKey
	signer    crypto.Signer
}

// String returns a safe summary of the key without exposing secret material.
func (k *Key) String() string {
	if k == nil {
		return "jwt.Key<nil>"
	}
	return fmt.Sprintf("jwt.Key{KID:%q, Alg:%q, VerifyOnly:%t, Secret:[REDACTED]}", k.KID, k.Alg, k.VerifyOnly)
}

// GoString implements fmt.GoStringer so %#v never prints secret bytes.
func (k *Key) GoString() string {
	return k.String()
}

// Zero overwrites in-memory symmetric secret and Ed25519 private key bytes.
func (k *Key) Zero() {
	if k == nil {
		return
	}
	clear(k.secret)
	clear(k.edPriv)
}

// CanSign reports whether the key holds signing material and is not marked VerifyOnly.
func (k *Key) CanSign() bool {
	if k == nil || k.VerifyOnly {
		return false
	}
	if len(k.KeyOps) > 0 && !containsString(k.KeyOps, "sign") {
		return false
	}
	switch k.Alg {
	case HS256, HS384, HS512:
		return len(k.secret) >= k.Alg.MinHMACKeyBytes()
	case RS256, RS384, RS512, PS256, PS384, PS512:
		return k.rsaPriv != nil || k.signer != nil
	case ES256, ES384, ES512:
		return k.ecdsaPriv != nil || k.signer != nil
	case Ed25519, EdDSA:
		return len(k.edPriv) == ed25519.PrivateKeySize || k.signer != nil
	default:
		return false
	}
}

// ActiveAt reports whether the key is within its [NotBefore, ExpiresAt) window at t.
func (k *Key) ActiveAt(t time.Time) bool {
	if k == nil {
		return false
	}
	if !k.NotBefore.IsZero() && t.Before(k.NotBefore) {
		return false
	}
	if !k.ExpiresAt.IsZero() && !t.Before(k.ExpiresAt) {
		return false
	}
	return true
}

func (k *Key) matchesAlgorithm(headerAlg Algorithm, allowEdDSAAlias bool) bool {
	if k.Alg == headerAlg {
		return true
	}
	if allowEdDSAAlias {
		if (k.Alg == Ed25519 && headerAlg == EdDSA) || (k.Alg == EdDSA && headerAlg == Ed25519) {
			return true
		}
	}
	return false
}

func (k *Key) validateForOperation(headerAlg Algorithm, forSigning bool, allowEdDSAAlias bool) error {
	if k == nil {
		return wrapError(ErrInvalidKey, "key is nil")
	}
	if !k.Alg.Valid() {
		return wrapError(ErrUnsupportedAlgorithm, string(k.Alg))
	}
	if !k.matchesAlgorithm(headerAlg, allowEdDSAAlias) {
		return wrapError(ErrAlgorithmMismatch, fmt.Sprintf("header alg %q does not match key alg %q", headerAlg, k.Alg))
	}
	if k.Use != "" && k.Use != "sig" {
		return wrapError(ErrKeyOperationDisallowed, fmt.Sprintf("key use %q is not 'sig'", k.Use))
	}
	if forSigning {
		if k.VerifyOnly {
			return wrapError(ErrKeyOperationDisallowed, "key is marked VerifyOnly")
		}
		if len(k.KeyOps) > 0 && !containsString(k.KeyOps, "sign") {
			return wrapError(ErrKeyOperationDisallowed, "key_ops does not permit 'sign'")
		}
	} else {
		if len(k.KeyOps) > 0 && !containsString(k.KeyOps, "verify") {
			return wrapError(ErrKeyOperationDisallowed, "key_ops does not permit 'verify'")
		}
	}

	switch k.Alg {
	case HS256, HS384, HS512:
		minBytes := k.Alg.MinHMACKeyBytes()
		if len(k.secret) < minBytes {
			return wrapError(ErrWeakKey, fmt.Sprintf("%s requires at least %d secret bytes (got %d)", k.Alg, minBytes, len(k.secret)))
		}
	case RS256, RS384, RS512, PS256, PS384, PS512:
		if err := validateRSAPublicKey(k.rsaPub); err != nil {
			return err
		}
		if forSigning && k.rsaPriv == nil && k.signer == nil {
			return wrapError(ErrInvalidKey, "RSA signing requires private key or crypto.Signer")
		}
	case ES256, ES384, ES512:
		if err := validateECDSAPublicKey(k.ecdsaPub, k.Alg.EllipticCurve()); err != nil {
			return err
		}
		if forSigning && k.ecdsaPriv == nil && k.signer == nil {
			return wrapError(ErrInvalidKey, "ECDSA signing requires private key or crypto.Signer")
		}
	case Ed25519, EdDSA:
		if len(k.edPub) != ed25519.PublicKeySize {
			return wrapError(ErrInvalidKey, "invalid Ed25519 public key length")
		}
		if forSigning && len(k.edPriv) != ed25519.PrivateKeySize && k.signer == nil {
			return wrapError(ErrInvalidKey, "Ed25519 signing requires private key or crypto.Signer")
		}
	}
	return nil
}

// ClonePublic returns a verification-only copy of an asymmetric key with all
// private key material omitted. It returns ErrInvalidKey for symmetric HMAC keys.
func (k *Key) ClonePublic() (*Key, error) {
	if k == nil {
		return nil, wrapError(ErrInvalidKey, "key is nil")
	}
	if k.Alg.IsSymmetric() {
		return nil, wrapError(ErrInvalidKey, "symmetric HMAC key has no public key representation")
	}
	pub := &Key{
		KID:        k.KID,
		Alg:        k.Alg,
		Use:        k.Use,
		NotBefore:  k.NotBefore,
		ExpiresAt:  k.ExpiresAt,
		VerifyOnly: true,
		rsaPub:     k.rsaPub,
		ecdsaPub:   k.ecdsaPub,
	}
	if len(k.edPub) > 0 {
		pub.edPub = append(ed25519.PublicKey(nil), k.edPub...)
	}
	return pub, nil
}

// NewHMACKey constructs a symmetric key for HS256, HS384, or HS512.
// Per RFC 7518 Section 3.2, the secret must be at least as long as the hash
// output (32 bytes for HS256, 48 bytes for HS384, 64 bytes for HS512).
func NewHMACKey(kid string, alg Algorithm, secret []byte) (*Key, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, wrapError(ErrInvalidKey, "key ID (kid) is required")
	}
	if !alg.IsSymmetric() {
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("%q is not an HMAC algorithm", alg))
	}
	minBytes := alg.MinHMACKeyBytes()
	if len(secret) < minBytes {
		return nil, wrapError(ErrWeakKey, fmt.Sprintf("%s requires secret >= %d bytes (got %d)", alg, minBytes, len(secret)))
	}
	cloned := make([]byte, len(secret))
	copy(cloned, secret)
	return &Key{
		KID:    kid,
		Alg:    alg,
		Use:    "sig",
		secret: cloned,
	}, nil
}

// NewRSAKey constructs an RSA key for RS256, RS384, RS512, PS256, PS384, or PS512.
// A verification-only key may pass priv == nil and a non-nil pub.
func NewRSAKey(kid string, alg Algorithm, priv *rsa.PrivateKey, pub *rsa.PublicKey) (*Key, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, wrapError(ErrInvalidKey, "key ID (kid) is required")
	}
	switch alg {
	case RS256, RS384, RS512, PS256, PS384, PS512:
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("%q is not an RSA JWS algorithm", alg))
	}
	if priv != nil && pub == nil {
		pub = &priv.PublicKey
	}
	if err := validateRSAPublicKey(pub); err != nil {
		return nil, err
	}
	return &Key{
		KID:        kid,
		Alg:        alg,
		Use:        "sig",
		VerifyOnly: priv == nil,
		rsaPriv:    priv,
		rsaPub:     pub,
	}, nil
}

// NewECDSAKey constructs an ECDSA key for ES256 (P-256), ES384 (P-384), or ES512 (P-521).
func NewECDSAKey(kid string, alg Algorithm, priv *ecdsa.PrivateKey, pub *ecdsa.PublicKey) (*Key, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, wrapError(ErrInvalidKey, "key ID (kid) is required")
	}
	curve := alg.EllipticCurve()
	if curve == nil {
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("%q is not an ECDSA JWS algorithm", alg))
	}
	if priv != nil && pub == nil {
		pub = &priv.PublicKey
	}
	if priv != nil && priv.Curve != curve {
		return nil, wrapError(ErrInvalidKey, "ECDSA private key curve does not match algorithm")
	}
	if err := validateECDSAPublicKey(pub, curve); err != nil {
		return nil, err
	}
	return &Key{
		KID:        kid,
		Alg:        alg,
		Use:        "sig",
		VerifyOnly: priv == nil,
		ecdsaPriv:  priv,
		ecdsaPub:   pub,
	}, nil
}

// NewEd25519Key constructs an Ed25519 key using the RFC 9864 fully-specified
// algorithm identifier ("Ed25519").
func NewEd25519Key(kid string, priv ed25519.PrivateKey, pub ed25519.PublicKey) (*Key, error) {
	return newEdKeyWithAlg(kid, Ed25519, priv, pub)
}

// NewEdDSAKey constructs an Ed25519 key using the RFC 8037 algorithm identifier ("EdDSA").
func NewEdDSAKey(kid string, priv ed25519.PrivateKey, pub ed25519.PublicKey) (*Key, error) {
	return newEdKeyWithAlg(kid, EdDSA, priv, pub)
}

func newEdKeyWithAlg(kid string, alg Algorithm, priv ed25519.PrivateKey, pub ed25519.PublicKey) (*Key, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, wrapError(ErrInvalidKey, "key ID (kid) is required")
	}
	if alg != Ed25519 && alg != EdDSA {
		return nil, wrapError(ErrUnsupportedAlgorithm, string(alg))
	}
	if len(priv) > 0 {
		if len(priv) != ed25519.PrivateKeySize {
			return nil, wrapError(ErrInvalidKey, "invalid Ed25519 private key length")
		}
		derivedPub := priv.Public().(ed25519.PublicKey)
		if len(pub) == 0 {
			pub = derivedPub
		} else if !derivedPub.Equal(pub) {
			return nil, wrapError(ErrInvalidKey, "Ed25519 public key does not match private key")
		}
	}
	if len(pub) != ed25519.PublicKeySize {
		return nil, wrapError(ErrInvalidKey, "invalid Ed25519 public key length")
	}
	var privCopy ed25519.PrivateKey
	if len(priv) > 0 {
		privCopy = append(ed25519.PrivateKey(nil), priv...)
	}
	pubCopy := append(ed25519.PublicKey(nil), pub...)
	return &Key{
		KID:        kid,
		Alg:        alg,
		Use:        "sig",
		VerifyOnly: len(privCopy) == 0,
		edPriv:     privCopy,
		edPub:      pubCopy,
	}, nil
}

// NewSignerKey wraps an asymmetric crypto.Signer (such as an HSM, KMS, or OS
// keystore handle) into a *Key capable of both signing and verification.
func NewSignerKey(kid string, alg Algorithm, signer crypto.Signer) (*Key, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, wrapError(ErrInvalidKey, "key ID (kid) is required")
	}
	if signer == nil {
		return nil, wrapError(ErrInvalidKey, "crypto.Signer is nil")
	}
	if !alg.IsAsymmetric() {
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("crypto.Signer requires an asymmetric algorithm (got %q)", alg))
	}
	pub := signer.Public()
	switch alg {
	case RS256, RS384, RS512, PS256, PS384, PS512:
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "crypto.Signer public key is not *rsa.PublicKey")
		}
		if err := validateRSAPublicKey(rsaPub); err != nil {
			return nil, err
		}
		return &Key{
			KID:    kid,
			Alg:    alg,
			Use:    "sig",
			rsaPub: rsaPub,
			signer: signer,
		}, nil
	case ES256, ES384, ES512:
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "crypto.Signer public key is not *ecdsa.PublicKey")
		}
		if err := validateECDSAPublicKey(ecPub, alg.EllipticCurve()); err != nil {
			return nil, err
		}
		return &Key{
			KID:      kid,
			Alg:      alg,
			Use:      "sig",
			ecdsaPub: ecPub,
			signer:   signer,
		}, nil
	case Ed25519, EdDSA:
		edPub, ok := pub.(ed25519.PublicKey)
		if !ok || len(edPub) != ed25519.PublicKeySize {
			return nil, wrapError(ErrInvalidKey, "crypto.Signer public key is not ed25519.PublicKey")
		}
		return &Key{
			KID:    kid,
			Alg:    alg,
			Use:    "sig",
			edPub:  append(ed25519.PublicKey(nil), edPub...),
			signer: signer,
		}, nil
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, string(alg))
	}
}

// GenerateKey generates a fresh cryptographic key for the specified algorithm
// using crypto/rand.Reader.
func GenerateKey(kid string, alg Algorithm) (*Key, error) {
	if strings.TrimSpace(kid) == "" {
		return nil, wrapError(ErrInvalidKey, "key ID (kid) is required")
	}
	switch alg {
	case HS256, HS384, HS512:
		secret := make([]byte, alg.MinHMACKeyBytes())
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		return NewHMACKey(kid, alg, secret)
	case RS256, RS384, RS512, PS256, PS384, PS512:
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		return NewRSAKey(kid, alg, priv, &priv.PublicKey)
	case ES256, ES384, ES512:
		priv, err := ecdsa.GenerateKey(alg.EllipticCurve(), rand.Reader)
		if err != nil {
			return nil, err
		}
		return NewECDSAKey(kid, alg, priv, &priv.PublicKey)
	case Ed25519:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return NewEd25519Key(kid, priv, pub)
	case EdDSA:
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return NewEdDSAKey(kid, priv, pub)
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, string(alg))
	}
}

// ParsePublicKeyPEM parses a PEM-encoded public key ("PUBLIC KEY",
// "RSA PUBLIC KEY", or "CERTIFICATE") and binds it to kid and alg as a
// verification-only Key.
func ParsePublicKeyPEM(kid string, alg Algorithm, pemBytes []byte) (*Key, error) {
	if !alg.IsAsymmetric() {
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("PEM public key requires an asymmetric algorithm (got %q)", alg))
	}
	block, rest := pem.Decode(pemBytes)
	if block == nil {
		return nil, wrapError(ErrInvalidPEM, "no PEM block found")
	}
	if len(bytesTrimSpace(rest)) > 0 {
		return nil, wrapError(ErrInvalidPEM, "unexpected trailing data after PEM block")
	}

	var parsedPub any
	var err error
	switch block.Type {
	case "PUBLIC KEY":
		parsedPub, err = x509.ParsePKIXPublicKey(block.Bytes)
	case "RSA PUBLIC KEY":
		parsedPub, err = x509.ParsePKCS1PublicKey(block.Bytes)
	case "CERTIFICATE":
		cert, certErr := x509.ParseCertificate(block.Bytes)
		if certErr != nil {
			return nil, wrapError(ErrInvalidPEM, certErr.Error())
		}
		parsedPub = cert.PublicKey
	default:
		return nil, wrapError(ErrInvalidPEM, fmt.Sprintf("unsupported public PEM block type %q", block.Type))
	}
	if err != nil {
		return nil, wrapError(ErrInvalidPEM, err.Error())
	}

	switch alg {
	case RS256, RS384, RS512, PS256, PS384, PS512:
		rsaPub, ok := parsedPub.(*rsa.PublicKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "PEM public key is not an RSA key")
		}
		return NewRSAKey(kid, alg, nil, rsaPub)
	case ES256, ES384, ES512:
		ecPub, ok := parsedPub.(*ecdsa.PublicKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "PEM public key is not an ECDSA key")
		}
		return NewECDSAKey(kid, alg, nil, ecPub)
	case Ed25519, EdDSA:
		edPub, ok := parsedPub.(ed25519.PublicKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "PEM public key is not an Ed25519 key")
		}
		return newEdKeyWithAlg(kid, alg, nil, edPub)
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, string(alg))
	}
}

// ParsePrivateKeyPEM parses an unencrypted PEM-encoded private key ("PRIVATE KEY",
// "RSA PRIVATE KEY", or "EC PRIVATE KEY") and binds it to kid and alg.
func ParsePrivateKeyPEM(kid string, alg Algorithm, pemBytes []byte) (*Key, error) {
	if !alg.IsAsymmetric() {
		return nil, wrapError(ErrUnsupportedAlgorithm, fmt.Sprintf("PEM private key requires an asymmetric algorithm (got %q)", alg))
	}
	block, rest := pem.Decode(pemBytes)
	if block == nil {
		return nil, wrapError(ErrInvalidPEM, "no PEM block found")
	}
	if len(bytesTrimSpace(rest)) > 0 {
		return nil, wrapError(ErrInvalidPEM, "unexpected trailing data after PEM block")
	}
	if strings.Contains(block.Type, "ENCRYPTED") || len(block.Headers) > 0 {
		return nil, wrapError(ErrInvalidPEM, "encrypted or header-annotated PEM private keys are not supported")
	}

	var parsedPriv any
	var err error
	switch block.Type {
	case "PRIVATE KEY":
		parsedPriv, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		parsedPriv, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		parsedPriv, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		return nil, wrapError(ErrInvalidPEM, fmt.Sprintf("unsupported private PEM block type %q", block.Type))
	}
	if err != nil {
		return nil, wrapError(ErrInvalidPEM, err.Error())
	}

	switch alg {
	case RS256, RS384, RS512, PS256, PS384, PS512:
		rsaPriv, ok := parsedPriv.(*rsa.PrivateKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "PEM private key is not an RSA private key")
		}
		return NewRSAKey(kid, alg, rsaPriv, &rsaPriv.PublicKey)
	case ES256, ES384, ES512:
		ecPriv, ok := parsedPriv.(*ecdsa.PrivateKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "PEM private key is not an ECDSA private key")
		}
		return NewECDSAKey(kid, alg, ecPriv, &ecPriv.PublicKey)
	case Ed25519, EdDSA:
		edPriv, ok := parsedPriv.(ed25519.PrivateKey)
		if !ok {
			return nil, wrapError(ErrInvalidKey, "PEM private key is not an Ed25519 private key")
		}
		return newEdKeyWithAlg(kid, alg, edPriv, nil)
	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, string(alg))
	}
}

// MarshalPublicKeyPEM encodes an asymmetric key's public key into a PKIX
// "PUBLIC KEY" PEM block.
func MarshalPublicKeyPEM(key *Key) ([]byte, error) {
	if key == nil {
		return nil, wrapError(ErrInvalidKey, "key is nil")
	}
	var pub any
	switch {
	case key.rsaPub != nil:
		pub = key.rsaPub
	case key.ecdsaPub != nil:
		pub = key.ecdsaPub
	case len(key.edPub) == ed25519.PublicKeySize:
		pub = key.edPub
	default:
		return nil, wrapError(ErrInvalidKey, "key does not contain an asymmetric public key")
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: der,
	}), nil
}

// MarshalPrivateKeyPKCS8PEM encodes an asymmetric key's private key into a
// PKCS#8 "PRIVATE KEY" PEM block.
func MarshalPrivateKeyPKCS8PEM(key *Key) ([]byte, error) {
	if key == nil || key.VerifyOnly {
		return nil, wrapError(ErrInvalidKey, "key does not contain a private key")
	}
	var priv any
	switch {
	case key.rsaPriv != nil:
		priv = key.rsaPriv
	case key.ecdsaPriv != nil:
		priv = key.ecdsaPriv
	case len(key.edPriv) == ed25519.PrivateKeySize:
		priv = key.edPriv
	default:
		return nil, wrapError(ErrInvalidKey, "key does not hold an exportable asymmetric private key")
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: der,
	}), nil
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

// JWK represents a JSON Web Key per RFC 7517 and RFC 8037.
type JWK struct {
	Kty    string   `json:"kty"`
	Use    string   `json:"use,omitempty"`
	KeyOps []string `json:"key_ops,omitempty"`
	Alg    string   `json:"alg,omitempty"`
	KID    string   `json:"kid,omitempty"`

	// EC ("EC") and OKP ("OKP") public parameters.
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`

	// RSA ("RSA") public parameters.
	N string `json:"n,omitempty"`
	E string `json:"e,omitempty"`

	// Private/symmetric parameters (parsed only so ToKey can deterministically
	// detect and reject private/symmetric JWKs in public key sets).
	D string `json:"d,omitempty"`
	K string `json:"k,omitempty"`
}

// JWKS represents a JSON Web Key Set per RFC 7517 Section 5.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// PublicJWK exports the public verification parameters of an asymmetric Key.
// Symmetric HMAC keys cannot be exported as public JWKs and return ErrInvalidKey.
func (k *Key) PublicJWK() (JWK, error) {
	if k == nil {
		return JWK{}, wrapError(ErrInvalidKey, "key is nil")
	}
	use := k.Use
	if use == "" {
		use = "sig"
	}
	switch k.Alg {
	case Ed25519, EdDSA:
		if len(k.edPub) != ed25519.PublicKeySize {
			return JWK{}, wrapError(ErrInvalidKey, "missing Ed25519 public key")
		}
		return JWK{
			Kty: "OKP",
			Use: use,
			Alg: string(k.Alg),
			KID: k.KID,
			Crv: "Ed25519",
			X:   base64.RawURLEncoding.EncodeToString(k.edPub),
		}, nil

	case ES256, ES384, ES512:
		if err := validateECDSAPublicKey(k.ecdsaPub, k.Alg.EllipticCurve()); err != nil {
			return JWK{}, err
		}
		coordLen := k.Alg.ECDSACoordinateBytes()
		xBytes := make([]byte, coordLen)
		yBytes := make([]byte, coordLen)
		k.ecdsaPub.X.FillBytes(xBytes)
		k.ecdsaPub.Y.FillBytes(yBytes)
		crvName := "P-256"
		switch k.Alg {
		case ES384:
			crvName = "P-384"
		case ES512:
			crvName = "P-521"
		}
		return JWK{
			Kty: "EC",
			Use: use,
			Alg: string(k.Alg),
			KID: k.KID,
			Crv: crvName,
			X:   base64.RawURLEncoding.EncodeToString(xBytes),
			Y:   base64.RawURLEncoding.EncodeToString(yBytes),
		}, nil

	case RS256, RS384, RS512, PS256, PS384, PS512:
		if err := validateRSAPublicKey(k.rsaPub); err != nil {
			return JWK{}, err
		}
		nBytes := k.rsaPub.N.Bytes()
		eBytes := big.NewInt(int64(k.rsaPub.E)).Bytes()
		return JWK{
			Kty: "RSA",
			Use: use,
			Alg: string(k.Alg),
			KID: k.KID,
			N:   base64.RawURLEncoding.EncodeToString(nBytes),
			E:   base64.RawURLEncoding.EncodeToString(eBytes),
		}, nil

	default:
		return JWK{}, wrapError(ErrInvalidKey, "symmetric or unsupported key cannot be exported as a public JWK")
	}
}

// Thumbprint computes the RFC 7638 JWK SHA-256 Thumbprint (base64url-encoded)
// of the key.
func (k *Key) Thumbprint() (string, error) {
	if k == nil {
		return "", wrapError(ErrInvalidKey, "key is nil")
	}
	if k.Alg.IsSymmetric() {
		if len(k.secret) == 0 {
			return "", wrapError(ErrInvalidKey, "empty symmetric key")
		}
		jwk := JWK{
			Kty: "oct",
			K:   base64.RawURLEncoding.EncodeToString(k.secret),
		}
		return jwk.Thumbprint()
	}
	pubJWK, err := k.PublicJWK()
	if err != nil {
		return "", err
	}
	return pubJWK.Thumbprint()
}

// Thumbprint computes the RFC 7638 Section 3 JWK SHA-256 Thumbprint using the
// lexicographically ordered required members of the key type.
func (j JWK) Thumbprint() (string, error) {
	var canonical string
	switch j.Kty {
	case "OKP":
		if j.Crv == "" || j.X == "" {
			return "", wrapError(ErrInvalidKey, "incomplete OKP JWK for thumbprint")
		}
		canonical = fmt.Sprintf(`{"crv":%q,"kty":"OKP","x":%q}`, j.Crv, j.X)
	case "EC":
		if j.Crv == "" || j.X == "" || j.Y == "" {
			return "", wrapError(ErrInvalidKey, "incomplete EC JWK for thumbprint")
		}
		canonical = fmt.Sprintf(`{"crv":%q,"kty":"EC","x":%q,"y":%q}`, j.Crv, j.X, j.Y)
	case "RSA":
		if j.E == "" || j.N == "" {
			return "", wrapError(ErrInvalidKey, "incomplete RSA JWK for thumbprint")
		}
		canonical = fmt.Sprintf(`{"e":%q,"kty":"RSA","n":%q}`, j.E, j.N)
	case "oct":
		if j.K == "" {
			return "", wrapError(ErrInvalidKey, "incomplete oct JWK for thumbprint")
		}
		canonical = fmt.Sprintf(`{"k":%q,"kty":"oct"}`, j.K)
	default:
		return "", wrapError(ErrInvalidKey, fmt.Sprintf("unsupported JWK kty %q for thumbprint", j.Kty))
	}
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// ToKey converts a public JWK into a verification-only *Key.
// Private or symmetric JWKs (containing "d", "k", or kty="oct") are rejected
// so untrusted JWKS endpoints cannot inject symmetric secrets.
func (j JWK) ToKey() (*Key, error) {
	if j.D != "" || j.K != "" || j.Kty == "oct" {
		return nil, wrapError(ErrInvalidKey, "public JWK must not contain private or symmetric key material")
	}
	if j.Use != "" && j.Use != "sig" {
		return nil, wrapError(ErrKeyOperationDisallowed, fmt.Sprintf("JWK use %q is not 'sig'", j.Use))
	}
	if len(j.KeyOps) > 0 && !containsString(j.KeyOps, "verify") {
		return nil, wrapError(ErrKeyOperationDisallowed, "JWK key_ops does not include 'verify'")
	}

	kid := strings.TrimSpace(j.KID)
	if kid == "" {
		tp, err := j.Thumbprint()
		if err != nil {
			return nil, err
		}
		kid = tp
	}

	switch j.Kty {
	case "OKP":
		if j.Crv != "Ed25519" {
			return nil, wrapError(ErrInvalidKey, fmt.Sprintf("unsupported OKP curve %q", j.Crv))
		}
		alg := Algorithm(j.Alg)
		if alg == "" {
			alg = Ed25519
		}
		if alg != Ed25519 && alg != EdDSA {
			return nil, wrapError(ErrAlgorithmMismatch, fmt.Sprintf("invalid algorithm %q for OKP Ed25519 JWK", j.Alg))
		}
		pubBytes, err := decodeStrictBase64URL(j.X, ed25519.PublicKeySize)
		if err != nil || len(pubBytes) != ed25519.PublicKeySize {
			return nil, wrapError(ErrInvalidKey, "invalid OKP Ed25519 public key bytes")
		}
		k, err := newEdKeyWithAlg(kid, alg, nil, ed25519.PublicKey(pubBytes))
		if err != nil {
			return nil, err
		}
		k.KeyOps = append([]string(nil), j.KeyOps...)
		return k, nil

	case "EC":
		var curve elliptic.Curve
		var expectedAlg Algorithm
		var coordLen int
		switch j.Crv {
		case "P-256":
			curve = elliptic.P256()
			expectedAlg = ES256
			coordLen = 32
		case "P-384":
			curve = elliptic.P384()
			expectedAlg = ES384
			coordLen = 48
		case "P-521":
			curve = elliptic.P521()
			expectedAlg = ES512
			coordLen = 66
		default:
			return nil, wrapError(ErrInvalidKey, fmt.Sprintf("unsupported EC curve %q", j.Crv))
		}
		if j.Alg != "" && Algorithm(j.Alg) != expectedAlg {
			return nil, wrapError(ErrAlgorithmMismatch, fmt.Sprintf("EC curve %s requires alg %s (got %q)", j.Crv, expectedAlg, j.Alg))
		}
		xBytes, err := decodeStrictBase64URL(j.X, coordLen)
		if err != nil || len(xBytes) != coordLen {
			return nil, wrapError(ErrInvalidKey, "invalid EC X coordinate encoding or length")
		}
		yBytes, err := decodeStrictBase64URL(j.Y, coordLen)
		if err != nil || len(yBytes) != coordLen {
			return nil, wrapError(ErrInvalidKey, "invalid EC Y coordinate encoding or length")
		}
		pub := &ecdsa.PublicKey{
			Curve: curve,
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}
		k, err := NewECDSAKey(kid, expectedAlg, nil, pub)
		if err != nil {
			return nil, err
		}
		k.KeyOps = append([]string(nil), j.KeyOps...)
		return k, nil

	case "RSA":
		alg := Algorithm(j.Alg)
		if alg == "" {
			alg = RS256
		}
		switch alg {
		case RS256, RS384, RS512, PS256, PS384, PS512:
		default:
			return nil, wrapError(ErrAlgorithmMismatch, fmt.Sprintf("invalid RSA JWK alg %q", j.Alg))
		}
		nBytes, err := decodeStrictBase64URL(j.N, 2048)
		if err != nil || len(nBytes) == 0 || nBytes[0] == 0 {
			// RFC 7518 Section 6.3.1.1: minimal big-endian representation must not have leading zero byte.
			return nil, wrapError(ErrInvalidKey, "invalid or non-minimal RSA modulus 'n'")
		}
		eBytes, err := decodeStrictBase64URL(j.E, 16)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 4 || eBytes[0] == 0 {
			return nil, wrapError(ErrInvalidKey, "invalid or non-minimal RSA exponent 'e'")
		}
		eInt := int(new(big.Int).SetBytes(eBytes).Int64())
		pub := &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eInt,
		}
		k, err := NewRSAKey(kid, alg, nil, pub)
		if err != nil {
			return nil, err
		}
		k.KeyOps = append([]string(nil), j.KeyOps...)
		return k, nil

	default:
		return nil, wrapError(ErrInvalidKey, fmt.Sprintf("unsupported JWK kty %q", j.Kty))
	}
}

// KeySource resolves candidate verification keys for a parsed JWS Header.
// Both *KeyRing (in-memory) and *RemoteJWKSSource (cached HTTP JWKS) implement KeySource.
type KeySource interface {
	ResolveVerificationKeys(ctx context.Context, hdr Header) ([]*Key, error)
}

// KeyRing manages a primary signing key and a concurrency-safe set of
// verification keys for zero-downtime key rotation and JWKS publication.
type KeyRing struct {
	mu      sync.RWMutex
	primary *Key
	byKID   map[string]*Key
}

// NewKeyRing creates a KeyRing with an optional primary signing key and any
// number of additional verification keys. At least one non-nil key is required.
func NewKeyRing(primary *Key, verificationKeys ...*Key) (*KeyRing, error) {
	kr := &KeyRing{
		byKID: make(map[string]*Key),
	}
	if primary != nil {
		if err := kr.AddVerificationKey(primary); err != nil {
			return nil, err
		}
		kr.primary = primary
	}
	for _, vk := range verificationKeys {
		if vk == nil {
			continue
		}
		if err := kr.AddVerificationKey(vk); err != nil {
			return nil, err
		}
	}
	if len(kr.byKID) == 0 {
		return nil, wrapError(ErrInvalidKey, "KeyRing requires at least one key")
	}
	return kr, nil
}

// Primary returns the active primary signing key, or nil if the KeyRing is
// configured for verification only.
func (kr *KeyRing) Primary() *Key {
	if kr == nil {
		return nil
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.primary
}

// Lookup returns a registered key by its KID.
func (kr *KeyRing) Lookup(kid string) (*Key, bool) {
	if kr == nil {
		return nil, false
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	k, ok := kr.byKID[kid]
	return k, ok
}

// AddVerificationKey registers or updates a key in the KeyRing.
func (kr *KeyRing) AddVerificationKey(key *Key) error {
	if kr == nil || key == nil {
		return wrapError(ErrInvalidKey, "nil KeyRing or Key")
	}
	if strings.TrimSpace(key.KID) == "" || !key.Alg.Valid() {
		return wrapError(ErrInvalidKey, "key must have non-empty KID and valid Alg")
	}
	if err := key.validateForOperation(key.Alg, false, true); err != nil {
		return err
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()
	kr.byKID[key.KID] = key
	return nil
}

// RotatePrimary promotes newPrimary to the active signing key while keeping the
// previous primary key in the ring as a verification-only key until retired.
func (kr *KeyRing) RotatePrimary(newPrimary *Key) error {
	if kr == nil || newPrimary == nil {
		return wrapError(ErrInvalidKey, "nil KeyRing or newPrimary")
	}
	if !newPrimary.CanSign() {
		return wrapError(ErrInvalidKey, "newPrimary key is not capable of signing")
	}
	if err := newPrimary.validateForOperation(newPrimary.Alg, true, false); err != nil {
		return err
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()
	kr.byKID[newPrimary.KID] = newPrimary
	kr.primary = newPrimary
	return nil
}

// RetireKey marks an existing key in the ring as expiring at expiresAt and
// sets VerifyOnly = true so it can no longer sign new tokens.
func (kr *KeyRing) RetireKey(kid string, expiresAt time.Time) error {
	if kr == nil {
		return wrapError(ErrInvalidKey, "nil KeyRing")
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()
	k, ok := kr.byKID[kid]
	if !ok {
		return ErrKeyNotFound
	}
	cloned := *k
	cloned.VerifyOnly = true
	cloned.ExpiresAt = expiresAt
	kr.byKID[kid] = &cloned
	if kr.primary != nil && kr.primary.KID == kid {
		kr.primary = nil
	}
	return nil
}

// RemoveKey removes a key from the ring and zeros its secret material.
func (kr *KeyRing) RemoveKey(kid string) {
	if kr == nil {
		return
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()
	if k, ok := kr.byKID[kid]; ok {
		k.Zero()
		delete(kr.byKID, kid)
	}
	if kr.primary != nil && kr.primary.KID == kid {
		kr.primary = nil
	}
}

// ResolveVerificationKeys implements KeySource. If hdr.KID is present, only the
// matching key is returned. If hdr.KID is empty, all keys in the ring with a
// compatible algorithm are returned as candidates.
func (kr *KeyRing) ResolveVerificationKeys(_ context.Context, hdr Header) ([]*Key, error) {
	if kr == nil {
		return nil, ErrKeyNotFound
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()

	if hdr.KID != "" {
		k, ok := kr.byKID[hdr.KID]
		if !ok {
			return nil, ErrKeyNotFound
		}
		return []*Key{k}, nil
	}

	candidates := make([]*Key, 0, len(kr.byKID))
	for _, k := range kr.byKID {
		if k.matchesAlgorithm(hdr.Alg, true) {
			candidates = append(candidates, k)
		}
	}
	if len(candidates) == 0 {
		return nil, ErrKeyNotFound
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].KID < candidates[j].KID
	})
	return candidates, nil
}

// ExportJWKS exports all public keys in the KeyRing as an RFC 7517 JWKS in
// deterministic KID order. Symmetric HMAC keys are never exported.
func (kr *KeyRing) ExportJWKS() JWKS {
	if kr == nil {
		return JWKS{}
	}
	kr.mu.RLock()
	defer kr.mu.RUnlock()

	kids := make([]string, 0, len(kr.byKID))
	for kid := range kr.byKID {
		kids = append(kids, kid)
	}
	sort.Strings(kids)

	out := JWKS{Keys: make([]JWK, 0, len(kids))}
	for _, kid := range kids {
		if jwk, err := kr.byKID[kid].PublicJWK(); err == nil {
			out.Keys = append(out.Keys, jwk)
		}
	}
	return out
}

// ImportJWKS parses a JSON-encoded JWKS document and adds all valid public
// signature keys to the KeyRing as verification-only keys.
func (kr *KeyRing) ImportJWKS(data []byte) (int, error) {
	if kr == nil {
		return 0, wrapError(ErrInvalidKey, "nil KeyRing")
	}
	if len(data) > 256*1024 {
		return 0, wrapError(ErrTokenTooLarge, "JWKS document exceeds 256 KiB limit")
	}
	if _, err := validateStrictJSONObject(data, DefaultMaxJSONDepth); err != nil {
		return 0, err
	}
	var set JWKS
	if err := json.Unmarshal(data, &set); err != nil {
		return 0, wrapError(ErrMalformedToken, "invalid JWKS JSON")
	}
	if len(set.Keys) == 0 {
		return 0, wrapError(ErrInvalidKey, "JWKS contains no keys")
	}

	parsed := make([]*Key, 0, len(set.Keys))
	for _, jwk := range set.Keys {
		// Skip encryption-only keys gracefully when importing a mixed JWKS.
		if jwk.Use == "enc" {
			continue
		}
		k, err := jwk.ToKey()
		if err != nil {
			return 0, err
		}
		parsed = append(parsed, k)
	}
	if len(parsed) == 0 {
		return 0, wrapError(ErrInvalidKey, "JWKS contained no usable signature verification keys")
	}

	kr.mu.Lock()
	defer kr.mu.Unlock()
	for _, k := range parsed {
		kr.byKID[k.KID] = k
	}
	return len(parsed), nil
}

// JWKSHandler returns an http.Handler that serves the public JWKS document as
// application/json for GET and HEAD requests.
func (kr *KeyRing) JWKSHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		payload, err := json.Marshal(kr.ExportJWKS())
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(payload)
		}
	})
}
