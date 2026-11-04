package hash

import (
	"encoding/binary"
	"fmt"
	stdhash "hash"
	"math/bits"
)

// BLAKE2b block and digest size constants (RFC 7693).
const (
	BLAKE2bBlockSize = 128
	BLAKE2bSize256   = 32
	BLAKE2bSize384   = 48
	BLAKE2bSize512   = 64
	BLAKE2bMaxKey    = 64
)

var blake2bIV = [8]uint64{
	0x6a09e667f3bcc908,
	0xbb67ae8584caa73b,
	0x3c6ef372fe94f82b,
	0xa54ff53a5f1d36f1,
	0x510e527fade682d1,
	0x9b05688c2b3e6c1f,
	0x1f83d9abfb41bd6b,
	0x5be0cd19137e2179,
}

var blake2bSigma = [12][16]uint8{
	{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
	{14, 10, 4, 8, 9, 15, 13, 6, 1, 12, 0, 2, 11, 7, 5, 3},
	{11, 8, 12, 0, 5, 2, 15, 13, 10, 14, 3, 6, 7, 1, 9, 4},
	{7, 9, 3, 1, 13, 12, 11, 14, 2, 6, 5, 10, 4, 0, 15, 8},
	{9, 0, 5, 7, 2, 4, 10, 15, 14, 1, 11, 12, 6, 8, 3, 13},
	{2, 12, 6, 10, 0, 11, 8, 3, 4, 13, 7, 5, 15, 14, 1, 9},
	{12, 5, 1, 15, 14, 13, 4, 10, 0, 7, 6, 3, 9, 2, 8, 11},
	{13, 11, 7, 14, 12, 1, 3, 9, 5, 0, 15, 4, 8, 6, 2, 10},
	{6, 15, 14, 9, 11, 3, 0, 8, 12, 2, 13, 7, 1, 4, 10, 5},
	{10, 2, 8, 4, 7, 6, 1, 5, 15, 11, 9, 14, 3, 12, 13, 0},
	{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
	{14, 10, 4, 8, 9, 15, 13, 6, 1, 12, 0, 2, 11, 7, 5, 3},
}

type blake2bDigest struct {
	h      [8]uint64
	t      [2]uint64
	block  [BLAKE2bBlockSize]byte
	offset int
	size   int
	key    [BLAKE2bBlockSize]byte
	keyLen int
}

// NewBLAKE2b constructs an RFC 7693 BLAKE2b hash.Hash with custom digest size (1..64 bytes)
// and optional key (0..64 bytes).
func NewBLAKE2b(size int, key []byte) (stdhash.Hash, error) {
	if size < 1 || size > BLAKE2bSize512 {
		return nil, fmt.Errorf("%w: BLAKE2b digest size %d must be 1..64", ErrInvalidOutputLength, size)
	}
	if len(key) > BLAKE2bMaxKey {
		return nil, fmt.Errorf("%w: BLAKE2b key length %d exceeds 64 bytes", ErrInvalidKeyLength, len(key))
	}
	d := &blake2bDigest{
		size:   size,
		keyLen: len(key),
	}
	if len(key) > 0 {
		copy(d.key[:], key)
	}
	d.Reset()
	return d, nil
}

// NewBLAKE2b256 returns an unkeyed 256-bit (32-byte) RFC 7693 BLAKE2b hash.Hash.
func NewBLAKE2b256() stdhash.Hash {
	h, _ := NewBLAKE2b(BLAKE2bSize256, nil)
	return h
}

// NewBLAKE2b384 returns an unkeyed 384-bit (48-byte) RFC 7693 BLAKE2b hash.Hash.
func NewBLAKE2b384() stdhash.Hash {
	h, _ := NewBLAKE2b(BLAKE2bSize384, nil)
	return h
}

// NewBLAKE2b512 returns an unkeyed 512-bit (64-byte) RFC 7693 BLAKE2b hash.Hash.
func NewBLAKE2b512() stdhash.Hash {
	h, _ := NewBLAKE2b(BLAKE2bSize512, nil)
	return h
}

// SumBLAKE2b256 computes the 32-byte BLAKE2b-256 digest of data.
func SumBLAKE2b256(data []byte) [32]byte {
	var d blake2bDigest
	d.size = 32
	d.Reset()
	_, _ = d.Write(data)
	var out [32]byte
	d.finalizeSlice(out[:])
	return out
}

// SumBLAKE2b384 computes the 48-byte BLAKE2b-384 digest of data.
func SumBLAKE2b384(data []byte) [48]byte {
	var d blake2bDigest
	d.size = 48
	d.Reset()
	_, _ = d.Write(data)
	var out [48]byte
	d.finalizeSlice(out[:])
	return out
}

// SumBLAKE2b512 computes the 64-byte BLAKE2b-512 digest of data.
func SumBLAKE2b512(data []byte) [64]byte {
	var d blake2bDigest
	d.size = 64
	d.Reset()
	_, _ = d.Write(data)
	var out [64]byte
	d.finalizeSlice(out[:])
	return out
}

func (d *blake2bDigest) Size() int      { return d.size }
func (d *blake2bDigest) BlockSize() int { return BLAKE2bBlockSize }

func (d *blake2bDigest) Reset() {
	d.h = blake2bIV
	d.h[0] ^= 0x01010000 ^ (uint64(d.keyLen) << 8) ^ uint64(d.size)
	d.t[0] = 0
	d.t[1] = 0
	d.offset = 0
	clear(d.block[:])
	if d.keyLen > 0 {
		d.block = d.key
		d.offset = BLAKE2bBlockSize
	}
}

func (d *blake2bDigest) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if d.offset == BLAKE2bBlockSize {
			d.addCounter(BLAKE2bBlockSize)
			blake2bCompress(&d.h, &d.block, d.t[0], d.t[1], false)
			d.offset = 0
		}
		copied := copy(d.block[d.offset:], p)
		d.offset += copied
		p = p[copied:]
	}
	return n, nil
}

func (d *blake2bDigest) Sum(in []byte) []byte {
	cp := *d
	var buf [64]byte
	cp.finalizeSlice(buf[:])
	return append(in, buf[:d.size]...)
}

func (d *blake2bDigest) finalizeSlice(dst []byte) {
	d.addCounter(uint64(d.offset))
	clear(d.block[d.offset:])
	blake2bCompress(&d.h, &d.block, d.t[0], d.t[1], true)

	var out [64]byte
	for i := range 8 {
		binary.LittleEndian.PutUint64(out[i*8:(i+1)*8], d.h[i])
	}
	copy(dst, out[:d.size])
}

func (d *blake2bDigest) addCounter(inc uint64) {
	var carry uint64
	d.t[0], carry = bits.Add64(d.t[0], inc, 0)
	d.t[1] += carry
}

func blake2bCompress(h *[8]uint64, block *[BLAKE2bBlockSize]byte, t0, t1 uint64, last bool) {
	var v [16]uint64
	var m [16]uint64

	for i := range 8 {
		v[i] = h[i]
		v[i+8] = blake2bIV[i]
	}
	v[12] ^= t0
	v[13] ^= t1
	if last {
		v[14] = ^v[14]
	}

	for i := range 16 {
		m[i] = binary.LittleEndian.Uint64(block[i*8 : (i+1)*8])
	}

	g := func(a, b, c, d int, x, y uint64) {
		v[a] = v[a] + v[b] + x
		v[d] = bits.RotateLeft64(v[d]^v[a], -32)
		v[c] = v[c] + v[d]
		v[b] = bits.RotateLeft64(v[b]^v[c], -24)
		v[a] = v[a] + v[b] + y
		v[d] = bits.RotateLeft64(v[d]^v[a], -16)
		v[c] = v[c] + v[d]
		v[b] = bits.RotateLeft64(v[b]^v[c], -63)
	}

	for r := range 12 {
		s := blake2bSigma[r]
		g(0, 4, 8, 12, m[s[0]], m[s[1]])
		g(1, 5, 9, 13, m[s[2]], m[s[3]])
		g(2, 6, 10, 14, m[s[4]], m[s[5]])
		g(3, 7, 11, 15, m[s[6]], m[s[7]])
		g(0, 5, 10, 15, m[s[8]], m[s[9]])
		g(1, 6, 11, 12, m[s[10]], m[s[11]])
		g(2, 7, 8, 13, m[s[12]], m[s[13]])
		g(3, 4, 9, 14, m[s[14]], m[s[15]])
	}

	for i := range 8 {
		h[i] ^= v[i] ^ v[i+8]
	}
}
