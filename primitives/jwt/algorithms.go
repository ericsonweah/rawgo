package jwt

import (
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
	"encoding/asn1"
	"fmt"
	"hash"
	"math/big"
	"strings"
)

// Algorithm identifies a JWS cryptographic signature or MAC algorithm (RFC 7518,
// RFC 8037, and RFC 9864).
type Algorithm string

const (
	// HMAC with SHA-2 family (RFC 7518 Section 3.2).
	HS256 Algorithm = "HS256"
	HS384 Algorithm = "HS384"
	HS512 Algorithm = "HS512"

	// RSASSA-PKCS1-v1_5 with SHA-2 family (RFC 7518 Section 3.3).
	RS256 Algorithm = "RS256"
	RS384 Algorithm = "RS384"
	RS512 Algorithm = "RS512"

	// RSASSA-PSS with SHA-2 family and MGF1 (RFC 7518 Section 3.5).
	PS256 Algorithm = "PS256"
	PS384 Algorithm = "PS384"
	PS512 Algorithm = "PS512"

	// ECDSA with NIST P-256 / P-384 / P-521 and SHA-2 family (RFC 7518 Section 3.4).
	ES256 Algorithm = "ES256"
	ES384 Algorithm = "ES384"
	ES512 Algorithm = "ES512"

	// Edwards-curve Digital Signature Algorithm over Ed25519.
	// Ed25519 is the RFC 9864 fully-specified algorithm identifier; EdDSA is
	// the RFC 8037 polymorphic algorithm identifier.
	Ed25519 Algorithm = "Ed25519"
	EdDSA   Algorithm = "EdDSA"
)

// AllAlgorithms returns a copy of all supported JWS signature/MAC algorithms.
func AllAlgorithms() []Algorithm {
	return []Algorithm{
		HS256, HS384, HS512,
		RS256, RS384, RS512,
		PS256, PS384, PS512,
		ES256, ES384, ES512,
		Ed25519, EdDSA,
	}
}

// AsymmetricAlgorithms returns all supported public-key signature algorithms.
func AsymmetricAlgorithms() []Algorithm {
	return []Algorithm{
		RS256, RS384, RS512,
		PS256, PS384, PS512,
		ES256, ES384, ES512,
		Ed25519, EdDSA,
	}
}

// Valid reports whether a is a supported non-"none" JWS algorithm.
func (a Algorithm) Valid() bool {
	switch a {
	case HS256, HS384, HS512,
		RS256, RS384, RS512,
		PS256, PS384, PS512,
		ES256, ES384, ES512,
		Ed25519, EdDSA:
		return true
	default:
		return false
	}
}

// IsNone reports whether the algorithm string represents the disallowed "none"
// algorithm in any ASCII letter case.
func (a Algorithm) IsNone() bool {
	return strings.EqualFold(strings.TrimSpace(string(a)), "none")
}

// IsSymmetric reports whether a is a symmetric MAC algorithm (HS256/HS384/HS512).
func (a Algorithm) IsSymmetric() bool {
	switch a {
	case HS256, HS384, HS512:
		return true
	default:
		return false
	}
}

// IsAsymmetric reports whether a uses public-key cryptography.
func (a Algorithm) IsAsymmetric() bool {
	return a.Valid() && !a.IsSymmetric()
}

// Family returns the cryptographic family of the algorithm ("HMAC", "RSA-PKCS1v15",
// "RSA-PSS", "ECDSA", "Ed25519", or "").
func (a Algorithm) Family() string {
	switch a {
	case HS256, HS384, HS512:
		return "HMAC"
	case RS256, RS384, RS512:
		return "RSA-PKCS1v15"
	case PS256, PS384, PS512:
		return "RSA-PSS"
	case ES256, ES384, ES512:
		return "ECDSA"
	case Ed25519, EdDSA:
		return "Ed25519"
	default:
		return ""
	}
}

// MinHMACKeyBytes returns the RFC 7518 Section 3.2 minimum secret key size in
// bytes for an HMAC algorithm (equal to the hash output length), or 0 for
// non-HMAC algorithms.
func (a Algorithm) MinHMACKeyBytes() int {
	switch a {
	case HS256:
		return 32
	case HS384:
		return 48
	case HS512:
		return 64
	default:
		return 0
	}
}

// MinRSAModulusBits returns the RFC 7518 Section 3.3/3.5 minimum RSA modulus
// size in bits (2048).
func (a Algorithm) MinRSAModulusBits() int {
	switch a {
	case RS256, RS384, RS512, PS256, PS384, PS512:
		return 2048
	default:
		return 0
	}
}

// ECDSACoordinateBytes returns the fixed big-endian byte width of each ECDSA
// coordinate R and S under RFC 7518 Section 3.4 (32 for P-256, 48 for P-384,
// 66 for P-521).
func (a Algorithm) ECDSACoordinateBytes() int {
	switch a {
	case ES256:
		return 32
	case ES384:
		return 48
	case ES512:
		return 66
	default:
		return 0
	}
}

// ECDSASignatureBytes returns the fixed raw JWS signature length (R || S) for
// an ECDSA algorithm (64 for ES256, 96 for ES384, 132 for ES512).
func (a Algorithm) ECDSASignatureBytes() int {
	return a.ECDSACoordinateBytes() * 2
}

// EllipticCurve returns the required NIST curve for an ECDSA algorithm, or nil.
func (a Algorithm) EllipticCurve() elliptic.Curve {
	switch a {
	case ES256:
		return elliptic.P256()
	case ES384:
		return elliptic.P384()
	case ES512:
		return elliptic.P521()
	default:
		return nil
	}
}

// HashFunc returns the underlying crypto.Hash used by the algorithm, or 0 for
// pure Ed25519/EdDSA.
func (a Algorithm) HashFunc() crypto.Hash {
	switch a {
	case HS256, RS256, PS256, ES256:
		return crypto.SHA256
	case HS384, RS384, PS384, ES384:
		return crypto.SHA384
	case HS512, RS512, PS512, ES512:
		return crypto.SHA512
	default:
		return 0
	}
}

func computeDigest(h crypto.Hash, signingInput []byte) ([]byte, func() hash.Hash, error) {
	switch h {
	case crypto.SHA256:
		sum := sha256.Sum256(signingInput)
		return sum[:], sha256.New, nil
	case crypto.SHA384:
		sum := sha512.Sum384(signingInput)
		return sum[:], sha512.New384, nil
	case crypto.SHA512:
		sum := sha512.Sum512(signingInput)
		return sum[:], sha512.New, nil
	default:
		return nil, nil, ErrUnsupportedAlgorithm
	}
}

type ecdsaDERSignature struct {
	R, S *big.Int
}

func validateRSAPublicKey(pub *rsa.PublicKey) error {
	if pub == nil || pub.N == nil {
		return wrapError(ErrInvalidKey, "RSA public key is nil")
	}
	if pub.N.BitLen() < 2048 {
		return wrapError(ErrWeakKey, fmt.Sprintf("RSA modulus is %d bits; minimum is 2048 bits", pub.N.BitLen()))
	}
	if pub.E < 3 || pub.E%2 == 0 {
		return wrapError(ErrInvalidKey, "RSA public exponent must be an odd integer >= 3")
	}
	return nil
}

func validateECDSAPublicKey(pub *ecdsa.PublicKey, expectedCurve elliptic.Curve) error {
	if pub == nil || pub.Curve == nil || pub.X == nil || pub.Y == nil {
		return wrapError(ErrInvalidKey, "ECDSA public key is nil or incomplete")
	}
	if expectedCurve != nil && pub.Curve != expectedCurve {
		return wrapError(ErrInvalidKey, fmt.Sprintf("ECDSA curve mismatch: got %s, want %s", pub.Curve.Params().Name, expectedCurve.Params().Name))
	}
	if pub.X.Sign() <= 0 || pub.Y.Sign() <= 0 {
		return wrapError(ErrInvalidKey, "ECDSA public key coordinates must be positive")
	}
	params := pub.Curve.Params()
	if pub.X.Cmp(params.P) >= 0 || pub.Y.Cmp(params.P) >= 0 {
		return wrapError(ErrInvalidKey, "ECDSA public key coordinates exceed field prime")
	}
	if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
		return wrapError(ErrInvalidKey, "ECDSA public key point is not on curve")
	}
	return nil
}

// signInput computes the JWS signature or MAC over signingInput ("header.payload")
// using key and headerAlg.
func signInput(headerAlg Algorithm, signingInput []byte, key *Key) ([]byte, error) {
	if headerAlg.IsNone() {
		return nil, ErrNoneAlgorithmDisallowed
	}
	if !headerAlg.Valid() {
		return nil, wrapError(ErrUnsupportedAlgorithm, string(headerAlg))
	}
	if key == nil {
		return nil, wrapError(ErrInvalidKey, "key is nil")
	}
	if err := key.validateForOperation(headerAlg, true, false); err != nil {
		return nil, err
	}

	switch headerAlg {
	case HS256, HS384, HS512:
		_, newHash, err := computeDigest(headerAlg.HashFunc(), nil)
		if err != nil {
			return nil, err
		}
		mac := hmac.New(newHash, key.secret)
		_, _ = mac.Write(signingInput)
		return mac.Sum(nil), nil

	case RS256, RS384, RS512:
		h := headerAlg.HashFunc()
		digest, _, err := computeDigest(h, signingInput)
		if err != nil {
			return nil, err
		}
		if key.rsaPriv != nil {
			return rsa.SignPKCS1v15(rand.Reader, key.rsaPriv, h, digest)
		}
		if key.signer != nil {
			return key.signer.Sign(rand.Reader, digest, h)
		}
		return nil, wrapError(ErrInvalidKey, "missing RSA private key or crypto.Signer for signing")

	case PS256, PS384, PS512:
		h := headerAlg.HashFunc()
		digest, _, err := computeDigest(h, signingInput)
		if err != nil {
			return nil, err
		}
		pssOpts := &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthEqualsHash,
			Hash:       h,
		}
		if key.rsaPriv != nil {
			return rsa.SignPSS(rand.Reader, key.rsaPriv, h, digest, pssOpts)
		}
		if key.signer != nil {
			return key.signer.Sign(rand.Reader, digest, pssOpts)
		}
		return nil, wrapError(ErrInvalidKey, "missing RSA-PSS private key or crypto.Signer for signing")

	case ES256, ES384, ES512:
		h := headerAlg.HashFunc()
		digest, _, err := computeDigest(h, signingInput)
		if err != nil {
			return nil, err
		}
		coordLen := headerAlg.ECDSACoordinateBytes()
		if key.ecdsaPriv != nil {
			r, s, err := ecdsa.Sign(rand.Reader, key.ecdsaPriv, digest)
			if err != nil {
				return nil, err
			}
			out := make([]byte, coordLen*2)
			r.FillBytes(out[:coordLen])
			s.FillBytes(out[coordLen:])
			return out, nil
		}
		if key.signer != nil {
			derSig, err := key.signer.Sign(rand.Reader, digest, h)
			if err != nil {
				return nil, err
			}
			var parsed ecdsaDERSignature
			rest, err := asn1.Unmarshal(derSig, &parsed)
			if err != nil || len(rest) != 0 || parsed.R == nil || parsed.S == nil || parsed.R.Sign() <= 0 || parsed.S.Sign() <= 0 {
				return nil, wrapError(ErrInvalidSignature, "crypto.Signer returned invalid ASN.1 ECDSA signature")
			}
			rBytes := parsed.R.Bytes()
			sBytes := parsed.S.Bytes()
			if len(rBytes) > coordLen || len(sBytes) > coordLen {
				return nil, wrapError(ErrInvalidSignature, "crypto.Signer ECDSA coordinate exceeds curve byte width")
			}
			out := make([]byte, coordLen*2)
			parsed.R.FillBytes(out[:coordLen])
			parsed.S.FillBytes(out[coordLen:])
			return out, nil
		}
		return nil, wrapError(ErrInvalidKey, "missing ECDSA private key or crypto.Signer for signing")

	case Ed25519, EdDSA:
		if len(key.edPriv) == ed25519.PrivateKeySize {
			return ed25519.Sign(key.edPriv, signingInput), nil
		}
		if key.signer != nil {
			return key.signer.Sign(rand.Reader, signingInput, crypto.Hash(0))
		}
		return nil, wrapError(ErrInvalidKey, "missing Ed25519 private key or crypto.Signer for signing")

	default:
		return nil, wrapError(ErrUnsupportedAlgorithm, string(headerAlg))
	}
}

// verifyInput verifies sig against signingInput ("header.payload") using key
// and headerAlg.
func verifyInput(headerAlg Algorithm, signingInput, sig []byte, key *Key, allowEdDSAAlias bool) error {
	if headerAlg.IsNone() {
		return ErrNoneAlgorithmDisallowed
	}
	if !headerAlg.Valid() {
		return wrapError(ErrUnsupportedAlgorithm, string(headerAlg))
	}
	if key == nil {
		return wrapError(ErrInvalidKey, "key is nil")
	}
	if err := key.validateForOperation(headerAlg, false, allowEdDSAAlias); err != nil {
		return err
	}

	switch headerAlg {
	case HS256, HS384, HS512:
		expectedLen := headerAlg.MinHMACKeyBytes()
		if len(sig) != expectedLen {
			return ErrInvalidSignature
		}
		_, newHash, err := computeDigest(headerAlg.HashFunc(), nil)
		if err != nil {
			return err
		}
		mac := hmac.New(newHash, key.secret)
		_, _ = mac.Write(signingInput)
		var sumBuf [64]byte
		expected := mac.Sum(sumBuf[:0])
		if subtle.ConstantTimeCompare(sig, expected) != 1 {
			return ErrInvalidSignature
		}
		return nil

	case RS256, RS384, RS512:
		h := headerAlg.HashFunc()
		digest, _, err := computeDigest(h, signingInput)
		if err != nil {
			return err
		}
		if err := rsa.VerifyPKCS1v15(key.rsaPub, h, digest, sig); err != nil {
			return ErrInvalidSignature
		}
		return nil

	case PS256, PS384, PS512:
		h := headerAlg.HashFunc()
		digest, _, err := computeDigest(h, signingInput)
		if err != nil {
			return err
		}
		pssOpts := &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthEqualsHash,
			Hash:       h,
		}
		if err := rsa.VerifyPSS(key.rsaPub, h, digest, sig, pssOpts); err != nil {
			return ErrInvalidSignature
		}
		return nil

	case ES256, ES384, ES512:
		coordLen := headerAlg.ECDSACoordinateBytes()
		if len(sig) != coordLen*2 {
			return ErrInvalidSignature
		}
		r := new(big.Int).SetBytes(sig[:coordLen])
		s := new(big.Int).SetBytes(sig[coordLen:])
		n := key.ecdsaPub.Curve.Params().N
		if r.Sign() <= 0 || s.Sign() <= 0 || r.Cmp(n) >= 0 || s.Cmp(n) >= 0 {
			return ErrInvalidSignature
		}
		h := headerAlg.HashFunc()
		digest, _, err := computeDigest(h, signingInput)
		if err != nil {
			return err
		}
		if !ecdsa.Verify(key.ecdsaPub, digest, r, s) {
			return ErrInvalidSignature
		}
		return nil

	case Ed25519, EdDSA:
		if len(sig) != ed25519.SignatureSize {
			return ErrInvalidSignature
		}
		if !ed25519.Verify(key.edPub, signingInput, sig) {
			return ErrInvalidSignature
		}
		return nil

	default:
		return wrapError(ErrUnsupportedAlgorithm, string(headerAlg))
	}
}
