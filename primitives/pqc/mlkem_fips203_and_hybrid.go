package pqc

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
)

// ============================================================================
// NIST FIPS 203 ML-KEM (ML-KEM-768 & ML-KEM-1024) + X25519MLKEM768 Hybrid KEM
// Backed by Go 1.27 audited constant-time stdlib crypto/mlkem & crypto/ecdh.
// ============================================================================

// MLKEMLevel selects one of the NIST FIPS 203 ML-KEM parameter sets supported by Go's stdlib.
type MLKEMLevel string

const (
	MLKEM768  MLKEMLevel = "ML-KEM-768"
	MLKEM1024 MLKEMLevel = "ML-KEM-1024"

	MLKEMSeedSize              = mlkem.SeedSize               // 64 bytes (d || z)
	MLKEMSharedKeySize         = mlkem.SharedKeySize          // 32 bytes
	MLKEM768EncapsulationSize  = mlkem.EncapsulationKeySize768  // 1184 bytes
	MLKEM768CiphertextSize     = mlkem.CiphertextSize768        // 1088 bytes
	MLKEM1024EncapsulationSize = mlkem.EncapsulationKeySize1024 // 1568 bytes
	MLKEM1024CiphertextSize    = mlkem.CiphertextSize1024       // 1568 bytes

	X25519PublicKeySize          = 32
	X25519SeedSize               = 32
	X25519MLKEM768PublicKeySize  = MLKEM768EncapsulationSize + X25519PublicKeySize // 1216 bytes
	X25519MLKEM768CiphertextSize = MLKEM768CiphertextSize + X25519PublicKeySize    // 1120 bytes
	X25519MLKEM768SeedSize       = MLKEMSeedSize + X25519SeedSize                  // 96 bytes
)

var (
	ErrUnsupportedMLKEMLevel       = errors.New("pqc: unsupported ML-KEM parameter set")
	ErrInvalidMLKEMSeed            = errors.New("pqc: ML-KEM seed must be 64 bytes (d || z)")
	ErrInvalidMLKEMEncapsKey       = errors.New("pqc: invalid FIPS 203 ML-KEM encapsulation key encoding")
	ErrInvalidMLKEMDecapsKey       = errors.New("pqc: nil or mismatched ML-KEM decapsulation key")
	ErrInvalidMLKEMCiphertext      = errors.New("pqc: invalid FIPS 203 ML-KEM ciphertext length")
	ErrInvalidMLKEMEntropy         = errors.New("pqc: deterministic ML-KEM encapsulation randomness must be 32 bytes")
	ErrInvalidHybridPQSeed         = errors.New("pqc: X25519MLKEM768 seed must be 96 bytes")
	ErrInvalidHybridPQPublicKey    = errors.New("pqc: invalid X25519MLKEM768 public key")
	ErrInvalidHybridPQPrivateKey   = errors.New("pqc: nil or zeroized X25519MLKEM768 private key")
	ErrInvalidHybridPQCiphertext   = errors.New("pqc: invalid X25519MLKEM768 ciphertext")
)

// MLKEMKeyPair holds a NIST FIPS 203 ML-KEM keypair backed by Go stdlib crypto/mlkem.
// Secret seed material is unexported and redacted from String(), GoString(), and MarshalJSON().
type MLKEMKeyPair struct {
	Level                 MLKEMLevel
	EncapsulationKeyBytes []byte
	seed                  [MLKEMSeedSize]byte
	dk768                 *mlkem.DecapsulationKey768
	dk1024                *mlkem.DecapsulationKey1024
}

// String redacts private seed material from logs.
func (kp *MLKEMKeyPair) String() string {
	if kp == nil {
		return "<nil>"
	}
	return fmt.Sprintf("MLKEMKeyPair{Level:%q, [REDACTED]}", kp.Level)
}

// GoString redacts private seed material from %#v formatting.
func (kp *MLKEMKeyPair) GoString() string { return kp.String() }

// MarshalJSON serializes only non-secret public key metadata.
func (kp *MLKEMKeyPair) MarshalJSON() ([]byte, error) {
	if kp == nil {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any{
		"level":             kp.Level,
		"encapsulation_key": kp.EncapsulationKeyBytes,
		"private":           "[REDACTED]",
	})
}

// Zeroize scrubs the retained 64-byte seed and detaches the decapsulation key handle.
func (kp *MLKEMKeyPair) Zeroize() {
	if kp == nil {
		return
	}
	clear(kp.seed[:])
	kp.dk768 = nil
	kp.dk1024 = nil
}

// SeedBytes returns a copy of the 64-byte FIPS 203 (d || z) seed.
func (kp *MLKEMKeyPair) SeedBytes() ([MLKEMSeedSize]byte, error) {
	if kp == nil || (kp.dk768 == nil && kp.dk1024 == nil) {
		return [MLKEMSeedSize]byte{}, ErrInvalidMLKEMDecapsKey
	}
	return kp.seed, nil
}

// GenerateMLKEMKeyPair generates a fresh FIPS 203 ML-KEM-768 or ML-KEM-1024 keypair.
func GenerateMLKEMKeyPair(level MLKEMLevel) (*MLKEMKeyPair, error) {
	switch level {
	case MLKEM768:
		dk, err := mlkem.GenerateKey768()
		if err != nil {
			return nil, err
		}
		var seed [MLKEMSeedSize]byte
		copy(seed[:], dk.Bytes())
		return &MLKEMKeyPair{
			Level:                 MLKEM768,
			EncapsulationKeyBytes: dk.EncapsulationKey().Bytes(),
			seed:                  seed,
			dk768:                 dk,
		}, nil
	case MLKEM1024:
		dk, err := mlkem.GenerateKey1024()
		if err != nil {
			return nil, err
		}
		var seed [MLKEMSeedSize]byte
		copy(seed[:], dk.Bytes())
		return &MLKEMKeyPair{
			Level:                 MLKEM1024,
			EncapsulationKeyBytes: dk.EncapsulationKey().Bytes(),
			seed:                  seed,
			dk1024:                dk,
		}, nil
	default:
		return nil, ErrUnsupportedMLKEMLevel
	}
}

// DeriveMLKEMKeyPairFromSeed deterministically expands a 64-byte FIPS 203 (d || z) seed into an ML-KEM keypair.
func DeriveMLKEMKeyPairFromSeed(level MLKEMLevel, seed []byte) (*MLKEMKeyPair, error) {
	if len(seed) != MLKEMSeedSize {
		return nil, ErrInvalidMLKEMSeed
	}
	var s64 [MLKEMSeedSize]byte
	copy(s64[:], seed)
	switch level {
	case MLKEM768:
		dk, err := mlkem.NewDecapsulationKey768(s64[:])
		if err != nil {
			return nil, err
		}
		return &MLKEMKeyPair{
			Level:                 MLKEM768,
			EncapsulationKeyBytes: dk.EncapsulationKey().Bytes(),
			seed:                  s64,
			dk768:                 dk,
		}, nil
	case MLKEM1024:
		dk, err := mlkem.NewDecapsulationKey1024(s64[:])
		if err != nil {
			return nil, err
		}
		return &MLKEMKeyPair{
			Level:                 MLKEM1024,
			EncapsulationKeyBytes: dk.EncapsulationKey().Bytes(),
			seed:                  s64,
			dk1024:                dk,
		}, nil
	default:
		return nil, ErrUnsupportedMLKEMLevel
	}
}

// EncapsulateMLKEM validates encapsulationKeyBytes (including the FIPS 203 §7.2 modulus check)
// and encapsulates a fresh 32-byte shared secret, returning (sharedKey, ciphertext).
func EncapsulateMLKEM(level MLKEMLevel, encapsulationKeyBytes []byte) (sharedKey [MLKEMSharedKeySize]byte, ciphertext []byte, err error) {
	switch level {
	case MLKEM768:
		ek, err := mlkem.NewEncapsulationKey768(encapsulationKeyBytes)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, nil, ErrInvalidMLKEMEncapsKey
		}
		ss, ct := ek.Encapsulate()
		copy(sharedKey[:], ss)
		return sharedKey, ct, nil
	case MLKEM1024:
		ek, err := mlkem.NewEncapsulationKey1024(encapsulationKeyBytes)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, nil, ErrInvalidMLKEMEncapsKey
		}
		ss, ct := ek.Encapsulate()
		copy(sharedKey[:], ss)
		return sharedKey, ct, nil
	default:
		return [MLKEMSharedKeySize]byte{}, nil, ErrUnsupportedMLKEMLevel
	}
}

// EncapsulateMLKEMDeterministic performs derandomized FIPS 203 ML-KEM.Encaps_internal using a
// 32-byte randomness coin m via Go stdlib crypto/mlkem/mlkemtest ( exclusively for ACVP/NIST KAT verification).
func EncapsulateMLKEMDeterministic(level MLKEMLevel, encapsulationKeyBytes, m32 []byte) (sharedKey [MLKEMSharedKeySize]byte, ciphertext []byte, err error) {
	if len(m32) != 32 {
		return [MLKEMSharedKeySize]byte{}, nil, ErrInvalidMLKEMEntropy
	}
	switch level {
	case MLKEM768:
		ek, err := mlkem.NewEncapsulationKey768(encapsulationKeyBytes)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, nil, ErrInvalidMLKEMEncapsKey
		}
		ss, ct, err := mlkemtest.Encapsulate768(ek, m32)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, nil, err
		}
		copy(sharedKey[:], ss)
		return sharedKey, ct, nil
	case MLKEM1024:
		ek, err := mlkem.NewEncapsulationKey1024(encapsulationKeyBytes)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, nil, ErrInvalidMLKEMEncapsKey
		}
		ss, ct, err := mlkemtest.Encapsulate1024(ek, m32)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, nil, err
		}
		copy(sharedKey[:], ss)
		return sharedKey, ct, nil
	default:
		return [MLKEMSharedKeySize]byte{}, nil, ErrUnsupportedMLKEMLevel
	}
}

// DecapsulateMLKEM recovers the 32-byte shared key from ciphertext using FIPS 203 constant-time
// Fujisaki-Okamoto implicit rejection (tampered ciphertexts of valid length return a deterministic
// pseudorandom rejection key without leaking a decryption-failure timing/error oracle).
func DecapsulateMLKEM(kp *MLKEMKeyPair, ciphertext []byte) ([MLKEMSharedKeySize]byte, error) {
	if kp == nil {
		return [MLKEMSharedKeySize]byte{}, ErrInvalidMLKEMDecapsKey
	}
	switch kp.Level {
	case MLKEM768:
		if kp.dk768 == nil {
			return [MLKEMSharedKeySize]byte{}, ErrInvalidMLKEMDecapsKey
		}
		ss, err := kp.dk768.Decapsulate(ciphertext)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, ErrInvalidMLKEMCiphertext
		}
		var out [MLKEMSharedKeySize]byte
		copy(out[:], ss)
		return out, nil
	case MLKEM1024:
		if kp.dk1024 == nil {
			return [MLKEMSharedKeySize]byte{}, ErrInvalidMLKEMDecapsKey
		}
		ss, err := kp.dk1024.Decapsulate(ciphertext)
		if err != nil {
			return [MLKEMSharedKeySize]byte{}, ErrInvalidMLKEMCiphertext
		}
		var out [MLKEMSharedKeySize]byte
		copy(out[:], ss)
		return out, nil
	default:
		return [MLKEMSharedKeySize]byte{}, ErrUnsupportedMLKEMLevel
	}
}

// X25519MLKEM768KeyPair implements the hybrid post-quantum X25519MLKEM768 KEM combining
// Go stdlib crypto/mlkem (ML-KEM-768) and crypto/ecdh (X25519) via HKDF-SHA256 transcript binding.
type X25519MLKEM768KeyPair struct {
	PublicKeyBytes []byte // ek_mlkem768 (1184B) || pk_x25519 (32B) = 1216B
	mlkemDK        *mlkem.DecapsulationKey768
	x25519SK       *ecdh.PrivateKey
}

func (kp *X25519MLKEM768KeyPair) String() string {
	if kp == nil {
		return "<nil>"
	}
	return "X25519MLKEM768KeyPair{[REDACTED]}"
}

func (kp *X25519MLKEM768KeyPair) GoString() string { return kp.String() }

func (kp *X25519MLKEM768KeyPair) MarshalJSON() ([]byte, error) {
	if kp == nil {
		return []byte("null"), nil
	}
	return json.Marshal(map[string]any{
		"alg":        "X25519MLKEM768",
		"public_key": kp.PublicKeyBytes,
		"private":    "[REDACTED]",
	})
}

// Zeroize detaches private key handles.
func (kp *X25519MLKEM768KeyPair) Zeroize() {
	if kp == nil {
		return
	}
	kp.mlkemDK = nil
	kp.x25519SK = nil
}

// GenerateX25519MLKEM768KeyPair generates a random hybrid X25519MLKEM768 keypair.
func GenerateX25519MLKEM768KeyPair() (*X25519MLKEM768KeyPair, error) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, err
	}
	xSK, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	pub := make([]byte, X25519MLKEM768PublicKeySize)
	copy(pub[:MLKEM768EncapsulationSize], dk.EncapsulationKey().Bytes())
	copy(pub[MLKEM768EncapsulationSize:], xSK.PublicKey().Bytes())
	return &X25519MLKEM768KeyPair{
		PublicKeyBytes: pub,
		mlkemDK:        dk,
		x25519SK:       xSK,
	}, nil
}

// DeriveX25519MLKEM768KeyPair deterministically derives a hybrid X25519MLKEM768 keypair from a 96-byte seed.
func DeriveX25519MLKEM768KeyPair(seed96 []byte) (*X25519MLKEM768KeyPair, error) {
	if len(seed96) != X25519MLKEM768SeedSize {
		return nil, ErrInvalidHybridPQSeed
	}
	dk, err := mlkem.NewDecapsulationKey768(seed96[:MLKEMSeedSize])
	if err != nil {
		return nil, err
	}
	xSK, err := ecdh.X25519().NewPrivateKey(seed96[MLKEMSeedSize:])
	if err != nil {
		return nil, err
	}
	pub := make([]byte, X25519MLKEM768PublicKeySize)
	copy(pub[:MLKEM768EncapsulationSize], dk.EncapsulationKey().Bytes())
	copy(pub[MLKEM768EncapsulationSize:], xSK.PublicKey().Bytes())
	return &X25519MLKEM768KeyPair{
		PublicKeyBytes: pub,
		mlkemDK:        dk,
		x25519SK:       xSK,
	}, nil
}

func deriveHybridKEMSharedSecret(ssPQ, ssX, ctX, pkX, contextInfo []byte) ([32]byte, error) {
	ikm := make([]byte, 0, len(ssPQ)+len(ssX)+len(ctX)+len(pkX))
	ikm = append(ikm, ssPQ...)
	ikm = append(ikm, ssX...)
	ikm = append(ikm, ctX...)
	ikm = append(ikm, pkX...)
	defer clear(ikm)

	info := "X25519MLKEM768-rawgo-v1:" + string(contextInfo)
	raw, err := hkdf.Key(sha256.New, ikm, nil, info, 32)
	if err != nil {
		return [32]byte{}, err
	}
	var out [32]byte
	copy(out[:], raw)
	return out, nil
}

// EncapsulateX25519MLKEM768 encapsulates against a 1216-byte hybrid public key, returning
// (sharedSecret[32], ciphertext[1120]).
func EncapsulateX25519MLKEM768(publicKeyBytes, contextInfo []byte) ([32]byte, []byte, error) {
	if len(publicKeyBytes) != X25519MLKEM768PublicKeySize {
		return [32]byte{}, nil, ErrInvalidHybridPQPublicKey
	}
	ek, err := mlkem.NewEncapsulationKey768(publicKeyBytes[:MLKEM768EncapsulationSize])
	if err != nil {
		return [32]byte{}, nil, ErrInvalidHybridPQPublicKey
	}
	peerXPub, err := ecdh.X25519().NewPublicKey(publicKeyBytes[MLKEM768EncapsulationSize:])
	if err != nil {
		return [32]byte{}, nil, ErrInvalidHybridPQPublicKey
	}
	ephSK, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		return [32]byte{}, nil, err
	}
	ssX, err := ephSK.ECDH(peerXPub)
	if err != nil {
		return [32]byte{}, nil, ErrInvalidHybridPQPublicKey
	}
	ssPQ, ctPQ := ek.Encapsulate()
	ephPubBytes := ephSK.PublicKey().Bytes()

	ct := make([]byte, X25519MLKEM768CiphertextSize)
	copy(ct[:MLKEM768CiphertextSize], ctPQ)
	copy(ct[MLKEM768CiphertextSize:], ephPubBytes)

	ss, err := deriveHybridKEMSharedSecret(ssPQ, ssX, ephPubBytes, publicKeyBytes[MLKEM768EncapsulationSize:], contextInfo)
	if err != nil {
		return [32]byte{}, nil, err
	}
	return ss, ct, nil
}

// DecapsulateX25519MLKEM768 decapsulates an 1120-byte hybrid ciphertext in constant time.
func DecapsulateX25519MLKEM768(kp *X25519MLKEM768KeyPair, ciphertext, contextInfo []byte) ([32]byte, error) {
	if kp == nil || kp.mlkemDK == nil || kp.x25519SK == nil {
		return [32]byte{}, ErrInvalidHybridPQPrivateKey
	}
	if len(ciphertext) != X25519MLKEM768CiphertextSize {
		return [32]byte{}, ErrInvalidHybridPQCiphertext
	}
	ctPQ := ciphertext[:MLKEM768CiphertextSize]
	ctX := ciphertext[MLKEM768CiphertextSize:]

	ssPQ, err := kp.mlkemDK.Decapsulate(ctPQ)
	if err != nil {
		return [32]byte{}, ErrInvalidHybridPQCiphertext
	}
	peerEphPub, err := ecdh.X25519().NewPublicKey(ctX)
	if err != nil {
		return [32]byte{}, ErrInvalidHybridPQCiphertext
	}
	ssX, err := kp.x25519SK.ECDH(peerEphPub)
	if err != nil {
		return [32]byte{}, ErrInvalidHybridPQCiphertext
	}
	return deriveHybridKEMSharedSecret(ssPQ, ssX, ctX, kp.PublicKeyBytes[MLKEM768EncapsulationSize:], contextInfo)
}

// ConstantTimeEqualBytes compares two byte slices of equal length in constant time,
// returning false immediately only when lengths differ.
func ConstantTimeEqualBytes(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}
