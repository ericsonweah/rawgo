package hash

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"sync"
)

// Argon2 variant identifiers and version (RFC 9106).
const (
	Argon2Version = 0x13 // v=19 (RFC 9106)

	argon2TypeD  uint32 = 0
	argon2TypeI  uint32 = 1
	argon2TypeID uint32 = 2

	argon2SyncPoints = 4
	argon2BlockQWords = 128 // 1024 bytes = 128 * uint64
)

// Argon2 safety and resource bounds.
const (
	MinArgon2TimeCost       uint32 = 1
	MaxArgon2TimeCost       uint32 = 64
	MinArgon2MemoryKiB      uint32 = 8
	MaxArgon2MemoryKiB      uint32 = 4 * 1024 * 1024 // 4 GiB upper cap
	MinArgon2Threads        uint8  = 1
	MaxArgon2Threads        uint8  = 64
	MinArgon2KeyLen         uint32 = 4
	MaxArgon2KeyLen         uint32 = 1024

	// OWASP / RFC 9106 practical defaults for Argon2id interactive logins.
	DefaultArgon2TimeCost  uint32 = 2
	DefaultArgon2MemoryKiB uint32 = 19 * 1024 // 19 MiB (OWASP minimum recommended tier)
	DefaultArgon2Threads   uint8  = 2
	DefaultArgon2KeyLen    uint32 = 32
)

// Argon2Params configures RFC 9106 Argon2id / Argon2i key derivation.
type Argon2Params struct {
	TimeCost       uint32 // t: number of passes (>= 1)
	MemoryKiB      uint32 // m: memory in KiB (>= 8 * Threads)
	Threads        uint8  // p: parallelism / lanes (1..64)
	KeyLength      uint32 // T: tag length in bytes (>= 4)
	Secret         []byte // K: optional secret key / pepper
	AssociatedData []byte // X: optional associated data
}

// DefaultArgon2Params returns balanced production defaults for Argon2id
// (t=2, m=19456 KiB [19 MiB], p=2, T=32 bytes).
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		TimeCost:  DefaultArgon2TimeCost,
		MemoryKiB: DefaultArgon2MemoryKiB,
		Threads:   DefaultArgon2Threads,
		KeyLength: DefaultArgon2KeyLen,
	}
}

// Validate checks that p satisfies RFC 9106 and resource-exhaustion bounds.
func (p Argon2Params) Validate() error {
	if p.Threads < MinArgon2Threads || p.Threads > MaxArgon2Threads {
		return fmt.Errorf("%w: Argon2 threads=%d must be between %d and %d",
			ErrUnsafeWorkFactor, p.Threads, MinArgon2Threads, MaxArgon2Threads)
	}
	if p.TimeCost < MinArgon2TimeCost || p.TimeCost > MaxArgon2TimeCost {
		return fmt.Errorf("%w: Argon2 time=%d must be between %d and %d",
			ErrUnsafeWorkFactor, p.TimeCost, MinArgon2TimeCost, MaxArgon2TimeCost)
	}
	minMem := uint32(8) * uint32(p.Threads)
	if p.MemoryKiB < minMem || p.MemoryKiB > MaxArgon2MemoryKiB {
		return fmt.Errorf("%w: Argon2 memory=%d KiB must be between %d and %d KiB",
			ErrUnsafeWorkFactor, p.MemoryKiB, minMem, MaxArgon2MemoryKiB)
	}
	if p.KeyLength < MinArgon2KeyLen || p.KeyLength > MaxArgon2KeyLen {
		return fmt.Errorf("%w: Argon2 keyLength=%d must be between %d and %d",
			ErrInvalidOutputLength, p.KeyLength, MinArgon2KeyLen, MaxArgon2KeyLen)
	}
	return nil
}

// Argon2idKey derives a cryptographic key of params.KeyLength bytes from password and salt
// using RFC 9106 Argon2id (hybrid data-independent + data-dependent memory-hard KDF).
func Argon2idKey(password, salt []byte, params Argon2Params) ([]byte, error) {
	return argon2Derive(password, salt, params, argon2TypeID)
}

// Argon2iKey derives a cryptographic key of params.KeyLength bytes from password and salt
// using RFC 9106 Argon2i (data-independent memory-hard KDF).
func Argon2iKey(password, salt []byte, params Argon2Params) ([]byte, error) {
	return argon2Derive(password, salt, params, argon2TypeI)
}

// Argon2dKey derives a cryptographic key of params.KeyLength bytes from password and salt
// using RFC 9106 Argon2d (data-dependent memory-hard KDF).
func Argon2dKey(password, salt []byte, params Argon2Params) ([]byte, error) {
	return argon2Derive(password, salt, params, argon2TypeD)
}

type argon2Block [argon2BlockQWords]uint64

func argon2Derive(password, salt []byte, params Argon2Params, mode uint32) ([]byte, error) {
	if len(salt) < 8 {
		return nil, fmt.Errorf("%w: Argon2 salt must be at least 8 bytes (got %d)", ErrInvalidKeyLength, len(salt))
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}

	lanes := uint32(params.Threads)
	h0 := argon2InitialHash(password, salt, params, mode)

	// m' = 4 * p * floor(m / (4 * p))
	segmentLength := params.MemoryKiB / (lanes * argon2SyncPoints)
	if segmentLength < 2 {
		segmentLength = 2
	}
	laneLength := segmentLength * argon2SyncPoints
	memoryBlocks := laneLength * lanes

	mem := make([]argon2Block, memoryBlocks)

	// Initialize B[i][0] and B[i][1] for each lane i.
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

	// Process passes and sync slices.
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

	// Final block C = XOR of last block of every lane.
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

	// Scrub sensitive state.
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

// argon2HashPrime implements H'(T, A) per RFC 9106 Section 3.3.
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
		v = SumBLAKE2b512(v[:])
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
	// Apply P row-wise (8 rows of 16 uint64s).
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

	// Apply P column-wise (8 columns of 8 128-bit registers = 16 uint64s).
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
