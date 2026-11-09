package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
)

// NoiseHKDF2 implements the Noise Protocol Framework 2-output HKDF-SHA256 function
// taking a 32-byte chainingKey and arbitrary inputKeyMaterial and returning
// (newChainingKey, outputKey1).
func NoiseHKDF2(chainingKey, inputKeyMaterial []byte) (ck, k1 [32]byte) {
	prkMac := hmac.New(sha256.New, chainingKey)
	_, _ = prkMac.Write(inputKeyMaterial)
	prk := prkMac.Sum(nil)

	t1Mac := hmac.New(sha256.New, prk)
	_, _ = t1Mac.Write([]byte{0x01})
	t1 := t1Mac.Sum(nil)
	copy(ck[:], t1)

	t2Mac := hmac.New(sha256.New, prk)
	_, _ = t2Mac.Write(t1)
	_, _ = t2Mac.Write([]byte{0x02})
	t2 := t2Mac.Sum(nil)
	copy(k1[:], t2)
	return ck, k1
}

// NoiseHKDF3 implements the Noise Protocol Framework 3-output HKDF-SHA256 function
// returning (newChainingKey, outputKey1, outputKey2).
func NoiseHKDF3(chainingKey, inputKeyMaterial []byte) (ck, k1, k2 [32]byte) {
	prkMac := hmac.New(sha256.New, chainingKey)
	_, _ = prkMac.Write(inputKeyMaterial)
	prk := prkMac.Sum(nil)

	t1Mac := hmac.New(sha256.New, prk)
	_, _ = t1Mac.Write([]byte{0x01})
	t1 := t1Mac.Sum(nil)
	copy(ck[:], t1)

	t2Mac := hmac.New(sha256.New, prk)
	_, _ = t2Mac.Write(t1)
	_, _ = t2Mac.Write([]byte{0x02})
	t2 := t2Mac.Sum(nil)
	copy(k1[:], t2)

	t3Mac := hmac.New(sha256.New, prk)
	_, _ = t3Mac.Write(t2)
	_, _ = t3Mac.Write([]byte{0x03})
	t3 := t3Mac.Sum(nil)
	copy(k2[:], t3)
	return ck, k1, k2
}

// EncodeCounterNonce encodes a 64-bit packet counter into the standard 12-byte (96-bit)
// WireGuard / Noise ChaCha20-Poly1305 nonce format: 4 zero bytes followed by the
// 8-byte little-endian counter.
func EncodeCounterNonce(counter uint64) [NonceSize]byte {
	var nonce [NonceSize]byte
	binary.LittleEndian.PutUint64(nonce[4:12], counter)
	return nonce
}
