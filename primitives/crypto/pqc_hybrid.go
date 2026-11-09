package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
)

// Origin: RawGo Hybrid Classical + Post-Quantum Key Combiner (synchronized with primitives/pqc).
// Maintains standalone independence of primitives/crypto while providing NIST SP 800-56C / RFC 9370
// dual-PRF hybrid key derivation combining classical ECDH/Noise secrets with ML-KEM/Kyber secrets.

var ErrEmptyHybridInput = errors.New("crypto: classical and post-quantum secrets must both be non-empty")

// CombineHybridSharedSecret derives a 32-byte quantum-resistant session key from a classical
// shared secret and a post-quantum KEM shared secret using a dual-PRF HKDF-SHA256 construction.
// The output remains secure if either the classical or post-quantum primitive remains unbroken.
func CombineHybridSharedSecret(classicalSecret, pqcSecret []byte, contextInfo string) ([32]byte, error) {
	if len(classicalSecret) == 0 || len(pqcSecret) == 0 {
		return [32]byte{}, ErrEmptyHybridInput
	}
	prk1 := hmac.New(sha256.New, classicalSecret)
	prk1.Write(pqcSecret)
	intermediate := prk1.Sum(nil)

	prk2 := hmac.New(sha256.New, pqcSecret)
	prk2.Write(intermediate)
	prk2.Write([]byte("rawgo-hybrid-pqc-v1:"))
	prk2.Write([]byte(contextInfo))
	var out [32]byte
	copy(out[:], prk2.Sum(nil))
	return out, nil
}
