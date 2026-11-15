package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
)

// JWE & SD-JWT protocol constants (RFC 7516, RFC 7518, RFC 9101, RFC 9901, OpenID4VCI).
const (
	JWEAlgRSAOAEP256   = "RSA-OAEP-256"
	JWEAlgECDHES       = "ECDH-ES"
	JWEAlgECDHESA256KW = "ECDH-ES+A256KW"
	JWEEncA256GCM      = "A256GCM"

	MaxCompactJWEBytes = 64 << 10
	MaxSDJWTBytes      = 64 << 10

	SDJWTTypDC        = "dc+sd-jwt"
	SDJWTTypVC        = "vc+sd-jwt"
	SDJWTKeyBindTyp   = "kb+jwt"
	OpenID4VCIProofTyp = "openid4vci-proof+jwt"

	defaultCredentialVCT = "urn:rawgo:credential:identity:1"
)

var aesKWDefaultIV = [8]byte{0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6}

// ============================================================================
// RFC 9101 / RFC 7516 / RFC 7518: JWE-Encrypted JAR Request Objects (JWS-in-JWE)
// ============================================================================

// JWEKeyMaterial holds asymmetric (or explicitly configured symmetric) key material
// for encrypting or decrypting RFC 9101 JWE Request Objects (`use: "enc"`).
type JWEKeyMaterial struct {
	KID            string
	Alg            string
	Use            string
	RSAPrivateKey  *rsa.PrivateKey
	RSAPublicKey   *rsa.PublicKey
	ECDHPrivateKey *ecdh.PrivateKey
	ECDHPublicKey  *ecdh.PublicKey
	// AllowDirectCEK is nil by default ("alg":"dir" rejected); only used if explicitly configured with a 32-byte key and Alg:"dir".
	AllowDirectCEK []byte
}

// String redacts private and symmetric key material when formatting JWEKeyMaterial.
func (k JWEKeyMaterial) String() string {
	return fmt.Sprintf("JWEKeyMaterial{KID:%q, Alg:%q, Use:%q, Keys:\"[REDACTED]\"}", k.KID, k.Alg, k.effectiveUse())
}

// GoString redacts private and symmetric key material when formatting with %#v.
func (k JWEKeyMaterial) GoString() string {
	return k.String()
}

// Clone returns a copy of JWEKeyMaterial preserving key references and cloning any slice fields.
func (k JWEKeyMaterial) Clone() JWEKeyMaterial {
	cp := k
	cp.AllowDirectCEK = bytes.Clone(k.AllowDirectCEK)
	return cp
}

func (k JWEKeyMaterial) effectiveUse() string {
	u := strings.TrimSpace(k.Use)
	if u == "" {
		return "enc"
	}
	return u
}

func (k JWEKeyMaterial) rsaPublic() *rsa.PublicKey {
	if k.RSAPublicKey != nil {
		return k.RSAPublicKey
	}
	if k.RSAPrivateKey != nil {
		return &k.RSAPrivateKey.PublicKey
	}
	return nil
}

func (k JWEKeyMaterial) ecdhPublic() *ecdh.PublicKey {
	if k.ECDHPublicKey != nil {
		return k.ECDHPublicKey
	}
	if k.ECDHPrivateKey != nil {
		return k.ECDHPrivateKey.PublicKey()
	}
	return nil
}

// PublicJWK exports the public encryption JWK (`use: "enc"`, `kid`, `alg`, `kty`, and curve/modulus parameters)
// suitable for publishing in `/.well-known/jwks.json`. Private and symmetric key members are never emitted.
func (k JWEKeyMaterial) PublicJWK() (map[string]any, error) {
	var base map[string]any
	if rsaPub := k.rsaPublic(); rsaPub != nil {
		if rsaPub.N == nil || rsaPub.N.BitLen() < 2048 || rsaPub.E < 65537 || rsaPub.E%2 == 0 {
			return nil, ErrInvalidJWE
		}
		eBytes := big.NewInt(int64(rsaPub.E)).Bytes()
		base = map[string]any{
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(rsaPub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}
	} else if ecdhPub := k.ecdhPublic(); ecdhPub != nil {
		var err error
		base, err = ecdhPublicKeyToJWK(ecdhPub)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, ErrInvalidJWE
	}

	thumb, err := computeAnyPublicJWKThumbprintSHA256(base)
	if err != nil {
		return nil, err
	}
	kid := strings.TrimSpace(k.KID)
	if kid == "" {
		kid = thumb
	}
	out := maps.Clone(base)
	out["use"] = k.effectiveUse()
	out["kid"] = kid
	if alg := strings.TrimSpace(k.Alg); alg != "" {
		out["alg"] = alg
	}
	return out, nil
}

// ParseJWEPublicKeyFromJWK parses an RFC 7517 public JWK (`RSA`, `EC` `P-256`, or `OKP` `X25519`) into JWEKeyMaterial.
func ParseJWEPublicKeyFromJWK(jwk map[string]any) (JWEKeyMaterial, error) {
	if len(jwk) == 0 {
		return JWEKeyMaterial{}, ErrInvalidJWE
	}
	for _, priv := range forbiddenJWKPrivateMembers {
		if _, exists := jwk[priv]; exists {
			return JWEKeyMaterial{}, ErrInvalidJWE
		}
	}
	kid, _ := jwk["kid"].(string)
	alg, _ := jwk["alg"].(string)
	use, _ := jwk["use"].(string)
	if use != "" && use != "enc" {
		return JWEKeyMaterial{}, ErrInvalidJWE
	}
	kty, _ := jwk["kty"].(string)
	switch kty {
	case "RSA":
		rsaPub, err := parseRSAPublicKeyFromJWK(jwk)
		if err != nil {
			return JWEKeyMaterial{}, ErrInvalidJWE
		}
		return JWEKeyMaterial{
			KID:          strings.TrimSpace(kid),
			Alg:          strings.TrimSpace(alg),
			Use:          "enc",
			RSAPublicKey: rsaPub,
		}, nil
	case "EC", "OKP":
		ecdhPub, err := parseECDHPublicKeyFromJWK(jwk)
		if err != nil {
			return JWEKeyMaterial{}, ErrInvalidJWE
		}
		return JWEKeyMaterial{
			KID:           strings.TrimSpace(kid),
			Alg:           strings.TrimSpace(alg),
			Use:           "enc",
			ECDHPublicKey: ecdhPub,
		}, nil
	default:
		return JWEKeyMaterial{}, ErrInvalidJWE
	}
}

// JWEHeader represents the decoded JOSE Protected Header of a Compact JWE.
type JWEHeader struct {
	Alg  string         `json:"alg"`
	Enc  string         `json:"enc"`
	Kid  string         `json:"kid,omitempty"`
	Typ  string         `json:"typ,omitempty"`
	Cty  string         `json:"cty,omitempty"`
	EPK  map[string]any `json:"epk,omitempty"`
	APU  string         `json:"apu,omitempty"`
	APV  string         `json:"apv,omitempty"`
	Crit []string       `json:"crit,omitempty"`
}

// EncryptJARRequestObject encrypts a signed 3-part RFC 9101 JWS Request Object into a 5-part Compact JWE
// (`protected.encryptedKey.iv.ciphertext.tag`) using `RSA-OAEP-256`, `ECDH-ES`, or `ECDH-ES+A256KW` with `A256GCM`.
func EncryptJARRequestObject(signedInnerJWS string, recipientPub JWEKeyMaterial, alg, enc string) (string, error) {
	inner := strings.TrimSpace(signedInnerJWS)
	if err := validateSignedInnerJARFormat(inner); err != nil {
		return "", err
	}

	effEnc := strings.TrimSpace(enc)
	if effEnc == "" {
		effEnc = JWEEncA256GCM
	}
	if effEnc != JWEEncA256GCM {
		return "", fmt.Errorf("%w: unsupported JWE content encryption %q", ErrInvalidJWE, effEnc)
	}

	effAlg := strings.TrimSpace(alg)
	if effAlg == "" {
		effAlg = strings.TrimSpace(recipientPub.Alg)
	}
	if effAlg == "" {
		if recipientPub.rsaPublic() != nil {
			effAlg = JWEAlgRSAOAEP256
		} else if recipientPub.ecdhPublic() != nil {
			effAlg = JWEAlgECDHESA256KW
		}
	}
	if recipientPub.Alg != "" && strings.TrimSpace(recipientPub.Alg) != effAlg {
		return "", fmt.Errorf("%w: recipient key pinned to alg %q, got %q", ErrInvalidJWE, recipientPub.Alg, effAlg)
	}

	kid := strings.TrimSpace(recipientPub.KID)
	if kid == "" && effAlg != "dir" {
		if pubJWK, err := recipientPub.PublicJWK(); err == nil {
			kid, _ = pubJWK["kid"].(string)
		}
	}

	hdr := JWEHeader{
		Alg: effAlg,
		Enc: effEnc,
		Kid: kid,
		Typ: "oauth-authz-req+jwt",
		Cty: "oauth-authz-req+jwt",
	}

	var cek []byte
	var encryptedKey []byte

	switch effAlg {
	case JWEAlgRSAOAEP256:
		rsaPub := recipientPub.rsaPublic()
		if rsaPub == nil || rsaPub.N == nil || rsaPub.N.BitLen() < 2048 || rsaPub.E < 65537 || rsaPub.E%2 == 0 {
			return "", fmt.Errorf("%w: RSA-OAEP-256 requires >= 2048-bit RSA public key", ErrInvalidJWE)
		}
		cek = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, cek); err != nil {
			return "", err
		}
		var err error
		encryptedKey, err = rsa.EncryptOAEP(sha256.New(), rand.Reader, rsaPub, cek, nil)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrInvalidJWE, err)
		}

	case JWEAlgECDHES:
		ecdhPub := recipientPub.ecdhPublic()
		if ecdhPub == nil {
			return "", fmt.Errorf("%w: ECDH-ES requires P-256 or X25519 recipient public key", ErrInvalidJWE)
		}
		ephemPriv, err := ecdhPub.Curve().GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		epkJWK, err := ecdhPublicKeyToJWK(ephemPriv.PublicKey())
		if err != nil {
			return "", err
		}
		hdr.EPK = epkJWK
		sharedZ, err := ephemPriv.ECDH(ecdhPub)
		if err != nil || isAllZeroBytes(sharedZ) {
			return "", ErrInvalidJWE
		}
		cek, err = concatKDFSHA256(sharedZ, effEnc, nil, nil, 256)
		if err != nil {
			return "", err
		}
		encryptedKey = nil

	case JWEAlgECDHESA256KW:
		ecdhPub := recipientPub.ecdhPublic()
		if ecdhPub == nil {
			return "", fmt.Errorf("%w: ECDH-ES+A256KW requires P-256 or X25519 recipient public key", ErrInvalidJWE)
		}
		ephemPriv, err := ecdhPub.Curve().GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		epkJWK, err := ecdhPublicKeyToJWK(ephemPriv.PublicKey())
		if err != nil {
			return "", err
		}
		hdr.EPK = epkJWK
		sharedZ, err := ephemPriv.ECDH(ecdhPub)
		if err != nil || isAllZeroBytes(sharedZ) {
			return "", ErrInvalidJWE
		}
		kek, err := concatKDFSHA256(sharedZ, JWEAlgECDHESA256KW, nil, nil, 256)
		if err != nil {
			return "", err
		}
		cek = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, cek); err != nil {
			return "", err
		}
		encryptedKey, err = aesKeyWrapRFC3394(kek, cek)
		if err != nil {
			return "", err
		}

	case "dir":
		if len(recipientPub.AllowDirectCEK) != 32 {
			return "", fmt.Errorf("%w: direct encryption is disabled unless explicitly configured", ErrInvalidJWE)
		}
		cek = bytes.Clone(recipientPub.AllowDirectCEK)
		encryptedKey = nil

	default:
		return "", fmt.Errorf("%w: unsupported JWE key management alg %q", ErrInvalidJWE, effAlg)
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", ErrInvalidJWE
	}
	protectedB64 := base64.RawURLEncoding.EncodeToString(hdrJSON)

	var iv [12]byte
	if _, err := io.ReadFull(rand.Reader, iv[:]); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return "", ErrInvalidJWE
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrInvalidJWE
	}

	sealed := gcm.Seal(nil, iv[:], []byte(inner), []byte(protectedB64))
	tagOffset := len(sealed) - gcm.Overhead()
	ciphertext := sealed[:tagOffset]
	tag := sealed[tagOffset:]

	compact := strings.Join([]string{
		protectedB64,
		base64.RawURLEncoding.EncodeToString(encryptedKey),
		base64.RawURLEncoding.EncodeToString(iv[:]),
		base64.RawURLEncoding.EncodeToString(ciphertext),
		base64.RawURLEncoding.EncodeToString(tag),
	}, ".")
	if len(compact) > MaxCompactJWEBytes {
		return "", ErrInvalidJWE
	}
	return compact, nil
}

// DecryptJARRequestObject validates and decrypts a 5-part Compact JWE carrying an RFC 9101 signed Request Object.
// It enforces <= 64 KiB bounds, rejects "alg":"none" (and "dir" unless explicitly configured), verifies curve points,
// requires `cty` to be `"JWT"` or `"oauth-authz-req+jwt"` (case-insensitive), and ensures the decrypted plaintext
// is a 3-part JWS so an attacker can never bypass client signature authentication via public-key encryption.
func DecryptJARRequestObject(compactJWE string, serverKeys []JWEKeyMaterial) (string, JWEHeader, error) {
	var zeroHdr JWEHeader
	trimmed := strings.TrimSpace(compactJWE)
	if trimmed == "" || len(trimmed) > MaxCompactJWEBytes || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", zeroHdr, ErrInvalidJWE
	}
	if len(serverKeys) == 0 {
		return "", zeroHdr, ErrInvalidJWE
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) != 5 || parts[0] == "" || parts[2] == "" || parts[3] == "" || parts[4] == "" {
		return "", zeroHdr, ErrInvalidJWE
	}

	protectedBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return "", zeroHdr, ErrInvalidJWE
	}
	hdr, err := parseStrictJWEHeader(protectedBytes)
	if err != nil {
		return "", zeroHdr, err
	}
	if len(hdr.Crit) > 0 {
		return "", zeroHdr, ErrInvalidJWE
	}
	if hdr.Enc != JWEEncA256GCM {
		return "", zeroHdr, ErrInvalidJWE
	}
	if !isAllowedEncryptedJARCty(hdr.Cty) {
		return "", zeroHdr, ErrInvalidJWE
	}
	if hdr.Typ != "" && !isAllowedJARTyp(hdr.Typ) {
		return "", zeroHdr, ErrInvalidJWE
	}

	var encryptedKey []byte
	if parts[1] != "" {
		encryptedKey, err = decodeStrictBase64URL(parts[1])
		if err != nil {
			return "", zeroHdr, ErrInvalidJWE
		}
	}
	iv, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(iv) != 12 {
		return "", zeroHdr, ErrInvalidJWE
	}
	ciphertext, err := decodeStrictBase64URL(parts[3])
	if err != nil || len(ciphertext) == 0 {
		return "", zeroHdr, ErrInvalidJWE
	}
	tag, err := decodeStrictBase64URL(parts[4])
	if err != nil || len(tag) != 16 {
		return "", zeroHdr, ErrInvalidJWE
	}

	var apuBytes, apvBytes []byte
	if hdr.APU != "" {
		apuBytes, err = decodeStrictBase64URL(hdr.APU)
		if err != nil {
			return "", zeroHdr, ErrInvalidJWE
		}
	}
	if hdr.APV != "" {
		apvBytes, err = decodeStrictBase64URL(hdr.APV)
		if err != nil {
			return "", zeroHdr, ErrInvalidJWE
		}
	}

	switch hdr.Alg {
	case JWEAlgRSAOAEP256:
		if len(encryptedKey) < 256 || len(encryptedKey) > 1024 || len(hdr.EPK) > 0 {
			return "", zeroHdr, ErrInvalidJWE
		}
	case JWEAlgECDHES:
		if len(encryptedKey) != 0 || len(hdr.EPK) == 0 {
			return "", zeroHdr, ErrInvalidJWE
		}
	case JWEAlgECDHESA256KW:
		if len(encryptedKey) != 40 || len(hdr.EPK) == 0 {
			return "", zeroHdr, ErrInvalidJWE
		}
	case "dir":
		if len(encryptedKey) != 0 || len(hdr.EPK) > 0 {
			return "", zeroHdr, ErrInvalidJWE
		}
	default:
		// Includes "none" and any unknown/symmetric algorithms.
		return "", zeroHdr, ErrInvalidJWE
	}

	var ephemPub *ecdh.PublicKey
	if hdr.Alg == JWEAlgECDHES || hdr.Alg == JWEAlgECDHESA256KW {
		ephemPub, err = parseECDHPublicKeyFromJWK(hdr.EPK)
		if err != nil {
			return "", zeroHdr, ErrInvalidJWE
		}
	}

	aad := []byte(parts[0])
	sealed := make([]byte, len(ciphertext)+len(tag))
	copy(sealed, ciphertext)
	copy(sealed[len(ciphertext):], tag)

	candidates := selectCandidateJWEKeys(serverKeys, hdr.Alg, hdr.Kid, ephemPub)
	for _, keyMat := range candidates {
		cek, decErr := deriveOrUnwrapJWECEK(hdr.Alg, hdr.Enc, keyMat, encryptedKey, ephemPub, apuBytes, apvBytes)
		if decErr != nil || len(cek) != 32 {
			continue
		}
		block, cErr := aes.NewCipher(cek)
		if cErr != nil {
			continue
		}
		gcm, gErr := cipher.NewGCM(block)
		if gErr != nil {
			continue
		}
		plaintext, openErr := gcm.Open(nil, iv, sealed, aad)
		if openErr != nil {
			continue
		}
		inner := strings.TrimSpace(string(plaintext))
		if err := validateSignedInnerJARFormat(inner); err != nil {
			return "", zeroHdr, ErrInvalidJWE
		}
		return inner, hdr, nil
	}

	return "", zeroHdr, ErrInvalidJWE
}

func validateSignedInnerJARFormat(inner string) error {
	if inner == "" || len(inner) > maxJARBytes || strings.ContainsAny(inner, " \t\r\n") {
		return ErrInvalidJWE
	}
	jwsParts := strings.Split(inner, ".")
	if len(jwsParts) != 3 || jwsParts[0] == "" || jwsParts[1] == "" || jwsParts[2] == "" {
		return ErrInvalidJWE
	}
	hdrBytes, err := decodeStrictBase64URL(jwsParts[0])
	if err != nil {
		return ErrInvalidJWE
	}
	var jwsHdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(hdrBytes, &jwsHdr); err != nil {
		return ErrInvalidJWE
	}
	if jwsHdr.Alg != "ES256" && jwsHdr.Alg != "RS256" && jwsHdr.Alg != "EdDSA" {
		return ErrInvalidJWE
	}
	return nil
}

func isAllowedEncryptedJARCty(rawCty string) bool {
	cty := strings.ToLower(strings.TrimSpace(rawCty))
	cty = strings.TrimPrefix(cty, "application/")
	return cty == "jwt" || cty == "oauth-authz-req+jwt"
}

func parseStrictJWEHeader(raw []byte) (JWEHeader, error) {
	var zero JWEHeader
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	obj, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return zero, ErrInvalidJWE
	}
	if _, err := dec.Token(); err != io.EOF {
		return zero, ErrInvalidJWE
	}
	var hdr JWEHeader
	if err := json.Unmarshal(raw, &hdr); err != nil {
		return zero, ErrInvalidJWE
	}
	_ = obj
	return hdr, nil
}

func selectCandidateJWEKeys(keys []JWEKeyMaterial, alg, kid string, ephemPub *ecdh.PublicKey) []JWEKeyMaterial {
	var matchingKID []JWEKeyMaterial
	var withoutKID []JWEKeyMaterial

	for _, k := range keys {
		if k.Use != "" && strings.TrimSpace(k.Use) != "enc" {
			continue
		}
		if k.Alg != "" && strings.TrimSpace(k.Alg) != alg {
			continue
		}
		switch alg {
		case JWEAlgRSAOAEP256:
			if k.RSAPrivateKey == nil {
				continue
			}
		case JWEAlgECDHES, JWEAlgECDHESA256KW:
			if k.ECDHPrivateKey == nil || ephemPub == nil || k.ECDHPrivateKey.Curve() != ephemPub.Curve() {
				continue
			}
		case "dir":
			if k.Alg != "dir" || len(k.AllowDirectCEK) != 32 {
				continue
			}
		default:
			continue
		}

		effKID := strings.TrimSpace(k.KID)
		if effKID == "" && alg != "dir" {
			if pubJWK, err := k.PublicJWK(); err == nil {
				effKID, _ = pubJWK["kid"].(string)
			}
		}
		if kid != "" {
			if effKID == kid {
				matchingKID = append(matchingKID, k)
			} else if effKID == "" {
				withoutKID = append(withoutKID, k)
			}
		} else {
			matchingKID = append(matchingKID, k)
		}
	}
	if len(matchingKID) > 0 {
		return matchingKID
	}
	return withoutKID
}

func deriveOrUnwrapJWECEK(
	alg, enc string,
	keyMat JWEKeyMaterial,
	encryptedKey []byte,
	ephemPub *ecdh.PublicKey,
	apu, apv []byte,
) ([]byte, error) {
	switch alg {
	case JWEAlgRSAOAEP256:
		priv := keyMat.RSAPrivateKey
		if priv == nil || priv.N == nil || priv.N.BitLen() < 2048 {
			return nil, ErrInvalidJWE
		}
		cek, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, priv, encryptedKey, nil)
		if err != nil || len(cek) != 32 {
			return nil, ErrInvalidJWE
		}
		return cek, nil

	case JWEAlgECDHES:
		sharedZ, err := keyMat.ECDHPrivateKey.ECDH(ephemPub)
		if err != nil || isAllZeroBytes(sharedZ) {
			return nil, ErrInvalidJWE
		}
		return concatKDFSHA256(sharedZ, enc, apu, apv, 256)

	case JWEAlgECDHESA256KW:
		sharedZ, err := keyMat.ECDHPrivateKey.ECDH(ephemPub)
		if err != nil || isAllZeroBytes(sharedZ) {
			return nil, ErrInvalidJWE
		}
		kek, err := concatKDFSHA256(sharedZ, JWEAlgECDHESA256KW, apu, apv, 256)
		if err != nil {
			return nil, err
		}
		return aesKeyUnwrapRFC3394(kek, encryptedKey)

	case "dir":
		if keyMat.Alg != "dir" || len(keyMat.AllowDirectCEK) != 32 {
			return nil, ErrInvalidJWE
		}
		return bytes.Clone(keyMat.AllowDirectCEK), nil

	default:
		return nil, ErrInvalidJWE
	}
}

func isAllZeroBytes(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

// concatKDFSHA256 implements NIST SP 800-56A §5.8.1 Concat KDF with SHA-256 per RFC 7518 §4.6.2.
func concatKDFSHA256(sharedSecret []byte, algID string, apu, apv []byte, keyDataLenBits uint32) ([]byte, error) {
	if len(sharedSecret) == 0 || keyDataLenBits == 0 || keyDataLenBits%8 != 0 || keyDataLenBits > 8192 {
		return nil, ErrInvalidJWE
	}
	outBytes := int(keyDataLenBits / 8)
	reps := (outBytes + sha256.Size - 1) / sha256.Size

	algBytes := []byte(algID)
	otherInfoLen := 4 + len(algBytes) + 4 + len(apu) + 4 + len(apv) + 4
	otherInfo := make([]byte, 0, otherInfoLen)
	otherInfo = appendUint32LengthPrefixed(otherInfo, algBytes)
	otherInfo = appendUint32LengthPrefixed(otherInfo, apu)
	otherInfo = appendUint32LengthPrefixed(otherInfo, apv)
	var suppPub [4]byte
	binary.BigEndian.PutUint32(suppPub[:], keyDataLenBits)
	otherInfo = append(otherInfo, suppPub[:]...)

	derived := make([]byte, 0, reps*sha256.Size)
	h := sha256.New()
	var counter [4]byte
	for round := 1; round <= reps; round++ {
		h.Reset()
		binary.BigEndian.PutUint32(counter[:], uint32(round))
		_, _ = h.Write(counter[:])
		_, _ = h.Write(sharedSecret)
		_, _ = h.Write(otherInfo)
		derived = h.Sum(derived)
	}
	return derived[:outBytes], nil
}

func appendUint32LengthPrefixed(dst, data []byte) []byte {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	dst = append(dst, lenBuf[:]...)
	return append(dst, data...)
}

// aesKeyWrapRFC3394 wraps plaintext key material (multiple of 8 bytes, >= 16 bytes) using AES-256 KEK per RFC 3394 §2.2.1.
func aesKeyWrapRFC3394(kek, plaintext []byte) ([]byte, error) {
	if len(kek) != 32 || len(plaintext) < 16 || len(plaintext)%8 != 0 {
		return nil, ErrInvalidJWE
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, ErrInvalidJWE
	}
	n := len(plaintext) / 8
	a := aesKWDefaultIV
	r := bytes.Clone(plaintext)
	var buf [16]byte
	var tBytes [8]byte

	for j := 0; j <= 5; j++ {
		for i := 1; i <= n; i++ {
			copy(buf[0:8], a[:])
			copy(buf[8:16], r[(i-1)*8:i*8])
			block.Encrypt(buf[:], buf[:])
			binary.BigEndian.PutUint64(tBytes[:], uint64(n*j+i))
			for k := 0; k < 8; k++ {
				a[k] = buf[k] ^ tBytes[k]
			}
			copy(r[(i-1)*8:i*8], buf[8:16])
		}
	}

	out := make([]byte, 8+len(r))
	copy(out[0:8], a[:])
	copy(out[8:], r)
	return out, nil
}

// aesKeyUnwrapRFC3394 unwraps an RFC 3394 AES-256 wrapped key and verifies the integrity check value in constant time.
func aesKeyUnwrapRFC3394(kek, wrapped []byte) ([]byte, error) {
	if len(kek) != 32 || len(wrapped) < 24 || len(wrapped)%8 != 0 {
		return nil, ErrInvalidJWE
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, ErrInvalidJWE
	}
	n := (len(wrapped) / 8) - 1
	var a [8]byte
	copy(a[:], wrapped[0:8])
	r := bytes.Clone(wrapped[8:])
	var buf [16]byte
	var tBytes [8]byte

	for j := 5; j >= 0; j-- {
		for i := n; i >= 1; i-- {
			binary.BigEndian.PutUint64(tBytes[:], uint64(n*j+i))
			for k := 0; k < 8; k++ {
				buf[k] = a[k] ^ tBytes[k]
			}
			copy(buf[8:16], r[(i-1)*8:i*8])
			block.Decrypt(buf[:], buf[:])
			copy(a[:], buf[0:8])
			copy(r[(i-1)*8:i*8], buf[8:16])
		}
	}

	if subtle.ConstantTimeCompare(a[:], aesKWDefaultIV[:]) != 1 {
		return nil, ErrInvalidJWE
	}
	return r, nil
}

func ecdhPublicKeyToJWK(pub *ecdh.PublicKey) (map[string]any, error) {
	if pub == nil {
		return nil, ErrInvalidJWE
	}
	raw := pub.Bytes()
	switch pub.Curve() {
	case ecdh.P256():
		if len(raw) != 65 || raw[0] != 0x04 {
			return nil, ErrInvalidJWE
		}
		return map[string]any{
			"kty": "EC",
			"crv": "P-256",
			"x":   base64.RawURLEncoding.EncodeToString(raw[1:33]),
			"y":   base64.RawURLEncoding.EncodeToString(raw[33:65]),
		}, nil
	case ecdh.X25519():
		if len(raw) != 32 {
			return nil, ErrInvalidJWE
		}
		return map[string]any{
			"kty": "OKP",
			"crv": "X25519",
			"x":   base64.RawURLEncoding.EncodeToString(raw),
		}, nil
	default:
		return nil, ErrInvalidJWE
	}
}

func parseECDHPublicKeyFromJWK(jwk map[string]any) (*ecdh.PublicKey, error) {
	if len(jwk) == 0 {
		return nil, ErrInvalidJWE
	}
	for _, priv := range forbiddenJWKPrivateMembers {
		if _, exists := jwk[priv]; exists {
			return nil, ErrInvalidJWE
		}
	}
	kty, _ := jwk["kty"].(string)
	crv, _ := jwk["crv"].(string)
	switch {
	case kty == "EC" && crv == "P-256":
		xStr, _ := jwk["x"].(string)
		yStr, _ := jwk["y"].(string)
		xBytes, errX := decodeStrictBase64URL(xStr)
		yBytes, errY := decodeStrictBase64URL(yStr)
		if errX != nil || errY != nil || len(xBytes) != 32 || len(yBytes) != 32 {
			return nil, ErrInvalidJWE
		}
		var uncompressed [65]byte
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		pub, err := ecdh.P256().NewPublicKey(uncompressed[:])
		if err != nil {
			return nil, ErrInvalidJWE
		}
		return pub, nil

	case kty == "OKP" && crv == "X25519":
		xStr, _ := jwk["x"].(string)
		xBytes, errX := decodeStrictBase64URL(xStr)
		if errX != nil || len(xBytes) != 32 {
			return nil, ErrInvalidJWE
		}
		pub, err := ecdh.X25519().NewPublicKey(xBytes)
		if err != nil {
			return nil, ErrInvalidJWE
		}
		return pub, nil

	default:
		return nil, ErrInvalidJWE
	}
}

func parseRSAPublicKeyFromJWK(jwk map[string]any) (*rsa.PublicKey, error) {
	nStr, _ := jwk["n"].(string)
	eStr, _ := jwk["e"].(string)
	nBytes, errN := decodeStrictBase64URL(nStr)
	eBytes, errE := decodeStrictBase64URL(eStr)
	if errN != nil || errE != nil || len(nBytes) < 256 || len(nBytes) > 1024 || len(eBytes) == 0 || len(eBytes) > 4 {
		return nil, ErrInvalidJWE
	}
	nBig := new(big.Int).SetBytes(nBytes)
	if nBig.BitLen() < 2048 {
		return nil, ErrInvalidJWE
	}
	eBig := new(big.Int).SetBytes(eBytes)
	if !eBig.IsInt64() {
		return nil, ErrInvalidJWE
	}
	eInt := int(eBig.Int64())
	if eInt < 65537 || eInt%2 == 0 {
		return nil, ErrInvalidJWE
	}
	return &rsa.PublicKey{N: nBig, E: eInt}, nil
}

func computeAnyPublicJWKThumbprintSHA256(jwk map[string]any) (string, error) {
	if kty, _ := jwk["kty"].(string); kty == "OKP" {
		if crv, _ := jwk["crv"].(string); crv == "X25519" {
			for _, priv := range forbiddenJWKPrivateMembers {
				if _, exists := jwk[priv]; exists {
					return "", ErrInvalidJWE
				}
			}
			xStr, _ := jwk["x"].(string)
			xBytes, err := decodeStrictBase64URL(xStr)
			if err != nil || len(xBytes) != 32 {
				return "", ErrInvalidJWE
			}
			canonical, err := json.Marshal(canonicalOKPJWK{
				Crv: "X25519",
				Kty: "OKP",
				X:   xStr,
			})
			if err != nil {
				return "", ErrInvalidJWE
			}
			sum := sha256.Sum256(canonical)
			return base64.RawURLEncoding.EncodeToString(sum[:]), nil
		}
	}
	return ComputeJWKThumbprintSHA256(jwk)
}

func (s *OAuth2Server) peekRequestObjectIssuer(rawObj string) string {
	trimmed := strings.TrimSpace(rawObj)
	if strings.Count(trimmed, ".") == 4 && len(s.cfg.RequestObjectEncryptionKeys) > 0 {
		innerJWS, _, err := DecryptJARRequestObject(trimmed, s.cfg.RequestObjectEncryptionKeys)
		if err != nil {
			return ""
		}
		return peekJWTIssuer(innerJWS)
	}
	return peekJWTIssuer(trimmed)
}

// ============================================================================
// RFC 9901: Selective-Disclosure JWT (SD-JWT, dc+sd-jwt) & Key Binding (kb+jwt)
// ============================================================================

// SDJWTArrayElement marks an array item as selectively disclosable (`{"...": "<sha256-digest>"}`)
// when constructing claims for IssueSDJWT per RFC 9901 §4.2.2.
type SDJWTArrayElement struct {
	Value any
}

// SDJWTIssueOptions configures RFC 9901 SD-JWT (`dc+sd-jwt` / `vc+sd-jwt`) credential issuance.
type SDJWTIssueOptions struct {
	Issuer                   string
	Subject                  string
	VerifiableCredentialType string
	Audience                 string
	IssuedAt                 time.Time
	NotBefore                time.Time
	ExpiresAt                time.Time
	KID                      string
	Typ                      string
	Alg                      string
	AlwaysDisclosedClaims    map[string]any
	SelectiveClaims          map[string]any
	DecoyCount               int
	HolderPublicJWK          map[string]any
	Status                   *StatusListReference
}

// SDJWTVerifyOptions configures RFC 9901 SD-JWT and `kb+jwt` presentation verification.
type SDJWTVerifyOptions struct {
	ExpectedIssuer     string
	ExpectedVCT        string
	RequireKeyBinding  bool
	ExpectedAudience   string
	ExpectedNonce      string
	MaxKeyBindingAge   time.Duration
	MaxClockSkew       time.Duration
	StatusListResolver StatusListResolver
	Now                func() time.Time
}

// VerifiedSDJWTResult contains the reconstructed claims and holder proof metadata of a verified SD-JWT presentation.
type VerifiedSDJWTResult struct {
	Issuer                   string               `json:"iss,omitempty"`
	Subject                  string               `json:"sub,omitempty"`
	VerifiableCredentialType string               `json:"vct,omitempty"`
	Claims                   map[string]any       `json:"claims"`
	DisclosedClaimNames      []string             `json:"disclosed_claim_names,omitempty"`
	ConfirmationJWK          map[string]any       `json:"cnf_jwk,omitempty"`
	Status                   *StatusListReference `json:"status,omitempty"`
	KeyBindingVerified       bool                 `json:"key_binding_verified"`
	KeyBindingAudience       string         `json:"kb_aud,omitempty"`
	KeyBindingNonce          string         `json:"kb_nonce,omitempty"`
	KeyBindingIssuedAt       int64          `json:"kb_iat,omitempty"`
	SDHash                   string         `json:"sd_hash,omitempty"`
	IssuedAt                 int64          `json:"iat,omitempty"`
	ExpiresAt                int64          `json:"exp,omitempty"`
}

type parsedSDJWTDisclosure struct {
	raw           string
	digest        string
	salt          string
	claimName     string
	value         any
	isArrayElem   bool
}

var reservedTopLevelSDJWTClaims = []string{
	"iss", "exp", "nbf", "cnf", "vct", "_sd", "_sd_alg", "...",
}

// IssueSDJWT creates a salted RFC 9901 Selective-Disclosure JWT (`<issuer-jwt>~<d1>~...~<dN>~`)
// with 128-bit CSPRNG salts, sorted `_sd` SHA-256 digests, optional indistinguishable decoy digests,
// optional `cnf.jwk` holder key binding, and asymmetric `ES256`, `RS256`, or `EdDSA` signing.
func IssueSDJWT(signer any, opts SDJWTIssueOptions) (string, error) {
	if signer == nil {
		return "", ErrInvalidSDJWT
	}
	alg, err := resolveAsymmetricSigningAlg(signer, opts.Alg)
	if err != nil {
		return "", ErrInvalidSDJWT
	}

	typ := strings.TrimSpace(opts.Typ)
	if typ == "" {
		typ = SDJWTTypDC
	}
	if !isAllowedSDJWTTyp(typ) {
		return "", ErrInvalidSDJWT
	}
	if opts.DecoyCount < 0 || opts.DecoyCount > 128 {
		return "", ErrInvalidSDJWT
	}

	iss := strings.TrimSpace(opts.Issuer)
	if iss == "" {
		return "", ErrInvalidSDJWT
	}

	iat := opts.IssuedAt
	if iat.IsZero() {
		iat = time.Now().UTC()
	} else {
		iat = iat.UTC()
	}

	payload := make(map[string]any)
	var disclosures []string

	for k, v := range opts.AlwaysDisclosedClaims {
		if !isValidSDJWTClaimName(k) || slices.Contains(reservedTopLevelSDJWTClaims, k) {
			return "", ErrInvalidSDJWT
		}
		processedVal, elemDisclosures, err := buildSDJWTValueWithArrayElements(v)
		if err != nil {
			return "", err
		}
		disclosures = append(disclosures, elemDisclosures...)
		payload[k] = processedVal
	}

	// Sort selective claim keys before generating disclosures for deterministic issuance ordering.
	selKeys := make([]string, 0, len(opts.SelectiveClaims))
	for k := range opts.SelectiveClaims {
		selKeys = append(selKeys, k)
	}
	slices.Sort(selKeys)

	sdDigests := make([]string, 0, len(selKeys)+opts.DecoyCount)
	seenDigests := make(map[string]struct{}, len(selKeys)+opts.DecoyCount)

	for _, claimName := range selKeys {
		if !isValidSDJWTClaimName(claimName) || slices.Contains(reservedTopLevelSDJWTClaims, claimName) {
			return "", ErrInvalidSDJWT
		}
		if _, conflict := payload[claimName]; conflict {
			return "", ErrInvalidSDJWT
		}
		processedVal, elemDisclosures, err := buildSDJWTValueWithArrayElements(opts.SelectiveClaims[claimName])
		if err != nil {
			return "", err
		}
		salt, err := randomBase64URL(16) // 128-bit CSPRNG salt per RFC 9901 §4.2.1
		if err != nil {
			return "", err
		}
		discB64, dig, err := encodeObjectPropertyDisclosure(salt, claimName, processedVal)
		if err != nil {
			return "", err
		}
		disclosures = append(disclosures, discB64)
		disclosures = append(disclosures, elemDisclosures...)
		sdDigests = append(sdDigests, dig)
		seenDigests[dig] = struct{}{}
	}

	for i := 0; i < opts.DecoyCount; i++ {
		var rnd [32]byte
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			return "", err
		}
		sum := sha256.Sum256(rnd[:])
		decoyDig := base64.RawURLEncoding.EncodeToString(sum[:])
		if _, dup := seenDigests[decoyDig]; dup {
			i--
			continue
		}
		seenDigests[decoyDig] = struct{}{}
		sdDigests = append(sdDigests, decoyDig)
	}

	slices.Sort(sdDigests)
	if len(sdDigests) > 0 || len(disclosures) > 0 {
		payload["_sd_alg"] = "sha-256"
	}
	if len(sdDigests) > 0 {
		payload["_sd"] = sdDigests
	}

	payload["iss"] = iss
	if sub := strings.TrimSpace(opts.Subject); sub != "" {
		payload["sub"] = sub
	}
	if vct := strings.TrimSpace(opts.VerifiableCredentialType); vct != "" {
		payload["vct"] = vct
	}
	if aud := strings.TrimSpace(opts.Audience); aud != "" {
		payload["aud"] = aud
	}
	payload["iat"] = iat.Unix()
	if !opts.NotBefore.IsZero() {
		payload["nbf"] = opts.NotBefore.UTC().Unix()
	}
	if !opts.ExpiresAt.IsZero() {
		if !opts.ExpiresAt.UTC().After(iat) {
			return "", ErrInvalidSDJWT
		}
		payload["exp"] = opts.ExpiresAt.UTC().Unix()
	}

	if len(opts.HolderPublicJWK) > 0 {
		sanitizedHolderJWK, err := sanitizeConfirmationPublicJWK(opts.HolderPublicJWK)
		if err != nil {
			return "", ErrInvalidSDJWT
		}
		payload["cnf"] = map[string]any{
			"jwk": sanitizedHolderJWK,
		}
	}

	if opts.Status != nil {
		if opts.Status.Idx < 0 || strings.TrimSpace(opts.Status.URI) == "" {
			return "", ErrInvalidStatusList
		}
		payload["status"] = map[string]any{
			"status_list": map[string]any{
				"idx": opts.Status.Idx,
				"uri": strings.TrimSpace(opts.Status.URI),
			},
		}
	}

	header := map[string]any{
		"alg": alg,
		"typ": typ,
	}
	if kid := strings.TrimSpace(opts.KID); kid != "" {
		header["kid"] = kid
	}

	issuerJWT, err := signCompactAsymmetricJWS(header, payload, alg, signer)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.Grow(len(issuerJWT) + len(disclosures)*96 + 2)
	b.WriteString(issuerJWT)
	b.WriteByte('~')
	for _, d := range disclosures {
		b.WriteString(d)
		b.WriteByte('~')
	}
	out := b.String()
	if len(out) > MaxSDJWTBytes {
		return "", ErrInvalidSDJWT
	}
	return out, nil
}

func buildSDJWTValueWithArrayElements(v any) (any, []string, error) {
	switch arr := v.(type) {
	case []SDJWTArrayElement:
		outArr := make([]any, 0, len(arr))
		var disclosures []string
		for _, item := range arr {
			salt, err := randomBase64URL(16)
			if err != nil {
				return nil, nil, err
			}
			discB64, dig, err := encodeArrayElementDisclosure(salt, item.Value)
			if err != nil {
				return nil, nil, err
			}
			disclosures = append(disclosures, discB64)
			outArr = append(outArr, map[string]any{"...": dig})
		}
		return outArr, disclosures, nil

	case []any:
		outArr := make([]any, 0, len(arr))
		var disclosures []string
		for _, item := range arr {
			if wrapped, ok := item.(SDJWTArrayElement); ok {
				salt, err := randomBase64URL(16)
				if err != nil {
					return nil, nil, err
				}
				discB64, dig, err := encodeArrayElementDisclosure(salt, wrapped.Value)
				if err != nil {
					return nil, nil, err
				}
				disclosures = append(disclosures, discB64)
				outArr = append(outArr, map[string]any{"...": dig})
			} else {
				outArr = append(outArr, item)
			}
		}
		return outArr, disclosures, nil

	default:
		return v, nil, nil
	}
}

func encodeObjectPropertyDisclosure(salt, claimName string, claimValue any) (string, string, error) {
	rawJSON, err := json.Marshal([]any{salt, claimName, claimValue})
	if err != nil {
		return "", "", ErrInvalidSDJWT
	}
	discB64 := base64.RawURLEncoding.EncodeToString(rawJSON)
	return discB64, computeSDJWTDigestSHA256(discB64), nil
}

func encodeArrayElementDisclosure(salt string, elemValue any) (string, string, error) {
	rawJSON, err := json.Marshal([]any{salt, elemValue})
	if err != nil {
		return "", "", ErrInvalidSDJWT
	}
	discB64 := base64.RawURLEncoding.EncodeToString(rawJSON)
	return discB64, computeSDJWTDigestSHA256(discB64), nil
}

func computeSDJWTDigestSHA256(asciiInput string) string {
	sum := sha256.Sum256([]byte(asciiInput))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// SelectSDJWTDisclosures filters an issued SD-JWT to retain only the disclosures matching claimNames
// (including any selectively disclosable array elements inside selected array claims), returning `<issuer-jwt>~<selected>~`.
func SelectSDJWTDisclosures(sdjwt string, claimNames []string) (string, error) {
	issuerJWT, rawDisclosures, _, err := splitRawSDJWT(sdjwt)
	if err != nil {
		return "", err
	}
	jwtParts := strings.Split(issuerJWT, ".")
	if len(jwtParts) != 3 {
		return "", ErrInvalidSDJWT
	}
	payloadBytes, err := decodeStrictBase64URL(jwtParts[1])
	if err != nil {
		return "", ErrInvalidSDJWT
	}
	var issuerPayload map[string]any
	if err := json.Unmarshal(payloadBytes, &issuerPayload); err != nil {
		return "", ErrInvalidSDJWT
	}

	wanted := make(map[string]bool, len(claimNames))
	for _, name := range claimNames {
		trimmed := strings.TrimSpace(name)
		if trimmed != "" {
			wanted[trimmed] = true
		}
	}

	parsed := make([]parsedSDJWTDisclosure, 0, len(rawDisclosures))
	wantedElemDigests := make(map[string]bool)

	// Collect array-element digests referenced by plain top-level array claims requested in claimNames.
	for k, v := range issuerPayload {
		if wanted[k] {
			collectArrayPlaceholderDigests(v, wantedElemDigests)
		}
	}

	for _, rawD := range rawDisclosures {
		d, err := parseSingleDisclosure(rawD)
		if err != nil {
			return "", err
		}
		parsed = append(parsed, d)
		if !d.isArrayElem && wanted[d.claimName] {
			collectArrayPlaceholderDigests(d.value, wantedElemDigests)
		}
	}

	var b strings.Builder
	b.WriteString(issuerJWT)
	b.WriteByte('~')
	for _, d := range parsed {
		if (!d.isArrayElem && wanted[d.claimName]) || (d.isArrayElem && wantedElemDigests[d.digest]) {
			b.WriteString(d.raw)
			b.WriteByte('~')
		}
	}
	return b.String(), nil
}

func collectArrayPlaceholderDigests(v any, dst map[string]bool) {
	arr, ok := v.([]any)
	if !ok {
		return
	}
	for _, elem := range arr {
		if m, ok := elem.(map[string]any); ok && len(m) == 1 {
			if dig, ok := m["..."].(string); ok && dig != "" {
				dst[dig] = true
			}
		}
	}
}

// CreateSDJWTPresentation appends a signed RFC 9901 Key-Binding JWT (`typ: "kb+jwt"`) binding `sd_hash`
// (`base64url(SHA-256(ASCII("<issuer-jwt>~<selected_d1>~...~")))`), `aud`, `nonce`, and `iat` to the holder's private key.
func CreateSDJWTPresentation(
	filteredSDJWT string,
	holderSigner any,
	holderAlg, aud, nonce string,
	now time.Time,
) (string, error) {
	if holderSigner == nil {
		return "", ErrInvalidKeyBinding
	}
	effAud := strings.TrimSpace(aud)
	effNonce := strings.TrimSpace(nonce)
	if effAud == "" || effNonce == "" {
		return "", ErrInvalidKeyBinding
	}
	alg, err := resolveAsymmetricSigningAlg(holderSigner, holderAlg)
	if err != nil {
		return "", ErrInvalidKeyBinding
	}

	issuerJWT, rawDisclosures, existingKB, err := splitRawSDJWT(filteredSDJWT)
	if err != nil || existingKB != "" {
		return "", ErrInvalidSDJWT
	}
	for _, rawD := range rawDisclosures {
		if _, err := parseSingleDisclosure(rawD); err != nil {
			return "", err
		}
	}

	var prefixBuf strings.Builder
	prefixBuf.WriteString(issuerJWT)
	prefixBuf.WriteByte('~')
	for _, d := range rawDisclosures {
		prefixBuf.WriteString(d)
		prefixBuf.WriteByte('~')
	}
	sdjwtPrefix := prefixBuf.String()
	sdHash := computeSDJWTDigestSHA256(sdjwtPrefix)

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	kbHeader := map[string]any{
		"alg": alg,
		"typ": SDJWTKeyBindTyp,
	}
	kbPayload := map[string]any{
		"iat":     now.Unix(),
		"aud":     effAud,
		"nonce":   effNonce,
		"sd_hash": sdHash,
	}
	kbJWT, err := signCompactAsymmetricJWS(kbHeader, kbPayload, alg, holderSigner)
	if err != nil {
		return "", ErrInvalidKeyBinding
	}
	return sdjwtPrefix + kbJWT, nil
}

// VerifySDJWTPresentation validates an RFC 9901 SD-JWT presentation, verifying the issuer's asymmetric signature,
// `exp`/`nbf` validity, absence of duplicate or unreferenced disclosures, recursive `_sd` and array `{"...": digest}`
// claim reconstruction (stripping `_sd` and `_sd_alg`), and holder `kb+jwt` proof-of-possession (`cnf.jwk`, `sd_hash`,
// `aud`, `nonce`, and `iat` freshness).
func VerifySDJWTPresentation(presentation string, issuerKeys any, opts SDJWTVerifyOptions) (*VerifiedSDJWTResult, error) {
	issuerJWT, rawDisclosures, kbJWT, err := splitRawSDJWT(presentation)
	if err != nil {
		return nil, err
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()
	maxSkew := opts.MaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	skewSec := int64(maxSkew.Seconds())
	maxKBAge := opts.MaxKeyBindingAge
	if maxKBAge <= 0 {
		maxKBAge = 5 * time.Minute
	}

	// 1. Verify Issuer JWS header & signature.
	issParts := strings.Split(issuerJWT, ".")
	if len(issParts) != 3 || issParts[0] == "" || issParts[1] == "" || issParts[2] == "" {
		return nil, ErrInvalidSDJWT
	}
	hdrBytes, err := decodeStrictBase64URL(issParts[0])
	if err != nil {
		return nil, ErrInvalidSDJWT
	}
	var issHdr struct {
		Alg  string   `json:"alg"`
		Typ  string   `json:"typ"`
		Kid  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &issHdr); err != nil || len(issHdr.Crit) > 0 {
		return nil, ErrInvalidSDJWT
	}
	if issHdr.Alg != "ES256" && issHdr.Alg != "RS256" && issHdr.Alg != "EdDSA" {
		return nil, ErrInvalidSDJWT
	}
	if !isAllowedSDJWTTyp(issHdr.Typ) {
		return nil, ErrInvalidSDJWT
	}

	sigBytes, err := decodeStrictBase64URL(issParts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidSDJWT
	}
	if !verifyWithIssuerKeyMaterial(issuerKeys, issHdr.Alg, issHdr.Kid, []byte(issParts[0]+"."+issParts[1]), sigBytes) {
		return nil, ErrInvalidSDJWT
	}

	// 2. Strictly decode issuer payload.
	payloadBytes, err := decodeStrictBase64URL(issParts[1])
	if err != nil {
		return nil, ErrInvalidSDJWT
	}
	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	rawPayload, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return nil, ErrInvalidSDJWT
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidSDJWT
	}

	if rawSDAlg, hasSDAlg := rawPayload["_sd_alg"]; hasSDAlg {
		sdAlgStr, ok := rawSDAlg.(string)
		if !ok || sdAlgStr != "sha-256" {
			return nil, ErrInvalidSDJWT
		}
	}

	issStr, _ := rawPayload["iss"].(string)
	issStr = strings.TrimSpace(issStr)
	if wantIss := strings.TrimSpace(opts.ExpectedIssuer); wantIss != "" {
		if len(issStr) != len(wantIss) || subtle.ConstantTimeCompare([]byte(issStr), []byte(wantIss)) != 1 {
			return nil, ErrInvalidSDJWT
		}
	}
	vctStr, _ := rawPayload["vct"].(string)
	vctStr = strings.TrimSpace(vctStr)
	if wantVCT := strings.TrimSpace(opts.ExpectedVCT); wantVCT != "" {
		if len(vctStr) != len(wantVCT) || subtle.ConstantTimeCompare([]byte(vctStr), []byte(wantVCT)) != 1 {
			return nil, ErrInvalidSDJWT
		}
	}

	var expUnix int64
	if rawExp, hasExp := rawPayload["exp"]; hasExp && rawExp != nil {
		parsedExp, ok := jsonInt64(rawExp)
		if !ok || now.Unix() >= parsedExp+skewSec {
			return nil, fmt.Errorf("%w: %w", ErrInvalidSDJWT, ErrTokenExpired)
		}
		expUnix = parsedExp
	}
	if rawNbf, hasNbf := rawPayload["nbf"]; hasNbf && rawNbf != nil {
		parsedNbf, ok := jsonInt64(rawNbf)
		if !ok || parsedNbf > now.Unix()+skewSec {
			return nil, ErrInvalidSDJWT
		}
	}
	var iatUnix int64
	if rawIat, hasIat := rawPayload["iat"]; hasIat && rawIat != nil {
		parsedIat, ok := jsonInt64(rawIat)
		if !ok {
			return nil, ErrInvalidSDJWT
		}
		iatUnix = parsedIat
	}

	// 3. Parse disclosures and reject duplicate disclosures.
	disclosuresByDigest := make(map[string]parsedSDJWTDisclosure, len(rawDisclosures))
	for _, rawD := range rawDisclosures {
		parsedD, err := parseSingleDisclosure(rawD)
		if err != nil {
			return nil, err
		}
		if _, dup := disclosuresByDigest[parsedD.digest]; dup {
			return nil, ErrInvalidSDJWT
		}
		disclosuresByDigest[parsedD.digest] = parsedD
	}

	// 4. Reconstruct disclosed claims, stripping _sd and _sd_alg and rejecting unreferenced or shadowing disclosures.
	state := &sdjwtReconstructionState{
		disclosures:       disclosuresByDigest,
		referencedDigests: make(map[string]bool, len(disclosuresByDigest)),
		seenPayloadDigest: make(map[string]bool),
	}
	reconstructed, err := state.reconstructObject(rawPayload, 1, true)
	if err != nil {
		return nil, err
	}
	if len(state.referencedDigests) != len(disclosuresByDigest) {
		return nil, ErrInvalidSDJWT
	}

	// 5. Extract cnf.jwk if present and verify Key Binding (kb+jwt) when required.
	var cnfJWK map[string]any
	if rawCnf, hasCnf := rawPayload["cnf"]; hasCnf && rawCnf != nil {
		cnfMap, ok := rawCnf.(map[string]any)
		if !ok {
			return nil, ErrInvalidSDJWT
		}
		if rawJWK, hasJWK := cnfMap["jwk"]; hasJWK && rawJWK != nil {
			jwkMap, ok := rawJWK.(map[string]any)
			if !ok {
				return nil, ErrInvalidSDJWT
			}
			sanitized, err := sanitizeConfirmationPublicJWK(jwkMap)
			if err != nil {
				return nil, ErrInvalidSDJWT
			}
			cnfJWK = sanitized
		}
	}

	mustVerifyKB := opts.RequireKeyBinding ||
		len(cnfJWK) > 0 ||
		strings.TrimSpace(opts.ExpectedAudience) != "" ||
		strings.TrimSpace(opts.ExpectedNonce) != "" ||
		kbJWT != ""

	res := &VerifiedSDJWTResult{
		Issuer:                   issStr,
		VerifiableCredentialType: vctStr,
		Claims:                   reconstructed,
		DisclosedClaimNames:      state.disclosedNames,
		ConfirmationJWK:          cnfJWK,
		IssuedAt:                 iatUnix,
		ExpiresAt:                expUnix,
	}
	if subStr, ok := reconstructed["sub"].(string); ok {
		res.Subject = subStr
	}

	if rawStatus, hasStatus := rawPayload["status"]; hasStatus && rawStatus != nil {
		statusRef, stErr := parseStatusListClaimMap(rawStatus)
		if stErr != nil {
			return nil, stErr
		}
		res.Status = statusRef
		if statusRef != nil && opts.StatusListResolver != nil {
			if _, stErr := CheckCredentialStatusRef(*statusRef, opts.StatusListResolver); stErr != nil {
				return nil, stErr
			}
		}
	}

	if mustVerifyKB {
		if kbJWT == "" || len(cnfJWK) == 0 {
			return nil, ErrInvalidKeyBinding
		}
		var prefixBuf strings.Builder
		prefixBuf.WriteString(issuerJWT)
		prefixBuf.WriteByte('~')
		for _, d := range rawDisclosures {
			prefixBuf.WriteString(d)
			prefixBuf.WriteByte('~')
		}
		expectedSDHash := computeSDJWTDigestSHA256(prefixBuf.String())

		kbAud, kbNonce, kbIat, err := verifyKeyBindingJWT(
			kbJWT,
			cnfJWK,
			expectedSDHash,
			strings.TrimSpace(opts.ExpectedAudience),
			strings.TrimSpace(opts.ExpectedNonce),
			now,
			maxSkew,
			maxKBAge,
		)
		if err != nil {
			return nil, err
		}
		res.KeyBindingVerified = true
		res.KeyBindingAudience = kbAud
		res.KeyBindingNonce = kbNonce
		res.KeyBindingIssuedAt = kbIat
		res.SDHash = expectedSDHash
	}

	return res, nil
}

func splitRawSDJWT(raw string) (issuerJWT string, disclosures []string, kbJWT string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > MaxSDJWTBytes || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", nil, "", ErrInvalidSDJWT
	}
	parts := strings.Split(trimmed, "~")
	if len(parts) < 2 || parts[0] == "" {
		return "", nil, "", ErrInvalidSDJWT
	}
	issuerJWT = parts[0]
	kbJWT = parts[len(parts)-1]
	mid := parts[1 : len(parts)-1]
	for _, d := range mid {
		if d == "" {
			return "", nil, "", ErrInvalidSDJWT
		}
	}
	return issuerJWT, mid, kbJWT, nil
}

func parseSingleDisclosure(rawB64 string) (parsedSDJWTDisclosure, error) {
	var zero parsedSDJWTDisclosure
	rawJSON, err := decodeStrictBase64URL(rawB64)
	if err != nil || len(rawJSON) == 0 {
		return zero, ErrInvalidSDJWT
	}
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	val, err := decodeStrictRARValue(dec, 1)
	if err != nil {
		return zero, ErrInvalidSDJWT
	}
	if _, err := dec.Token(); err != io.EOF {
		return zero, ErrInvalidSDJWT
	}
	arr, ok := val.([]any)
	if !ok || (len(arr) != 2 && len(arr) != 3) {
		return zero, ErrInvalidSDJWT
	}
	salt, okSalt := arr[0].(string)
	if !okSalt || strings.TrimSpace(salt) == "" {
		return zero, ErrInvalidSDJWT
	}
	dig := computeSDJWTDigestSHA256(rawB64)

	if len(arr) == 2 {
		return parsedSDJWTDisclosure{
			raw:         rawB64,
			digest:      dig,
			salt:        salt,
			value:       arr[1],
			isArrayElem: true,
		}, nil
	}

	claimName, okName := arr[1].(string)
	if !okName || !isValidSDJWTClaimName(claimName) {
		return zero, ErrInvalidSDJWT
	}
	return parsedSDJWTDisclosure{
		raw:         rawB64,
		digest:      dig,
		salt:        salt,
		claimName:   claimName,
		value:       arr[2],
		isArrayElem: false,
	}, nil
}

type sdjwtReconstructionState struct {
	disclosures       map[string]parsedSDJWTDisclosure
	referencedDigests map[string]bool
	seenPayloadDigest map[string]bool
	disclosedNames    []string
}

func (st *sdjwtReconstructionState) reconstructObject(obj map[string]any, depth int, topLevel bool) (map[string]any, error) {
	if depth > maxRARObjectDepth {
		return nil, ErrInvalidSDJWT
	}
	out := make(map[string]any, len(obj))

	for k, v := range obj {
		if k == "_sd" {
			continue
		}
		if topLevel && k == "_sd_alg" {
			continue
		}
		processed, err := st.reconstructValue(v, depth+1)
		if err != nil {
			return nil, err
		}
		out[k] = processed
	}

	if rawSD, hasSD := obj["_sd"]; hasSD {
		sdArr, ok := rawSD.([]any)
		if !ok {
			return nil, ErrInvalidSDJWT
		}
		for _, rawDig := range sdArr {
			dig, ok := rawDig.(string)
			if !ok || strings.TrimSpace(dig) == "" {
				return nil, ErrInvalidSDJWT
			}
			if st.seenPayloadDigest[dig] {
				// RFC 9901 §7.1: Reject duplicate digests anywhere in payload.
				return nil, ErrInvalidSDJWT
			}
			st.seenPayloadDigest[dig] = true

			disc, presented := st.disclosures[dig]
			if !presented {
				continue
			}
			if disc.isArrayElem {
				return nil, ErrInvalidSDJWT
			}
			if topLevel && slices.Contains(reservedTopLevelSDJWTClaims, disc.claimName) {
				return nil, ErrInvalidSDJWT
			}
			// RFC 9901 §7.1: Reject disclosure if claim name already exists at the same object level!
			if _, exists := out[disc.claimName]; exists {
				return nil, ErrInvalidSDJWT
			}
			st.referencedDigests[dig] = true
			if topLevel {
				st.disclosedNames = append(st.disclosedNames, disc.claimName)
			}
			processedVal, err := st.reconstructValue(disc.value, depth+1)
			if err != nil {
				return nil, err
			}
			out[disc.claimName] = processedVal
		}
	}

	return out, nil
}

func (st *sdjwtReconstructionState) reconstructValue(v any, depth int) (any, error) {
	if depth > maxRARObjectDepth+1 {
		return nil, ErrInvalidSDJWT
	}
	switch x := v.(type) {
	case map[string]any:
		return st.reconstructObject(x, depth, false)
	case []any:
		outArr := make([]any, 0, len(x))
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if rawDots, hasDots := m["..."]; hasDots {
					// RFC 9901 §4.2.2: An array placeholder object MUST have "..." as its ONLY key.
					if len(m) != 1 {
						return nil, ErrInvalidSDJWT
					}
					dig, ok := rawDots.(string)
					if !ok || strings.TrimSpace(dig) == "" {
						return nil, ErrInvalidSDJWT
					}
					if st.seenPayloadDigest[dig] {
						return nil, ErrInvalidSDJWT
					}
					st.seenPayloadDigest[dig] = true
					disc, presented := st.disclosures[dig]
					if !presented {
						// Undisclosed array element is omitted per RFC 9901 §7.1.
						continue
					}
					if !disc.isArrayElem {
						return nil, ErrInvalidSDJWT
					}
					st.referencedDigests[dig] = true
					elemVal, err := st.reconstructValue(disc.value, depth+1)
					if err != nil {
						return nil, err
					}
					outArr = append(outArr, elemVal)
					continue
				}
			}
			elemVal, err := st.reconstructValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			outArr = append(outArr, elemVal)
		}
		return outArr, nil
	default:
		return v, nil
	}
}

func verifyKeyBindingJWT(
	kbJWT string,
	cnfJWK map[string]any,
	expectedSDHash string,
	expectedAud string,
	expectedNonce string,
	now time.Time,
	maxSkew time.Duration,
	maxAge time.Duration,
) (aud string, nonce string, iat int64, err error) {
	parts := strings.Split(kbJWT, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", 0, ErrInvalidKeyBinding
	}
	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return "", "", 0, ErrInvalidKeyBinding
	}
	var hdr struct {
		Alg  string   `json:"alg"`
		Typ  string   `json:"typ"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || len(hdr.Crit) > 0 {
		return "", "", 0, ErrInvalidKeyBinding
	}
	typ := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	if typ != SDJWTKeyBindTyp {
		return "", "", 0, ErrInvalidKeyBinding
	}
	if hdr.Alg != "ES256" && hdr.Alg != "RS256" && hdr.Alg != "EdDSA" {
		return "", "", 0, ErrInvalidKeyBinding
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return "", "", 0, ErrInvalidKeyBinding
	}
	if err := verifyDPoPSignature(hdr.Alg, cnfJWK, []byte(parts[0]+"."+parts[1]), sigBytes); err != nil {
		return "", "", 0, ErrInvalidKeyBinding
	}

	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return "", "", 0, ErrInvalidKeyBinding
	}
	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	claims, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return "", "", 0, ErrInvalidKeyBinding
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", "", 0, ErrInvalidKeyBinding
	}

	sdHash, _ := claims["sd_hash"].(string)
	if len(sdHash) != len(expectedSDHash) || subtle.ConstantTimeCompare([]byte(sdHash), []byte(expectedSDHash)) != 1 {
		return "", "", 0, ErrInvalidKeyBinding
	}

	audList, okAud := parseJARStringOrArrayClaim(claims["aud"])
	if !okAud || len(audList) == 0 {
		return "", "", 0, ErrInvalidKeyBinding
	}
	if expectedAud != "" {
		matched := false
		for _, cand := range audList {
			if len(cand) == len(expectedAud) && subtle.ConstantTimeCompare([]byte(cand), []byte(expectedAud)) == 1 {
				matched = true
				aud = cand
				break
			}
		}
		if !matched {
			return "", "", 0, ErrInvalidKeyBinding
		}
	} else {
		aud = audList[0]
	}

	nonce, okNonce := claims["nonce"].(string)
	nonce = strings.TrimSpace(nonce)
	if !okNonce || nonce == "" {
		return "", "", 0, ErrInvalidKeyBinding
	}
	if expectedNonce != "" {
		if len(nonce) != len(expectedNonce) || subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
			return "", "", 0, ErrInvalidKeyBinding
		}
	}

	iatVal, okIat := jsonInt64(claims["iat"])
	if !okIat || iatVal <= 0 {
		return "", "", 0, ErrInvalidKeyBinding
	}
	iatTime := time.Unix(iatVal, 0).UTC()
	if iatTime.Sub(now) > maxSkew || now.Sub(iatTime) > maxAge+maxSkew {
		return "", "", 0, ErrInvalidKeyBinding
	}
	if rawExp, hasExp := claims["exp"]; hasExp && rawExp != nil {
		expVal, okExp := jsonInt64(rawExp)
		if !okExp || now.Unix() >= expVal+int64(maxSkew.Seconds()) {
			return "", "", 0, ErrInvalidKeyBinding
		}
	}

	return aud, nonce, iatVal, nil
}

func isAllowedSDJWTTyp(rawTyp string) bool {
	typ := strings.ToLower(strings.TrimSpace(rawTyp))
	typ = strings.TrimPrefix(typ, "application/")
	return typ == SDJWTTypDC || typ == SDJWTTypVC
}

func isValidSDJWTClaimName(name string) bool {
	if !isValidRARKey(name) {
		return false
	}
	return name != "_sd" && name != "..."
}

func sanitizeConfirmationPublicJWK(jwk map[string]any) (map[string]any, error) {
	if _, err := ComputeJWKThumbprintSHA256(jwk); err != nil {
		return nil, err
	}
	out := clonePublicJWK(jwk)
	if kid, ok := jwk["kid"].(string); ok && strings.TrimSpace(kid) != "" {
		out["kid"] = strings.TrimSpace(kid)
	}
	if alg, ok := jwk["alg"].(string); ok && strings.TrimSpace(alg) != "" {
		out["alg"] = strings.TrimSpace(alg)
	}
	return out, nil
}

func resolveAsymmetricSigningAlg(signer any, explicitAlg string) (string, error) {
	alg := strings.TrimSpace(explicitAlg)
	switch s := signer.(type) {
	case *ecdsa.PrivateKey:
		if s == nil || s.Curve != elliptic.P256() {
			return "", errors.New("auth: ECDSA signer must use P-256")
		}
		if alg != "" && alg != "ES256" {
			return "", errors.New("auth: mismatched alg for ECDSA P-256 key")
		}
		return "ES256", nil
	case *rsa.PrivateKey:
		if s == nil || s.N == nil || s.N.BitLen() < 2048 {
			return "", errors.New("auth: RSA signer must be >= 2048 bits")
		}
		if alg != "" && alg != "RS256" {
			return "", errors.New("auth: mismatched alg for RSA key")
		}
		return "RS256", nil
	case ed25519.PrivateKey:
		if len(s) != ed25519.PrivateKeySize {
			return "", errors.New("auth: invalid Ed25519 private key size")
		}
		if alg != "" && alg != "EdDSA" {
			return "", errors.New("auth: mismatched alg for Ed25519 key")
		}
		return "EdDSA", nil
	default:
		return "", errors.New("auth: unsupported asymmetric signer type")
	}
}

func signCompactAsymmetricJWS(header, payload map[string]any, alg string, signer any) (string, error) {
	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	payJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)

	var sigBytes []byte
	switch alg {
	case "ES256":
		priv, ok := signer.(*ecdsa.PrivateKey)
		if !ok || priv == nil || priv.Curve != elliptic.P256() {
			return "", ErrInvalidSDJWT
		}
		digest := sha256.Sum256([]byte(signingInput))
		rInt, sInt, err := ecdsa.Sign(rand.Reader, priv, digest[:])
		if err != nil {
			return "", err
		}
		sigBytes = make([]byte, 64)
		rInt.FillBytes(sigBytes[0:32])
		sInt.FillBytes(sigBytes[32:64])

	case "RS256":
		priv, ok := signer.(*rsa.PrivateKey)
		if !ok || priv == nil || priv.N == nil || priv.N.BitLen() < 2048 {
			return "", ErrInvalidSDJWT
		}
		digest := sha256.Sum256([]byte(signingInput))
		sigBytes, err = rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
		if err != nil {
			return "", err
		}

	case "EdDSA":
		priv, ok := signer.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return "", ErrInvalidSDJWT
		}
		sigBytes = ed25519.Sign(priv, []byte(signingInput))

	default:
		return "", ErrInvalidSDJWT
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sigBytes), nil
}

func publicJWKFromSignerOrVerifier(key any, kid string) (map[string]any, string, error) {
	var base map[string]any
	var alg string

	switch k := key.(type) {
	case *ecdsa.PublicKey:
		if k == nil || k.Curve != elliptic.P256() {
			return nil, "", ErrInvalidSDJWT
		}
		var xBuf, yBuf [32]byte
		k.X.FillBytes(xBuf[:])
		k.Y.FillBytes(yBuf[:])
		base = map[string]any{
			"kty": "EC",
			"crv": "P-256",
			"x":   base64.RawURLEncoding.EncodeToString(xBuf[:]),
			"y":   base64.RawURLEncoding.EncodeToString(yBuf[:]),
		}
		alg = "ES256"
	case *ecdsa.PrivateKey:
		if k == nil {
			return nil, "", ErrInvalidSDJWT
		}
		return publicJWKFromSignerOrVerifier(&k.PublicKey, kid)

	case *rsa.PublicKey:
		if k == nil || k.N == nil || k.N.BitLen() < 2048 || k.E < 65537 || k.E%2 == 0 {
			return nil, "", ErrInvalidSDJWT
		}
		base = map[string]any{
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
		}
		alg = "RS256"
	case *rsa.PrivateKey:
		if k == nil {
			return nil, "", ErrInvalidSDJWT
		}
		return publicJWKFromSignerOrVerifier(&k.PublicKey, kid)

	case ed25519.PublicKey:
		if len(k) != ed25519.PublicKeySize {
			return nil, "", ErrInvalidSDJWT
		}
		base = map[string]any{
			"kty": "OKP",
			"crv": "Ed25519",
			"x":   base64.RawURLEncoding.EncodeToString(k),
		}
		alg = "EdDSA"
	case ed25519.PrivateKey:
		if len(k) != ed25519.PrivateKeySize {
			return nil, "", ErrInvalidSDJWT
		}
		pub, _ := k.Public().(ed25519.PublicKey)
		return publicJWKFromSignerOrVerifier(pub, kid)

	default:
		return nil, "", ErrInvalidSDJWT
	}

	thumb, err := ComputeJWKThumbprintSHA256(base)
	if err != nil {
		return nil, "", err
	}
	effKID := strings.TrimSpace(kid)
	if effKID == "" {
		effKID = thumb
	}
	base["use"] = "sig"
	base["alg"] = alg
	base["kid"] = effKID
	return base, alg, nil
}

func verifyWithIssuerKeyMaterial(issuerKeys any, alg, kid string, signingInput, sigBytes []byte) bool {
	if issuerKeys == nil {
		return false
	}
	switch k := issuerKeys.(type) {
	case []map[string]any:
		return verifyClientJWKSSignature(k, alg, kid, signingInput, sigBytes)
	case map[string]any:
		return verifyClientJWKSSignature([]map[string]any{k}, alg, kid, signingInput, sigBytes)
	case JWKSet:
		return verifyClientJWKSSignature(k.Keys, alg, kid, signingInput, sigBytes)
	case *JWKSet:
		if k == nil {
			return false
		}
		return verifyClientJWKSSignature(k.Keys, alg, kid, signingInput, sigBytes)
	default:
		jwk, keyAlg, err := publicJWKFromSignerOrVerifier(k, "")
		if err != nil || keyAlg != alg {
			return false
		}
		return verifyDPoPSignature(alg, jwk, signingInput, sigBytes) == nil
	}
}

// ============================================================================
// OpenID4VCI Credential Issuance & Server JWKS (`/.well-known/jwks.json`)
// ============================================================================

// OpenID4VCIProofTypesMetadata advertises supported OpenID4VCI key proof algorithms.
type OpenID4VCIProofTypesMetadata struct {
	ProofSigningAlgValuesSupported []string `json:"proof_signing_alg_values_supported"`
}

// OpenID4VCICredentialConfiguration describes a supported Verifiable Credential type in OpenID4VCI metadata.
type OpenID4VCICredentialConfiguration struct {
	Format                               string                                  `json:"format"`
	VCT                                  string                                  `json:"vct"`
	Scope                                string                                  `json:"scope,omitempty"`
	CryptographicBindingMethodsSupported []string                                `json:"cryptographic_binding_methods_supported,omitempty"`
	CredentialSigningAlgValuesSupported  []string                                `json:"credential_signing_alg_values_supported,omitempty"`
	ProofTypesSupported                  map[string]OpenID4VCIProofTypesMetadata `json:"proof_types_supported,omitempty"`
}

// OpenID4VCIIssuerMetadata represents the `/.well-known/openid-credential-issuer` metadata document.
type OpenID4VCIIssuerMetadata struct {
	CredentialIssuer                  string                                       `json:"credential_issuer"`
	AuthorizationServers              []string                                     `json:"authorization_servers"`
	CredentialEndpoint                string                                       `json:"credential_endpoint"`
	NonceEndpoint                     string                                       `json:"nonce_endpoint"`
	CredentialConfigurationsSupported map[string]OpenID4VCICredentialConfiguration `json:"credential_configurations_supported"`
}

// CredentialProof represents the `proof` object in an OpenID4VCI `POST /oauth/credential` request.
type CredentialProof struct {
	ProofType string `json:"proof_type"`
	JWT       string `json:"jwt"`
}

// CredentialRequest represents an OpenID4VCI `POST /oauth/credential` JSON request body.
type CredentialRequest struct {
	Format                    string           `json:"format,omitempty"`
	VCT                       string           `json:"vct,omitempty"`
	CredentialConfigurationID string           `json:"credential_configuration_id,omitempty"`
	Proof                     *CredentialProof `json:"proof,omitempty"`
}

// CredentialResponse represents an OpenID4VCI `POST /oauth/credential` JSON issuance response.
type CredentialResponse struct {
	Format          string `json:"format"`
	Credential      string `json:"credential"`
	CNonce          string `json:"c_nonce,omitempty"`
	CNonceExpiresIn int64  `json:"c_nonce_expires_in,omitempty"`
}

// String redacts Credential and CNonce when logging CredentialResponse.
func (r CredentialResponse) String() string {
	return fmt.Sprintf("CredentialResponse{Format:%q, Credential:\"[REDACTED]\"}", r.Format)
}

// GoString redacts Credential and CNonce when formatting with %#v.
func (r CredentialResponse) GoString() string {
	return r.String()
}

// CredentialClaimsContext supplies verified caller context to a custom CredentialClaimsResolver.
type CredentialClaimsContext struct {
	Principal                 *Principal
	TokenClaims               *AccessTokenClaims
	CredentialConfigurationID string
	VCT                       string
	AuthorizationDetail       *AuthorizationDetail
}

// ResolvedCredentialClaims holds the claims and issuance parameters returned by CredentialClaimsResolver.
type ResolvedCredentialClaims struct {
	VCT                   string
	AlwaysDisclosedClaims map[string]any
	SelectiveClaims       map[string]any
	DecoyCount            int
	TTL                   time.Duration
}

// CredentialClaimsResolver resolves selective and plain claims for OpenID4VCI `dc+sd-jwt` issuance.
type CredentialClaimsResolver func(ctx context.Context, req CredentialClaimsContext) (*ResolvedCredentialClaims, error)

// JWKS builds the server's public JSON Web Key Set (`use: "enc"` request-object encryption keys +
// `use: "sig"` OpenID4VCI credential signing public key) published at `GET /.well-known/jwks.json`.
func (s *OAuth2Server) JWKS() JWKSet {
	var keys []map[string]any
	for _, encKey := range s.cfg.RequestObjectEncryptionKeys {
		if pubJWK, err := encKey.PublicJWK(); err == nil {
			keys = append(keys, pubJWK)
		}
	}
	if len(s.credentialPubJWK) > 0 {
		keys = append(keys, maps.Clone(s.credentialPubJWK))
	}
	if keys == nil {
		keys = []map[string]any{}
	}
	return JWKSet{Keys: keys}
}

// CredentialIssuerPublicJWK returns a copy of the server's public JWK used to sign OpenID4VCI `dc+sd-jwt` credentials.
func (s *OAuth2Server) CredentialIssuerPublicJWK() map[string]any {
	if len(s.credentialPubJWK) == 0 {
		return nil
	}
	return maps.Clone(s.credentialPubJWK)
}

// JWKSHandler serves `GET /.well-known/jwks.json`.
func (s *OAuth2Server) JWKSHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(s.JWKS())
	})
}

// CredentialIssuerMetadata returns the OpenID4VCI Credential Issuer discovery metadata.
func (s *OAuth2Server) CredentialIssuerMetadata() OpenID4VCIIssuerMetadata {
	base := strings.TrimRight(s.cfg.Issuer, "/")
	configs := make(map[string]OpenID4VCICredentialConfiguration)
	if len(s.cfg.CredentialConfigurations) > 0 {
		for k, v := range s.cfg.CredentialConfigurations {
			cp := v
			if cp.Format == "" {
				cp.Format = SDJWTTypDC
			}
			cp.CryptographicBindingMethodsSupported = slices.Clone(v.CryptographicBindingMethodsSupported)
			cp.CredentialSigningAlgValuesSupported = slices.Clone(v.CredentialSigningAlgValuesSupported)
			if len(v.ProofTypesSupported) > 0 {
				cp.ProofTypesSupported = maps.Clone(v.ProofTypesSupported)
			}
			configs[k] = cp
		}
	} else {
		configs["IdentityCredential"] = OpenID4VCICredentialConfiguration{
			Format:                               SDJWTTypDC,
			VCT:                                  defaultCredentialVCT,
			Scope:                                "openid",
			CryptographicBindingMethodsSupported: []string{"jwk"},
			CredentialSigningAlgValuesSupported:  []string{"ES256", "RS256", "EdDSA"},
			ProofTypesSupported: map[string]OpenID4VCIProofTypesMetadata{
				"jwt": {
					ProofSigningAlgValuesSupported: []string{"ES256", "RS256", "EdDSA"},
				},
			},
		}
	}

	return OpenID4VCIIssuerMetadata{
		CredentialIssuer:                  s.cfg.Issuer,
		AuthorizationServers:              []string{s.cfg.Issuer},
		CredentialEndpoint:                base + "/oauth/credential",
		NonceEndpoint:                     base + "/oauth/nonce",
		CredentialConfigurationsSupported: configs,
	}
}

// CredentialIssuerMetadataHandler serves `GET /.well-known/openid-credential-issuer`.
func (s *OAuth2Server) CredentialIssuerMetadataHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeOAuthJSON(w, http.StatusOK, s.CredentialIssuerMetadata())
	})
}

// IssueCredentialNonce generates and stores a fresh single-use OpenID4VCI `c_nonce`.
func (s *OAuth2Server) IssueCredentialNonce() (string, int64, error) {
	raw, err := randomBase64URL(24)
	if err != nil {
		return "", 0, err
	}
	nonce := "cn_" + raw
	nonceHash := sha256Hex("openid4vci-cnonce:" + nonce)
	now := s.now()
	ttl := s.cfg.CredentialNonceTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	exp := now.Add(ttl)

	s.mu.Lock()
	s.evictCredentialNoncesLocked(now)
	s.cNonces[nonceHash] = exp
	s.cNonceOrder = append(s.cNonceOrder, nonceHash)
	s.mu.Unlock()

	return nonce, int64(ttl.Seconds()), nil
}

// ConsumeCredentialNonce atomically validates and burns a single-use `c_nonce`.
func (s *OAuth2Server) ConsumeCredentialNonce(nonce string) bool {
	trimmed := strings.TrimSpace(nonce)
	if trimmed == "" || len(trimmed) > 256 {
		return false
	}
	nonceHash := sha256Hex("openid4vci-cnonce:" + trimmed)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	exp, exists := s.cNonces[nonceHash]
	if !exists {
		return false
	}
	delete(s.cNonces, nonceHash)
	return now.Before(exp)
}

func (s *OAuth2Server) evictCredentialNoncesLocked(now time.Time) {
	const maxCNonces = 16384
	if len(s.cNonces) < maxCNonces {
		return
	}
	compacted := s.cNonceOrder[:0]
	for _, h := range s.cNonceOrder {
		exp, ok := s.cNonces[h]
		if !ok {
			continue
		}
		if !now.Before(exp) {
			delete(s.cNonces, h)
			continue
		}
		compacted = append(compacted, h)
	}
	s.cNonceOrder = compacted

	for len(s.cNonces) >= maxCNonces && len(s.cNonceOrder) > 0 {
		oldest := s.cNonceOrder[0]
		s.cNonceOrder = s.cNonceOrder[1:]
		delete(s.cNonces, oldest)
	}
}

// CredentialNonceHandler serves OpenID4VCI `POST /oauth/nonce` (`Cache-Control: no-store`).
func (s *OAuth2Server) CredentialNonceHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		nonce, expiresIn, err := s.IssueCredentialNonce()
		if err != nil {
			writeOAuthJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"c_nonce":            nonce,
			"c_nonce_expires_in": expiresIn,
		})
	})
}

// VerifyOpenID4VCIProofJWT verifies an OpenID4VCI key proof JWT (`typ: "openid4vci-proof+jwt"`),
// validating the embedded holder public JWK, signature, `aud == server.Issuer`, `iat` freshness,
// and single-use `c_nonce` consumption.
func (s *OAuth2Server) VerifyOpenID4VCIProofJWT(rawProofJWT string, expectedClientID string) (map[string]any, error) {
	trimmed := strings.TrimSpace(rawProofJWT)
	if trimmed == "" || len(trimmed) > 16384 || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, ErrInvalidCredentialProof
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidCredentialProof
	}

	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidCredentialProof
	}
	var hdr struct {
		Typ  string         `json:"typ"`
		Alg  string         `json:"alg"`
		JWK  map[string]any `json:"jwk"`
		Crit []string       `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || len(hdr.Crit) > 0 {
		return nil, ErrInvalidCredentialProof
	}
	typ := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
	if typ != OpenID4VCIProofTyp {
		return nil, ErrInvalidCredentialProof
	}
	if hdr.Alg != "ES256" && hdr.Alg != "RS256" && hdr.Alg != "EdDSA" {
		return nil, ErrInvalidCredentialProof
	}
	holderJWK, err := sanitizeConfirmationPublicJWK(hdr.JWK)
	if err != nil {
		return nil, ErrInvalidCredentialProof
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidCredentialProof
	}
	if err := verifyDPoPSignature(hdr.Alg, holderJWK, []byte(parts[0]+"."+parts[1]), sigBytes); err != nil {
		return nil, ErrInvalidCredentialProof
	}

	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidCredentialProof
	}
	dec := json.NewDecoder(bytes.NewReader(payloadBytes))
	dec.UseNumber()
	claims, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return nil, ErrInvalidCredentialProof
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidCredentialProof
	}

	audList, okAud := parseJARStringOrArrayClaim(claims["aud"])
	if !okAud || len(audList) == 0 {
		return nil, ErrInvalidCredentialProof
	}
	audMatched := false
	for _, cand := range audList {
		if len(cand) == len(s.cfg.Issuer) && subtle.ConstantTimeCompare([]byte(cand), []byte(s.cfg.Issuer)) == 1 {
			audMatched = true
			break
		}
	}
	if !audMatched {
		return nil, ErrInvalidCredentialProof
	}

	if rawIss, hasIss := claims["iss"]; hasIss && rawIss != nil {
		issStr, ok := rawIss.(string)
		issStr = strings.TrimSpace(issStr)
		if !ok || issStr == "" {
			return nil, ErrInvalidCredentialProof
		}
		if wantCID := strings.TrimSpace(expectedClientID); wantCID != "" &&
			subtle.ConstantTimeCompare([]byte(issStr), []byte(wantCID)) != 1 {
			return nil, ErrInvalidCredentialProof
		}
	}

	now := s.now()
	maxSkew := s.cfg.DPoPMaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	iatVal, okIat := jsonInt64(claims["iat"])
	if !okIat || iatVal <= 0 {
		return nil, ErrInvalidCredentialProof
	}
	iatTime := time.Unix(iatVal, 0).UTC()
	if iatTime.Sub(now) > maxSkew || now.Sub(iatTime) > 5*time.Minute+maxSkew {
		return nil, ErrInvalidCredentialProof
	}

	cNonce, _ := claims["nonce"].(string)
	if !s.ConsumeCredentialNonce(cNonce) {
		return nil, ErrInvalidCredentialNonce
	}

	return holderJWK, nil
}

// CredentialHandler serves OpenID4VCI `POST /oauth/credential`, validating `Bearer` or `DPoP`-bound
// access tokens (plus optional `openid_credential` RAR details), verifying the holder's `openid4vci-proof+jwt`
// key proof and single-use `c_nonce`, and issuing a holder-bound `dc+sd-jwt` verifiable credential.
func (s *OAuth2Server) CredentialHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		ctx, tokenClaims, ok := s.authenticateResourceRequestForRAR(w, r)
		if !ok {
			return
		}
		principal, _ := PrincipalFromContext(ctx)

		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil || len(bytes.TrimSpace(rawBody)) == 0 {
			writeOpenID4VCIError(s, w, ErrInvalidCredentialRequest)
			return
		}
		var req CredentialRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeOpenID4VCIError(s, w, ErrInvalidCredentialRequest)
			return
		}

		resp, err := s.IssueVerifiableCredential(ctx, principal, tokenClaims, req)
		if err != nil {
			writeOpenID4VCIError(s, w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, resp)
	})
}

// IssueVerifiableCredential validates req against OpenID4VCI metadata, RAR `openid_credential` constraints,
// and proof-of-possession `c_nonce`, then signs and returns a holder-bound `dc+sd-jwt` credential.
func (s *OAuth2Server) IssueVerifiableCredential(
	ctx context.Context,
	principal *Principal,
	tokenClaims *AccessTokenClaims,
	req CredentialRequest,
) (*CredentialResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tokenClaims == nil {
		return nil, ErrInvalidToken
	}

	meta := s.CredentialIssuerMetadata()
	configID := strings.TrimSpace(req.CredentialConfigurationID)
	reqFormat := strings.TrimSpace(req.Format)
	reqVCT := strings.TrimSpace(req.VCT)

	var matchedCfg OpenID4VCICredentialConfiguration
	var foundCfg bool
	if configID != "" {
		cfg, exists := meta.CredentialConfigurationsSupported[configID]
		if !exists {
			return nil, ErrInvalidCredentialRequest
		}
		matchedCfg = cfg
		foundCfg = true
	} else {
		for id, cfg := range meta.CredentialConfigurationsSupported {
			if (reqVCT == "" || cfg.VCT == reqVCT) && (reqFormat == "" || cfg.Format == reqFormat) {
				configID = id
				matchedCfg = cfg
				foundCfg = true
				break
			}
		}
	}
	if !foundCfg {
		return nil, ErrInvalidCredentialRequest
	}
	if reqFormat != "" && reqFormat != SDJWTTypDC && reqFormat != SDJWTTypVC {
		return nil, ErrInvalidCredentialRequest
	}
	effectiveVCT := reqVCT
	if effectiveVCT == "" {
		effectiveVCT = matchedCfg.VCT
	}
	if matchedCfg.VCT != "" && effectiveVCT != matchedCfg.VCT {
		return nil, ErrInvalidCredentialRequest
	}

	// Enforce optional RFC 9396 `openid_credential` Rich Authorization Request detail if present on token (or required by server).
	var matchedRAR *AuthorizationDetail
	for _, d := range tokenClaims.AuthorizationDetails {
		if d.Type != "openid_credential" {
			continue
		}
		if allowedCfgID, ok := d.Fields["credential_configuration_id"].(string); ok && allowedCfgID != "" && allowedCfgID != configID {
			continue
		}
		if allowedVCT, ok := d.Fields["vct"].(string); ok && allowedVCT != "" && allowedVCT != effectiveVCT {
			continue
		}
		cp := d.Clone()
		matchedRAR = &cp
		break
	}
	if s.cfg.RequireCredentialRAR && matchedRAR == nil {
		return nil, ErrInsufficientScope
	}
	// If the token carried `openid_credential` RAR details, at least one must match the requested credential!
	hasAnyCredRAR := false
	for _, d := range tokenClaims.AuthorizationDetails {
		if d.Type == "openid_credential" {
			hasAnyCredRAR = true
			break
		}
	}
	if hasAnyCredRAR && matchedRAR == nil {
		return nil, ErrInsufficientScope
	}

	if req.Proof == nil || strings.ToLower(strings.TrimSpace(req.Proof.ProofType)) != "jwt" || strings.TrimSpace(req.Proof.JWT) == "" {
		return nil, ErrInvalidCredentialProof
	}

	holderJWK, err := s.VerifyOpenID4VCIProofJWT(req.Proof.JWT, tokenClaims.ClientID)
	if err != nil {
		return nil, err
	}

	resolved, err := s.resolveCredentialClaims(ctx, CredentialClaimsContext{
		Principal:                 principal,
		TokenClaims:               tokenClaims,
		CredentialConfigurationID: configID,
		VCT:                       effectiveVCT,
		AuthorizationDetail:       matchedRAR,
	})
	if err != nil {
		return nil, err
	}

	now := s.now()
	ttl := resolved.TTL
	if ttl <= 0 {
		ttl = s.cfg.CredentialTTL
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}

	vctOut := strings.TrimSpace(resolved.VCT)
	if vctOut == "" {
		vctOut = effectiveVCT
	}
	credKID, _ := s.credentialPubJWK["kid"].(string)

	sdjwt, err := IssueSDJWT(s.credentialSigner, SDJWTIssueOptions{
		Issuer:                   s.cfg.Issuer,
		Subject:                  tokenClaims.Subject,
		VerifiableCredentialType: vctOut,
		IssuedAt:                 now,
		ExpiresAt:                now.Add(ttl),
		KID:                      credKID,
		Typ:                      SDJWTTypDC,
		Alg:                      s.credentialAlg,
		AlwaysDisclosedClaims:    resolved.AlwaysDisclosedClaims,
		SelectiveClaims:          resolved.SelectiveClaims,
		DecoyCount:               resolved.DecoyCount,
		HolderPublicJWK:          holderJWK,
	})
	if err != nil {
		return nil, err
	}

	nextNonce, nextExp, _ := s.IssueCredentialNonce()
	return &CredentialResponse{
		Format:          SDJWTTypDC,
		Credential:      sdjwt,
		CNonce:          nextNonce,
		CNonceExpiresIn: nextExp,
	}, nil
}

func (s *OAuth2Server) resolveCredentialClaims(ctx context.Context, reqCtx CredentialClaimsContext) (*ResolvedCredentialClaims, error) {
	if s.cfg.CredentialClaimsResolver != nil {
		res, err := s.cfg.CredentialClaimsResolver(ctx, reqCtx)
		if err != nil {
			return nil, err
		}
		if res != nil {
			return res, nil
		}
	}

	always := make(map[string]any)
	selective := make(map[string]any)

	if reqCtx.TokenClaims != nil && reqCtx.TokenClaims.TenantID != "" {
		always["tenant_id"] = reqCtx.TokenClaims.TenantID
	}

	if reqCtx.Principal != nil {
		if reqCtx.Principal.Email != "" {
			selective["email"] = reqCtx.Principal.Email
			selective["email_verified"] = true
		}
		if reqCtx.Principal.Username != "" {
			selective["preferred_username"] = reqCtx.Principal.Username
		}
		if reqCtx.Principal.DisplayName != "" {
			selective["name"] = reqCtx.Principal.DisplayName
		}
	}
	if s.cfg.Store != nil && reqCtx.TokenClaims != nil && reqCtx.TokenClaims.AccountID != "" {
		if acct, err := s.cfg.Store.GetAccountByID(ctx, reqCtx.TokenClaims.AccountID); err == nil && acct != nil {
			if acct.Email != "" {
				selective["email"] = acct.Email
				selective["email_verified"] = acct.EmailVerified || !acct.EmailVerifiedAt.IsZero()
			}
			if acct.Username != "" {
				selective["preferred_username"] = acct.Username
			}
			if acct.DisplayName != "" {
				selective["name"] = acct.DisplayName
			}
			if len(acct.Roles) > 0 {
				selective["roles"] = slices.Clone(acct.Roles)
			}
		}
	}

	return &ResolvedCredentialClaims{
		VCT:                   reqCtx.VCT,
		AlwaysDisclosedClaims: always,
		SelectiveClaims:       selective,
		DecoyCount:            2,
	}, nil
}

func writeOpenID4VCIError(s *OAuth2Server, w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	code := "invalid_credential_request"
	body := map[string]any{
		"error":             code,
		"error_description": err.Error(),
	}
	switch {
	case errors.Is(err, ErrInvalidCredentialNonce):
		body["error"] = "invalid_nonce"
		if freshNonce, expIn, nErr := s.IssueCredentialNonce(); nErr == nil {
			body["c_nonce"] = freshNonce
			body["c_nonce_expires_in"] = expIn
		}
	case errors.Is(err, ErrInvalidCredentialProof):
		body["error"] = "invalid_proof"
		if freshNonce, expIn, nErr := s.IssueCredentialNonce(); nErr == nil {
			body["c_nonce"] = freshNonce
			body["c_nonce_expires_in"] = expIn
		}
	case errors.Is(err, ErrInsufficientScope):
		status = http.StatusForbidden
		body["error"] = "insufficient_scope"
	case errors.Is(err, ErrInvalidToken), errors.Is(err, ErrUnauthenticated):
		status = http.StatusUnauthorized
		body["error"] = "invalid_token"
	}
	writeOAuthJSON(w, status, body)
}
