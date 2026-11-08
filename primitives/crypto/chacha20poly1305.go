package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
)

const (
	// KeySize is the 256-bit (32-byte) key length required by AES-256-GCM, ChaCha20-Poly1305, and XChaCha20-Poly1305.
	KeySize = 32
	// NonceSize is the 96-bit (12-byte) standard IETF nonce length for AES-256-GCM and ChaCha20-Poly1305.
	NonceSize = 12
	// NonceSizeX is the 192-bit (24-byte) extended nonce length for XChaCha20-Poly1305.
	NonceSizeX = 24
	// TagSize is the 128-bit (16-byte) authentication tag length for AES-256-GCM and Poly1305.
	TagSize = 16
)

var (
	// ErrInvalidKeySize is returned when a cipher key is not 32 bytes.
	ErrInvalidKeySize = errors.New("crypto: invalid key size (expected 32 bytes)")
	// ErrInvalidNonceSize is returned when an AEAD nonce does not match the cipher's NonceSize().
	ErrInvalidNonceSize = errors.New("crypto: invalid nonce size")
	// ErrAuthFailed is returned when AEAD authentication tag verification fails.
	ErrAuthFailed = errors.New("crypto: ciphertext authentication failed")
)

const (
	chachaC0 uint32 = 0x61707865 // "expa"
	chachaC1 uint32 = 0x3320646e // "nd 3"
	chachaC2 uint32 = 0x79622d32 // "2-by"
	chachaC3 uint32 = 0x6b206574 // "te k"
)

func quarterRound(a, b, c, d *uint32) {
	*a += *b
	*d = bits.RotateLeft32(*d^*a, 16)
	*c += *d
	*b = bits.RotateLeft32(*b^*c, 12)
	*a += *b
	*d = bits.RotateLeft32(*d^*a, 8)
	*c += *d
	*b = bits.RotateLeft32(*b^*c, 7)
}

// ChaCha20Block computes a single 64-byte RFC 8439 Section 2.3 ChaCha20 block
// from a 32-byte key, 32-bit block counter, and 12-byte (96-bit) IETF nonce.
func ChaCha20Block(key []byte, counter uint32, nonce []byte, out *[64]byte) {
	var s [16]uint32
	s[0] = chachaC0
	s[1] = chachaC1
	s[2] = chachaC2
	s[3] = chachaC3
	s[4] = binary.LittleEndian.Uint32(key[0:4])
	s[5] = binary.LittleEndian.Uint32(key[4:8])
	s[6] = binary.LittleEndian.Uint32(key[8:12])
	s[7] = binary.LittleEndian.Uint32(key[12:16])
	s[8] = binary.LittleEndian.Uint32(key[16:20])
	s[9] = binary.LittleEndian.Uint32(key[20:24])
	s[10] = binary.LittleEndian.Uint32(key[24:28])
	s[11] = binary.LittleEndian.Uint32(key[28:32])
	s[12] = counter
	s[13] = binary.LittleEndian.Uint32(nonce[0:4])
	s[14] = binary.LittleEndian.Uint32(nonce[4:8])
	s[15] = binary.LittleEndian.Uint32(nonce[8:12])

	w := s
	for i := 0; i < 10; i++ {
		// Column rounds
		quarterRound(&w[0], &w[4], &w[8], &w[12])
		quarterRound(&w[1], &w[5], &w[9], &w[13])
		quarterRound(&w[2], &w[6], &w[10], &w[14])
		quarterRound(&w[3], &w[7], &w[11], &w[15])
		// Diagonal rounds
		quarterRound(&w[0], &w[5], &w[10], &w[15])
		quarterRound(&w[1], &w[6], &w[11], &w[12])
		quarterRound(&w[2], &w[7], &w[8], &w[13])
		quarterRound(&w[3], &w[4], &w[9], &w[14])
	}

	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], w[i]+s[i])
	}
}

// HChaCha20 derives a 32-byte subkey from a 32-byte key and 16-byte nonce for XChaCha20-Poly1305.
func HChaCha20(key, nonce16 []byte) ([32]byte, error) {
	var out [32]byte
	if len(key) != KeySize {
		return out, ErrInvalidKeySize
	}
	if len(nonce16) != 16 {
		return out, ErrInvalidNonceSize
	}
	var w [16]uint32
	w[0] = chachaC0
	w[1] = chachaC1
	w[2] = chachaC2
	w[3] = chachaC3
	w[4] = binary.LittleEndian.Uint32(key[0:4])
	w[5] = binary.LittleEndian.Uint32(key[4:8])
	w[6] = binary.LittleEndian.Uint32(key[8:12])
	w[7] = binary.LittleEndian.Uint32(key[12:16])
	w[8] = binary.LittleEndian.Uint32(key[16:20])
	w[9] = binary.LittleEndian.Uint32(key[20:24])
	w[10] = binary.LittleEndian.Uint32(key[24:28])
	w[11] = binary.LittleEndian.Uint32(key[28:32])
	w[12] = binary.LittleEndian.Uint32(nonce16[0:4])
	w[13] = binary.LittleEndian.Uint32(nonce16[4:8])
	w[14] = binary.LittleEndian.Uint32(nonce16[8:12])
	w[15] = binary.LittleEndian.Uint32(nonce16[12:16])

	for i := 0; i < 10; i++ {
		quarterRound(&w[0], &w[4], &w[8], &w[12])
		quarterRound(&w[1], &w[5], &w[9], &w[13])
		quarterRound(&w[2], &w[6], &w[10], &w[14])
		quarterRound(&w[3], &w[7], &w[11], &w[15])
		quarterRound(&w[0], &w[5], &w[10], &w[15])
		quarterRound(&w[1], &w[6], &w[11], &w[12])
		quarterRound(&w[2], &w[7], &w[8], &w[13])
		quarterRound(&w[3], &w[4], &w[9], &w[14])
	}

	binary.LittleEndian.PutUint32(out[0:4], w[0])
	binary.LittleEndian.PutUint32(out[4:8], w[1])
	binary.LittleEndian.PutUint32(out[8:12], w[2])
	binary.LittleEndian.PutUint32(out[12:16], w[3])
	binary.LittleEndian.PutUint32(out[16:20], w[12])
	binary.LittleEndian.PutUint32(out[20:24], w[13])
	binary.LittleEndian.PutUint32(out[24:28], w[14])
	binary.LittleEndian.PutUint32(out[28:32], w[15])
	return out, nil
}

// ChaCha20XORKeyStream XORs src with the RFC 8439 Section 2.4 ChaCha20 keystream into dst.
func ChaCha20XORKeyStream(dst, src, key, nonce []byte, initialCounter uint32) {
	var block [64]byte
	counter := initialCounter
	offset := 0
	for offset < len(src) {
		ChaCha20Block(key, counter, nonce, &block)
		counter++
		n := len(src) - offset
		if n > 64 {
			n = 64
		}
		for i := 0; i < n; i++ {
			dst[offset+i] = src[offset+i] ^ block[i]
		}
		offset += n
	}
}

// Poly1305Sum computes the 16-byte RFC 8439 Section 2.5 Poly1305 one-time MAC over msg
// using a 32-byte one-time key (r || s) in constant time using five 26-bit limbs.
func Poly1305Sum(msg []byte, key *[32]byte) [16]byte {
	// Clamp r per RFC 8439 Section 2.5
	r0 := (binary.LittleEndian.Uint32(key[0:4])) & 0x3ffffff
	r1 := (binary.LittleEndian.Uint32(key[3:7]) >> 2) & 0x3ffff03
	r2 := (binary.LittleEndian.Uint32(key[6:10]) >> 4) & 0x3ffc0ff
	r3 := (binary.LittleEndian.Uint32(key[9:13]) >> 6) & 0x3f03fff
	r4 := (binary.LittleEndian.Uint32(key[12:16]) >> 8) & 0x00fffff

	s1 := r1 * 5
	s2 := r2 * 5
	s3 := r3 * 5
	s4 := r4 * 5

	var h0, h1, h2, h3, h4 uint32

	offset := 0
	for offset < len(msg) {
		var block [17]byte
		rem := len(msg) - offset
		if rem >= 16 {
			copy(block[:16], msg[offset:offset+16])
			block[16] = 1
			offset += 16
		} else {
			copy(block[:rem], msg[offset:])
			block[rem] = 1
			offset += rem
		}

		t0 := binary.LittleEndian.Uint32(block[0:4])
		t1 := binary.LittleEndian.Uint32(block[3:7]) >> 2
		t2 := binary.LittleEndian.Uint32(block[6:10]) >> 4
		t3 := binary.LittleEndian.Uint32(block[9:13]) >> 6
		t4 := (binary.LittleEndian.Uint32(block[12:16]) >> 8) | (uint32(block[16]) << 24)

		h0 += t0 & 0x3ffffff
		h1 += t1 & 0x3ffffff
		h2 += t2 & 0x3ffffff
		h3 += t3 & 0x3ffffff
		h4 += t4

		d0 := uint64(h0)*uint64(r0) + uint64(h1)*uint64(s4) + uint64(h2)*uint64(s3) + uint64(h3)*uint64(s2) + uint64(h4)*uint64(s1)
		d1 := uint64(h0)*uint64(r1) + uint64(h1)*uint64(r0) + uint64(h2)*uint64(s4) + uint64(h3)*uint64(s3) + uint64(h4)*uint64(s2)
		d2 := uint64(h0)*uint64(r2) + uint64(h1)*uint64(r1) + uint64(h2)*uint64(r0) + uint64(h3)*uint64(s4) + uint64(h4)*uint64(s3)
		d3 := uint64(h0)*uint64(r3) + uint64(h1)*uint64(r2) + uint64(h2)*uint64(r1) + uint64(h3)*uint64(r0) + uint64(h4)*uint64(s4)
		d4 := uint64(h0)*uint64(r4) + uint64(h1)*uint64(r3) + uint64(h2)*uint64(r2) + uint64(h3)*uint64(r1) + uint64(h4)*uint64(r0)

		c := uint32(d0 >> 26)
		h0 = uint32(d0) & 0x3ffffff
		d1 += uint64(c)
		c = uint32(d1 >> 26)
		h1 = uint32(d1) & 0x3ffffff
		d2 += uint64(c)
		c = uint32(d2 >> 26)
		h2 = uint32(d2) & 0x3ffffff
		d3 += uint64(c)
		c = uint32(d3 >> 26)
		h3 = uint32(d3) & 0x3ffffff
		d4 += uint64(c)
		c = uint32(d4 >> 26)
		h4 = uint32(d4) & 0x3ffffff
		h0 += c * 5
		c = h0 >> 26
		h0 &= 0x3ffffff
		h1 += c
	}

	// Final constant-time modular reduction mod 2^130 - 5
	c := h1 >> 26
	h1 &= 0x3ffffff
	h2 += c
	c = h2 >> 26
	h2 &= 0x3ffffff
	h3 += c
	c = h3 >> 26
	h3 &= 0x3ffffff
	h4 += c
	c = h4 >> 26
	h4 &= 0x3ffffff
	h0 += c * 5
	c = h0 >> 26
	h0 &= 0x3ffffff
	h1 += c

	// Compute g = h + 5
	g0 := h0 + 5
	c = g0 >> 26
	g0 &= 0x3ffffff
	g1 := h1 + c
	c = g1 >> 26
	g1 &= 0x3ffffff
	g2 := h2 + c
	c = g2 >> 26
	g2 &= 0x3ffffff
	g3 := h3 + c
	c = g3 >> 26
	g3 &= 0x3ffffff
	g4 := h4 + c - (1 << 26)

	// Select h if g4 underflowed (bit 31 set), else select g
	mask := (g4 >> 31) - 1
	g0 &= mask
	g1 &= mask
	g2 &= mask
	g3 &= mask
	g4 &= mask
	invMask := ^mask
	h0 = (h0 & invMask) | g0
	h1 = (h1 & invMask) | g1
	h2 = (h2 & invMask) | g2
	h3 = (h3 & invMask) | g3
	h4 = (h4 & invMask) | g4

	// Reassemble 128-bit h into four 32-bit words
	w0 := uint64(h0) | (uint64(h1) << 26)
	w1 := (w0 >> 32) | (uint64(h2) << 20)
	w2 := (w1 >> 32) | (uint64(h3) << 14)
	w3 := (w2 >> 32) | (uint64(h4) << 8)

	// Add s (key[16..32]) mod 2^128
	f := uint64(uint32(w0)) + uint64(binary.LittleEndian.Uint32(key[16:20]))
	mac0 := uint32(f)
	f = uint64(uint32(w1)) + uint64(binary.LittleEndian.Uint32(key[20:24])) + (f >> 32)
	mac1 := uint32(f)
	f = uint64(uint32(w2)) + uint64(binary.LittleEndian.Uint32(key[24:28])) + (f >> 32)
	mac2 := uint32(f)
	f = uint64(uint32(w3)) + uint64(binary.LittleEndian.Uint32(key[28:32])) + (f >> 32)
	mac3 := uint32(f)

	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:4], mac0)
	binary.LittleEndian.PutUint32(out[4:8], mac1)
	binary.LittleEndian.PutUint32(out[8:12], mac2)
	binary.LittleEndian.PutUint32(out[12:16], mac3)
	return out
}

func computeChaCha20Poly1305Tag(polyKey *[32]byte, aad, ciphertext []byte) [16]byte {
	aadPad := (16 - (len(aad) % 16)) % 16
	ctPad := (16 - (len(ciphertext) % 16)) % 16
	buf := make([]byte, 0, len(aad)+aadPad+len(ciphertext)+ctPad+16)
	buf = append(buf, aad...)
	if aadPad > 0 {
		buf = append(buf, make([]byte, aadPad)...)
	}
	buf = append(buf, ciphertext...)
	if ctPad > 0 {
		buf = append(buf, make([]byte, ctPad)...)
	}
	var lengths [16]byte
	binary.LittleEndian.PutUint64(lengths[0:8], uint64(len(aad)))
	binary.LittleEndian.PutUint64(lengths[8:16], uint64(len(ciphertext)))
	buf = append(buf, lengths[:]...)
	return Poly1305Sum(buf, polyKey)
}

type chacha20poly1305AEAD struct {
	key [KeySize]byte
}

// NewChaCha20Poly1305 returns a pure-Go RFC 8439 Section 2.8 ChaCha20-Poly1305 cipher.AEAD
// using a 32-byte key and 12-byte (96-bit) nonce.
func NewChaCha20Poly1305(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: got %d bytes", ErrInvalidKeySize, len(key))
	}
	c := new(chacha20poly1305AEAD)
	copy(c.key[:], key)
	return c, nil
}

func (c *chacha20poly1305AEAD) NonceSize() int { return NonceSize }
func (c *chacha20poly1305AEAD) Overhead() int  { return TagSize }

func (c *chacha20poly1305AEAD) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	if len(nonce) != NonceSize {
		panic("crypto/chacha20poly1305: bad nonce length passed to Seal")
	}
	var block0 [64]byte
	ChaCha20Block(c.key[:], 0, nonce, &block0)
	var polyKey [32]byte
	copy(polyKey[:], block0[:32])

	ret, out := sliceForAppend(dst, len(plaintext)+TagSize)
	ciphertext := out[:len(plaintext)]
	tagOut := out[len(plaintext):]

	ChaCha20XORKeyStream(ciphertext, plaintext, c.key[:], nonce, 1)
	tag := computeChaCha20Poly1305Tag(&polyKey, additionalData, ciphertext)
	copy(tagOut, tag[:])
	return ret
}

func (c *chacha20poly1305AEAD) Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) {
	if len(nonce) != NonceSize {
		return nil, ErrInvalidNonceSize
	}
	if len(ciphertext) < TagSize {
		return nil, ErrAuthFailed
	}
	ct := ciphertext[:len(ciphertext)-TagSize]
	tag := ciphertext[len(ciphertext)-TagSize:]

	var block0 [64]byte
	ChaCha20Block(c.key[:], 0, nonce, &block0)
	var polyKey [32]byte
	copy(polyKey[:], block0[:32])

	expectedTag := computeChaCha20Poly1305Tag(&polyKey, additionalData, ct)
	if subtle.ConstantTimeCompare(expectedTag[:], tag) != 1 {
		return nil, ErrAuthFailed
	}

	ret, out := sliceForAppend(dst, len(ct))
	ChaCha20XORKeyStream(out, ct, c.key[:], nonce, 1)
	return ret, nil
}

type xchacha20poly1305AEAD struct {
	key [KeySize]byte
}

// NewXChaCha20Poly1305 returns a pure-Go XChaCha20-Poly1305 cipher.AEAD
// using a 32-byte key and 24-byte (192-bit) extended nonce.
func NewXChaCha20Poly1305(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: got %d bytes", ErrInvalidKeySize, len(key))
	}
	c := new(xchacha20poly1305AEAD)
	copy(c.key[:], key)
	return c, nil
}

func (x *xchacha20poly1305AEAD) NonceSize() int { return NonceSizeX }
func (x *xchacha20poly1305AEAD) Overhead() int  { return TagSize }

func (x *xchacha20poly1305AEAD) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	if len(nonce) != NonceSizeX {
		panic("crypto/xchacha20poly1305: bad nonce length passed to Seal")
	}
	subkey, _ := HChaCha20(x.key[:], nonce[:16])
	var ietfNonce [NonceSize]byte
	copy(ietfNonce[4:12], nonce[16:24])
	inner, _ := NewChaCha20Poly1305(subkey[:])
	return inner.Seal(dst, ietfNonce[:], plaintext, additionalData)
}

func (x *xchacha20poly1305AEAD) Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) {
	if len(nonce) != NonceSizeX {
		return nil, ErrInvalidNonceSize
	}
	subkey, err := HChaCha20(x.key[:], nonce[:16])
	if err != nil {
		return nil, err
	}
	var ietfNonce [NonceSize]byte
	copy(ietfNonce[4:12], nonce[16:24])
	inner, _ := NewChaCha20Poly1305(subkey[:])
	return inner.Open(dst, ietfNonce[:], ciphertext, additionalData)
}

// NewAES256GCM returns a standard AES-256-GCM cipher.AEAD using a 32-byte key and 12-byte nonce.
func NewAES256GCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: got %d bytes", ErrInvalidKeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sliceForAppend(in []byte, n int) (head, tail []byte) {
	if total := len(in) + n; cap(in) >= total {
		head = in[:total]
	} else {
		head = make([]byte, total)
		copy(head, in)
	}
	tail = head[len(in):]
	return head, tail
}
