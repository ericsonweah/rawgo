package auth

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"sync"
)

// First-party RawGo RFC 7693 BLAKE2b & RFC 9106 Argon2id/Argon2i implementation
// incorporated from github.com/ericsonweah/rawgo/primitives/hash (tracked in ORIGIN_AND_PROVENANCE.md).

const (
	blake2bBlockSize = 128
	Argon2Version    = 0x13 // v=19 (RFC 9106)

	argon2TypeD  uint32 = 0
	argon2TypeI  uint32 = 1
	argon2TypeID uint32 = 2

	argon2SyncPoints  = 4
	argon2BlockQWords = 128
)

const (
	MinArgon2TimeCost  uint32 = 1
	MaxArgon2TimeCost  uint32 = 32
	MinArgon2MemoryKiB uint32 = 8
	MaxArgon2MemoryKiB uint32 = 256 * 1024 // 256 MiB upper bound against DoS
	MinArgon2Threads   uint8  = 1
	MaxArgon2Threads   uint8  = 32
	MinArgon2KeyLen    uint32 = 16
	MaxArgon2KeyLen    uint32 = 128

	DefaultArgon2TimeCost  uint32 = 2
	DefaultArgon2MemoryKiB uint32 = 19 * 1024 // 19 MiB (OWASP interactive recommendation)
	DefaultArgon2Threads   uint8  = 2
	DefaultArgon2KeyLen    uint32 = 32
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
	block  [blake2bBlockSize]byte
	offset int
	size   int
}

func (d *blake2bDigest) Reset() {
	d.h = blake2bIV
	d.h[0] ^= 0x01010000 ^ uint64(d.size)
	d.t[0] = 0
	d.t[1] = 0
	d.offset = 0
	clear(d.block[:])
}

func (d *blake2bDigest) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if d.offset == blake2bBlockSize {
			var carry uint64
			d.t[0], carry = bits.Add64(d.t[0], blake2bBlockSize, 0)
			d.t[1] += carry
			blake2bCompress(&d.h, &d.block, d.t[0], d.t[1], false)
			d.offset = 0
		}
		copied := copy(d.block[d.offset:], p)
		d.offset += copied
		p = p[copied:]
	}
	return n, nil
}

func (d *blake2bDigest) finalizeSlice(dst []byte) {
	var carry uint64
	d.t[0], carry = bits.Add64(d.t[0], uint64(d.offset), 0)
	d.t[1] += carry
	clear(d.block[d.offset:])
	blake2bCompress(&d.h, &d.block, d.t[0], d.t[1], true)

	var out [64]byte
	for i := range 8 {
		binary.LittleEndian.PutUint64(out[i*8:(i+1)*8], d.h[i])
	}
	copy(dst, out[:d.size])
}

func sumBLAKE2b512(data []byte) [64]byte {
	var d blake2bDigest
	d.size = 64
	d.Reset()
	_, _ = d.Write(data)
	var out [64]byte
	d.finalizeSlice(out[:])
	return out
}

func blake2bCompress(h *[8]uint64, block *[blake2bBlockSize]byte, t0, t1 uint64, last bool) {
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

// Argon2Params configures RFC 9106 Argon2id / Argon2i key derivation.
type Argon2Params struct {
	TimeCost       uint32
	MemoryKiB      uint32
	Threads        uint8
	KeyLength      uint32
	Secret         []byte
	AssociatedData []byte
}

// DefaultArgon2Params returns OWASP-recommended interactive defaults for Argon2id
// (t=2, m=19456 KiB [19 MiB], p=2, T=32 bytes).
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		TimeCost:  DefaultArgon2TimeCost,
		MemoryKiB: DefaultArgon2MemoryKiB,
		Threads:   DefaultArgon2Threads,
		KeyLength: DefaultArgon2KeyLen,
	}
}

// Validate checks that p satisfies RFC 9106 and DoS resource-exhaustion bounds.
func (p Argon2Params) Validate() error {
	if p.Threads < MinArgon2Threads || p.Threads > MaxArgon2Threads {
		return fmt.Errorf("%w: Argon2 threads=%d out of bounds", ErrPasswordHashMalformed, p.Threads)
	}
	if p.TimeCost < MinArgon2TimeCost || p.TimeCost > MaxArgon2TimeCost {
		return fmt.Errorf("%w: Argon2 time=%d out of bounds", ErrPasswordHashMalformed, p.TimeCost)
	}
	minMem := uint32(8) * uint32(p.Threads)
	if p.MemoryKiB < minMem || p.MemoryKiB > MaxArgon2MemoryKiB {
		return fmt.Errorf("%w: Argon2 memory=%d KiB out of bounds", ErrPasswordHashMalformed, p.MemoryKiB)
	}
	if p.KeyLength < MinArgon2KeyLen || p.KeyLength > MaxArgon2KeyLen {
		return fmt.Errorf("%w: Argon2 keyLength=%d out of bounds", ErrPasswordHashMalformed, p.KeyLength)
	}
	return nil
}

// Argon2idKey derives a cryptographic key from password and salt using RFC 9106 Argon2id.
func Argon2idKey(password, salt []byte, params Argon2Params) ([]byte, error) {
	return argon2Derive(password, salt, params, argon2TypeID)
}

type argon2Block [argon2BlockQWords]uint64

func argon2Derive(password, salt []byte, params Argon2Params, mode uint32) ([]byte, error) {
	if len(salt) < 8 {
		return nil, fmt.Errorf("%w: Argon2 salt must be at least 8 bytes", ErrPasswordHashMalformed)
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}

	lanes := uint32(params.Threads)
	h0 := argon2InitialHash(password, salt, params, mode)

	segmentLength := params.MemoryKiB / (lanes * argon2SyncPoints)
	if segmentLength < 2 {
		segmentLength = 2
	}
	laneLength := segmentLength * argon2SyncPoints
	memoryBlocks := laneLength * lanes

	mem := make([]argon2Block, memoryBlocks)

	var seed [72]byte
	copy(seed[:64], h0[:])
	var rawBlock [1024]byte
	for i := uint32(0); i < lanes; i++ {
		binary.LittleEndian.PutUint32(seed[64:68], 0)
		binary.LittleEndian.PutUint32(seed[68:72], i)
		argon2HashPrime(rawBlock[:], seed[:])
		argon2LoadBlock(&mem[i*laneLength+0], rawBlock[:])

		binary.LittleEndian.PutUint32(seed[64:68], 1)
		binary.LittleEndian.PutUint32(seed[68:72], i)
		argon2HashPrime(rawBlock[:], seed[:])
		argon2LoadBlock(&mem[i*laneLength+1], rawBlock[:])
	}

	for pass := uint32(0); pass < params.TimeCost; pass++ {
		for slice := uint32(0); slice < argon2SyncPoints; slice++ {
			if lanes == 1 {
				argon2ProcessSegment(mem, pass, 0, slice, lanes, laneLength, segmentLength, memoryBlocks, params.TimeCost, mode)
			} else {
				var wg sync.WaitGroup
				wg.Add(int(lanes))
				for l := uint32(0); l < lanes; l++ {
					lane := l
					go func() {
						defer wg.Done()
						argon2ProcessSegment(mem, pass, lane, slice, lanes, laneLength, segmentLength, memoryBlocks, params.TimeCost, mode)
					}()
				}
				wg.Wait()
			}
		}
	}

	finalBlock := mem[laneLength-1]
	for i := uint32(1); i < lanes; i++ {
		last := &mem[i*laneLength+laneLength-1]
		for k := range argon2BlockQWords {
			finalBlock[k] ^= last[k]
		}
	}

	argon2StoreBlock(rawBlock[:], &finalBlock)
	out := make([]byte, params.KeyLength)
	argon2HashPrime(out, rawBlock[:])

	clear(mem)
	clear(rawBlock[:])
	clear(seed[:])
	return out, nil
}

func argon2InitialHash(password, salt []byte, params Argon2Params, mode uint32) [64]byte {
	var d blake2bDigest
	d.size = 64
	d.Reset()

	var le [24]byte
	binary.LittleEndian.PutUint32(le[0:4], uint32(params.Threads))
	binary.LittleEndian.PutUint32(le[4:8], params.KeyLength)
	binary.LittleEndian.PutUint32(le[8:12], params.MemoryKiB)
	binary.LittleEndian.PutUint32(le[12:16], params.TimeCost)
	binary.LittleEndian.PutUint32(le[16:20], Argon2Version)
	binary.LittleEndian.PutUint32(le[20:24], mode)
	_, _ = d.Write(le[:])

	writeLenPrefixed := func(b []byte) {
		var l [4]byte
		binary.LittleEndian.PutUint32(l[:], uint32(len(b)))
		_, _ = d.Write(l[:])
		if len(b) > 0 {
			_, _ = d.Write(b)
		}
	}

	writeLenPrefixed(password)
	writeLenPrefixed(salt)
	writeLenPrefixed(params.Secret)
	writeLenPrefixed(params.AssociatedData)

	var out [64]byte
	d.finalizeSlice(out[:])
	return out
}

func argon2HashPrime(out, in []byte) {
	tau := len(out)
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(tau))

	if tau <= 64 {
		var d blake2bDigest
		d.size = tau
		d.Reset()
		_, _ = d.Write(lenBuf[:])
		_, _ = d.Write(in)
		d.finalizeSlice(out)
		return
	}

	var d blake2bDigest
	d.size = 64
	d.Reset()
	_, _ = d.Write(lenBuf[:])
	_, _ = d.Write(in)
	var v [64]byte
	d.finalizeSlice(v[:])
	copy(out[:32], v[:32])

	pos := 32
	remaining := tau - 32
	for remaining > 64 {
		v = sumBLAKE2b512(v[:])
		copy(out[pos:pos+32], v[:32])
		pos += 32
		remaining -= 32
	}

	d.size = remaining
	d.Reset()
	_, _ = d.Write(v[:])
	d.finalizeSlice(out[pos:])
}

func argon2LoadBlock(dst *argon2Block, src []byte) {
	for i := range argon2BlockQWords {
		dst[i] = binary.LittleEndian.Uint64(src[i*8 : (i+1)*8])
	}
}

func argon2StoreBlock(dst []byte, src *argon2Block) {
	for i := range argon2BlockQWords {
		binary.LittleEndian.PutUint64(dst[i*8:(i+1)*8], src[i])
	}
}

func argon2ProcessSegment(
	mem []argon2Block,
	pass, lane, slice, lanes, laneLength, segmentLength, memoryBlocks, timeCost, mode uint32,
) {
	dataIndependent := mode == argon2TypeI || (mode == argon2TypeID && pass == 0 && slice < 2)

	var inputBlock, addressBlock, zeroBlock argon2Block
	if dataIndependent {
		inputBlock[0] = uint64(pass)
		inputBlock[1] = uint64(lane)
		inputBlock[2] = uint64(slice)
		inputBlock[3] = uint64(memoryBlocks)
		inputBlock[4] = uint64(timeCost)
		inputBlock[5] = uint64(mode)
	}

	startIndex := uint32(0)
	if pass == 0 && slice == 0 {
		startIndex = 2
		if dataIndependent {
			inputBlock[6] = 1
			argon2GenerateAddresses(&addressBlock, &inputBlock, &zeroBlock)
		}
	}

	offset := lane*laneLength + slice*segmentLength + startIndex
	for idx := startIndex; idx < segmentLength; idx++ {
		if dataIndependent && idx%argon2BlockQWords == 0 {
			inputBlock[6]++
			argon2GenerateAddresses(&addressBlock, &inputBlock, &zeroBlock)
		}

		var prevOffset uint32
		if slice == 0 && idx == 0 {
			prevOffset = lane*laneLength + laneLength - 1
		} else {
			prevOffset = offset - 1
		}

		var pseudoRand uint64
		if dataIndependent {
			pseudoRand = addressBlock[idx%argon2BlockQWords]
		} else {
			pseudoRand = mem[prevOffset][0]
		}

		refLane := uint32(pseudoRand>>32) % lanes
		if pass == 0 && slice == 0 {
			refLane = lane
		}

		refIndex := argon2IndexAlpha(pass, lane, slice, lanes, idx, laneLength, segmentLength, uint32(pseudoRand), refLane == lane)
		refBlock := &mem[refLane*laneLength+refIndex]
		prevBlock := &mem[prevOffset]
		currBlock := &mem[offset]

		argon2CompressBlock(currBlock, prevBlock, refBlock, pass != 0)
		offset++
	}
}

func argon2GenerateAddresses(addressBlock, inputBlock, zeroBlock *argon2Block) {
	var tmp argon2Block
	argon2CompressBlock(&tmp, zeroBlock, inputBlock, false)
	argon2CompressBlock(addressBlock, zeroBlock, &tmp, false)
}

func argon2IndexAlpha(
	pass, lane, slice, lanes, index, laneLength, segmentLength, random uint32,
	sameLane bool,
) uint32 {
	var refAreaSize uint32
	if pass == 0 {
		if slice == 0 {
			refAreaSize = index - 1
		} else if sameLane {
			refAreaSize = slice*segmentLength + index - 1
		} else {
			refAreaSize = slice * segmentLength
			if index == 0 {
				refAreaSize--
			}
		}
	} else {
		if sameLane {
			refAreaSize = laneLength - segmentLength + index - 1
		} else {
			refAreaSize = laneLength - segmentLength
			if index == 0 {
				refAreaSize--
			}
		}
	}

	relPos := uint64(random)
	relPos = (relPos * relPos) >> 32
	relPos = uint64(refAreaSize) - 1 - ((uint64(refAreaSize) * relPos) >> 32)

	startPos := uint32(0)
	if pass != 0 && slice != argon2SyncPoints-1 {
		startPos = (slice + 1) * segmentLength
	}
	return (startPos + uint32(relPos)) % laneLength
}

func fBlaMka(x, y uint64) uint64 {
	m := uint64(uint32(x)) * uint64(uint32(y))
	return x + y + 2*m
}

func argon2GBlaMka(v *[16]uint64, a, b, c, d int) {
	v[a] = fBlaMka(v[a], v[b])
	v[d] = bits.RotateLeft64(v[d]^v[a], -32)
	v[c] = fBlaMka(v[c], v[d])
	v[b] = bits.RotateLeft64(v[b]^v[c], -24)
	v[a] = fBlaMka(v[a], v[b])
	v[d] = bits.RotateLeft64(v[d]^v[a], -16)
	v[c] = fBlaMka(v[c], v[d])
	v[b] = bits.RotateLeft64(v[b]^v[c], -63)
}

func argon2RoundP(v *[16]uint64) {
	argon2GBlaMka(v, 0, 4, 8, 12)
	argon2GBlaMka(v, 1, 5, 9, 13)
	argon2GBlaMka(v, 2, 6, 10, 14)
	argon2GBlaMka(v, 3, 7, 11, 15)
	argon2GBlaMka(v, 0, 5, 10, 15)
	argon2GBlaMka(v, 1, 6, 11, 12)
	argon2GBlaMka(v, 2, 7, 8, 13)
	argon2GBlaMka(v, 3, 4, 9, 14)
}

func argon2CompressBlock(curr, prev, ref *argon2Block, xor bool) {
	var r argon2Block
	var z argon2Block
	for i := range argon2BlockQWords {
		r[i] = prev[i] ^ ref[i]
		z[i] = r[i]
	}

	var v [16]uint64
	for row := range 8 {
		base := row * 16
		for k := range 16 {
			v[k] = z[base+k]
		}
		argon2RoundP(&v)
		for k := range 16 {
			z[base+k] = v[k]
		}
	}

	for col := range 8 {
		for row := range 8 {
			idx := row*16 + col*2
			v[row*2] = z[idx]
			v[row*2+1] = z[idx+1]
		}
		argon2RoundP(&v)
		for row := range 8 {
			idx := row*16 + col*2
			z[idx] = v[row*2]
			z[idx+1] = v[row*2+1]
		}
	}

	if xor {
		for i := range argon2BlockQWords {
			curr[i] ^= r[i] ^ z[i]
		}
	} else {
		for i := range argon2BlockQWords {
			curr[i] = r[i] ^ z[i]
		}
	}
}
