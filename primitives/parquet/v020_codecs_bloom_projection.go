package parquet

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"math"
	"math/bits"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/parquet.
const Version = "v0.2.0"

// ColFloat64 extends ColumnType with IEEE-754 64-bit floating-point support in v0.2.0.
const ColFloat64 ColumnType = "FLOAT64"

var (
	ErrInvalidBitWidth = errors.New("parquet: invalid bitWidth (must be in 0..32)")
	ErrValueOverflow   = errors.New("parquet: value exceeds specified bitWidth")
	ErrCorruptCodec    = errors.New("parquet: corrupt or truncated codec page")
	ErrUnknownColumn   = errors.New("parquet: unknown projected or predicate column")
)

// ============================================================================
// 1. Columnar Page Codecs (v0.2.0)
//    - Hybrid RLE / Bit-Packing (Repetition/Definition Levels & Dict Indices)
//    - DELTA_BINARY_PACKED (Miniblock Bitwidths + Frame-of-Reference MinDelta)
//    - BYTE_STREAM_SPLIT (IEEE-754 Float64 8-Lane Byte Transposition)
// ============================================================================

// EncodeRLEBitPackedHybrid encodes uint32 values (such as repetition/definition levels or
// low-bitwidth dictionary ordinals) using the Apache Parquet RLE / Bit-Packing Hybrid codec.
// Runs of >= 8 identical values use RLE headers `(runLen << 1) | 0`; variable runs use
// bit-packed groups of 8 values with headers `(numGroups << 1) | 1`.
func EncodeRLEBitPackedHybrid(vals []uint32, bitWidth int) ([]byte, error) {
	if bitWidth < 0 || bitWidth > 32 {
		return nil, ErrInvalidBitWidth
	}
	if len(vals) == 0 {
		return []byte{}, nil
	}
	if bitWidth == 0 {
		for _, v := range vals {
			if v != 0 {
				return nil, ErrValueOverflow
			}
		}
		var tmp [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(tmp[:], uint64(len(vals))<<1)
		out := make([]byte, n)
		copy(out, tmp[:n])
		return out, nil
	}

	var maxVal uint64
	if bitWidth == 32 {
		maxVal = math.MaxUint32
	} else {
		maxVal = (uint64(1) << uint(bitWidth)) - 1
	}
	for _, v := range vals {
		if uint64(v) > maxVal {
			return nil, ErrValueOverflow
		}
	}

	byteWidth := (bitWidth + 7) / 8
	var buf bytes.Buffer
	var varBuf [binary.MaxVarintLen64]byte

	writeRLERun := func(val uint32, length int) {
		hdr := (uint64(length) << 1) | 0
		n := binary.PutUvarint(varBuf[:], hdr)
		buf.Write(varBuf[:n])
		var vBytes [4]byte
		binary.LittleEndian.PutUint32(vBytes[:], val)
		buf.Write(vBytes[:byteWidth])
	}

	writeBitPackedGroups := func(slice []uint32) {
		if len(slice) == 0 {
			return
		}
		numGroups := (len(slice) + 7) / 8
		hdr := (uint64(numGroups) << 1) | 1
		n := binary.PutUvarint(varBuf[:], hdr)
		buf.Write(varBuf[:n])

		packedBytes := make([]byte, numGroups*bitWidth)
		bitPos := 0
		totalVals := numGroups * 8
		for idx := 0; idx < totalVals; idx++ {
			var v uint64
			if idx < len(slice) {
				v = uint64(slice[idx])
			}
			for b := 0; b < bitWidth; b++ {
				if (v & (uint64(1) << uint(b))) != 0 {
					packedBytes[bitPos>>3] |= 1 << uint(bitPos&7)
				}
				bitPos++
			}
		}
		buf.Write(packedBytes)
	}

	n := len(vals)
	var literalBuf []uint32
	i := 0
	for i < n {
		runVal := vals[i]
		runLen := 1
		for i+runLen < n && vals[i+runLen] == runVal {
			runLen++
		}
		if runLen >= 8 {
			// Intermediate bit-packed runs in Parquet RLE-Hybrid must contain an exact multiple of 8 values
			// (only the final bit-packed group at EOF may be zero-padded and truncated by `count`).
			if rem := len(literalBuf) % 8; rem != 0 {
				padNeeded := 8 - rem
				if runLen-padNeeded >= 8 {
					for k := 0; k < padNeeded; k++ {
						literalBuf = append(literalBuf, runVal)
					}
					i += padNeeded
					runLen -= padNeeded
				}
			}
			if len(literalBuf)%8 == 0 {
				if len(literalBuf) > 0 {
					writeBitPackedGroups(literalBuf)
					literalBuf = literalBuf[:0]
				}
				writeRLERun(runVal, runLen)
				i += runLen
				continue
			}
		}
		for k := 0; k < runLen; k++ {
			literalBuf = append(literalBuf, runVal)
		}
		i += runLen
		// Flush bit-packed literal buffer once we have a healthy multiple of 8 groups (e.g. 64 items)
		if len(literalBuf) >= 512 && len(literalBuf)%8 == 0 {
			writeBitPackedGroups(literalBuf)
			literalBuf = literalBuf[:0]
		}
	}
	if len(literalBuf) > 0 {
		writeBitPackedGroups(literalBuf)
	}
	return buf.Bytes(), nil
}

// DecodeRLEBitPackedHybrid decodes `count` uint32 values encoded with EncodeRLEBitPackedHybrid.
func DecodeRLEBitPackedHybrid(data []byte, bitWidth int, count int) ([]uint32, error) {
	if bitWidth < 0 || bitWidth > 32 {
		return nil, ErrInvalidBitWidth
	}
	if count < 0 {
		return nil, ErrCorruptCodec
	}
	if count == 0 {
		return nil, nil
	}
	if bitWidth == 0 {
		return make([]uint32, count), nil
	}

	byteWidth := (bitWidth + 7) / 8
	out := make([]uint32, 0, count)
	r := bytes.NewReader(data)

	for len(out) < count {
		hdr, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, ErrCorruptCodec
		}
		if (hdr & 1) == 0 {
			// RLE run
			runLen := int(hdr >> 1)
			if runLen <= 0 {
				return nil, ErrCorruptCodec
			}
			var vBytes [4]byte
			if _, err := r.Read(vBytes[:byteWidth]); err != nil {
				return nil, ErrCorruptCodec
			}
			val := binary.LittleEndian.Uint32(vBytes[:])
			take := runLen
			if len(out)+take > count {
				take = count - len(out)
			}
			for k := 0; k < take; k++ {
				out = append(out, val)
			}
		} else {
			// Bit-packed run of `numGroups * 8` values
			numGroups := int(hdr >> 1)
			if numGroups <= 0 {
				return nil, ErrCorruptCodec
			}
			nBytes := numGroups * bitWidth
			if r.Len() < nBytes {
				return nil, ErrCorruptCodec
			}
			packed := make([]byte, nBytes)
			if _, err := r.Read(packed); err != nil {
				return nil, ErrCorruptCodec
			}
			totalVals := numGroups * 8
			bitPos := 0
			for idx := 0; idx < totalVals; idx++ {
				if len(out) >= count {
					break
				}
				var v uint32
				for b := 0; b < bitWidth; b++ {
					if (packed[bitPos>>3] & (1 << uint(bitPos&7))) != 0 {
						v |= uint32(1) << uint(b)
					}
					bitPos++
				}
				out = append(out, v)
			}
		}
	}
	return out, nil
}

const (
	deltaBlockSize      = 128
	deltaMiniblockCount = 4
	deltaMiniblockSize  = deltaBlockSize / deltaMiniblockCount // 32 values per miniblock
)

// EncodeDeltaBinaryPackedInt64 encodes int64 values using Apache Parquet DELTA_BINARY_PACKED:
// 128-value blocks partitioned into 4 × 32-value miniblocks with per-block frame-of-reference
// minDelta (ZigZag varint) and per-miniblock bitwidths.
func EncodeDeltaBinaryPackedInt64(vals []int64) []byte {
	var buf bytes.Buffer
	var varBuf [binary.MaxVarintLen64]byte

	n := binary.PutUvarint(varBuf[:], deltaBlockSize)
	buf.Write(varBuf[:n])
	n = binary.PutUvarint(varBuf[:], deltaMiniblockCount)
	buf.Write(varBuf[:n])
	n = binary.PutUvarint(varBuf[:], uint64(len(vals)))
	buf.Write(varBuf[:n])

	if len(vals) == 0 {
		return buf.Bytes()
	}

	n = binary.PutVarint(varBuf[:], vals[0])
	buf.Write(varBuf[:n])
	if len(vals) == 1 {
		return buf.Bytes()
	}

	totalDeltas := len(vals) - 1
	var deltas [deltaBlockSize]int64
	var residuals [deltaBlockSize]uint64
	var bitWidths [deltaMiniblockCount]byte

	for pos := 0; pos < totalDeltas; pos += deltaBlockSize {
		rem := totalDeltas - pos
		if rem > deltaBlockSize {
			rem = deltaBlockSize
		}

		minDelta := int64(uint64(vals[pos+1]) - uint64(vals[pos]))
		for i := 0; i < rem; i++ {
			d := int64(uint64(vals[pos+1+i]) - uint64(vals[pos+i]))
			deltas[i] = d
			if d < minDelta {
				minDelta = d
			}
		}
		for i := rem; i < deltaBlockSize; i++ {
			deltas[i] = minDelta
		}

		n = binary.PutVarint(varBuf[:], minDelta)
		buf.Write(varBuf[:n])

		for m := 0; m < deltaMiniblockCount; m++ {
			base := m * deltaMiniblockSize
			if base >= rem {
				bitWidths[m] = 0
				continue
			}
			maxBW := 0
			for k := 0; k < deltaMiniblockSize; k++ {
				res := uint64(deltas[base+k]) - uint64(minDelta)
				residuals[base+k] = res
				bw := bits.Len64(res)
				if bw > maxBW {
					maxBW = bw
				}
			}
			bitWidths[m] = byte(maxBW)
		}
		buf.Write(bitWidths[:])

		for m := 0; m < deltaMiniblockCount; m++ {
			base := m * deltaMiniblockSize
			if base >= rem {
				break
			}
			bw := int(bitWidths[m])
			if bw == 0 {
				continue
			}
			// 32 residuals * bw bits = 4 * bw bytes exact
			mbBytes := make([]byte, 4*bw)
			bitPos := 0
			for k := 0; k < deltaMiniblockSize; k++ {
				rv := residuals[base+k]
				for b := 0; b < bw; b++ {
					if (rv & (uint64(1) << uint(b))) != 0 {
						mbBytes[bitPos>>3] |= 1 << uint(bitPos&7)
					}
					bitPos++
				}
			}
			buf.Write(mbBytes)
		}
	}

	return buf.Bytes()
}

// DecodeDeltaBinaryPackedInt64 decompresses an int64 slice encoded with EncodeDeltaBinaryPackedInt64.
func DecodeDeltaBinaryPackedInt64(data []byte) ([]int64, error) {
	r := bytes.NewReader(data)
	blockSz, err := binary.ReadUvarint(r)
	if err != nil || blockSz == 0 || blockSz%128 != 0 {
		return nil, ErrCorruptCodec
	}
	mbCount, err := binary.ReadUvarint(r)
	if err != nil || mbCount == 0 || blockSz%mbCount != 0 {
		return nil, ErrCorruptCodec
	}
	mbSize := int(blockSz / mbCount)
	if mbSize%8 != 0 {
		return nil, ErrCorruptCodec
	}

	totalCountU64, err := binary.ReadUvarint(r)
	if err != nil || totalCountU64 > uint64(1<<28) {
		return nil, ErrCorruptCodec
	}
	totalCount := int(totalCountU64)
	if totalCount == 0 {
		return nil, nil
	}

	firstVal, err := binary.ReadVarint(r)
	if err != nil {
		return nil, ErrCorruptCodec
	}
	out := make([]int64, totalCount)
	out[0] = firstVal
	if totalCount == 1 {
		return out, nil
	}

	outIdx := 1
	prev := firstVal
	bitWidths := make([]byte, int(mbCount))

	for outIdx < totalCount {
		minDelta, err := binary.ReadVarint(r)
		if err != nil {
			return nil, ErrCorruptCodec
		}
		if _, err := r.Read(bitWidths); err != nil {
			return nil, ErrCorruptCodec
		}

		for m := 0; m < int(mbCount) && outIdx < totalCount; m++ {
			bw := int(bitWidths[m])
			if bw > 64 {
				return nil, ErrCorruptCodec
			}
			if bw == 0 {
				for k := 0; k < mbSize && outIdx < totalCount; k++ {
					prev = int64(uint64(prev) + uint64(minDelta))
					out[outIdx] = prev
					outIdx++
				}
				continue
			}
			nBytes := (mbSize * bw) / 8
			if r.Len() < nBytes {
				return nil, ErrCorruptCodec
			}
			mbBytes := make([]byte, nBytes)
			if _, err := r.Read(mbBytes); err != nil {
				return nil, ErrCorruptCodec
			}
			bitPos := 0
			for k := 0; k < mbSize; k++ {
				var rv uint64
				for b := 0; b < bw; b++ {
					if (mbBytes[bitPos>>3] & (1 << uint(bitPos&7))) != 0 {
						rv |= uint64(1) << uint(b)
					}
					bitPos++
				}
				if outIdx < totalCount {
					delta := int64(uint64(minDelta) + rv)
					prev = int64(uint64(prev) + uint64(delta))
					out[outIdx] = prev
					outIdx++
				}
			}
		}
	}
	return out, nil
}

// EncodeByteStreamSplitFloat64 encodes IEEE-754 float64 values using Apache Parquet BYTE_STREAM_SPLIT:
// transposes N × 8-byte little-endian IEEE-754 floats into 8 contiguous N-byte streams by byte position.
func EncodeByteStreamSplitFloat64(vals []float64) []byte {
	n := len(vals)
	if n == 0 {
		return nil
	}
	out := make([]byte, n*8)
	l0 := out[0*n : 1*n]
	l1 := out[1*n : 2*n]
	l2 := out[2*n : 3*n]
	l3 := out[3*n : 4*n]
	l4 := out[4*n : 5*n]
	l5 := out[5*n : 6*n]
	l6 := out[6*n : 7*n]
	l7 := out[7*n : 8*n]

	for i, f := range vals {
		u := math.Float64bits(f)
		l0[i] = byte(u)
		l1[i] = byte(u >> 8)
		l2[i] = byte(u >> 16)
		l3[i] = byte(u >> 24)
		l4[i] = byte(u >> 32)
		l5[i] = byte(u >> 40)
		l6[i] = byte(u >> 48)
		l7[i] = byte(u >> 56)
	}
	return out
}

// DecodeByteStreamSplitFloat64 reconstructs IEEE-754 float64 values from a BYTE_STREAM_SPLIT payload.
func DecodeByteStreamSplitFloat64(data []byte) ([]float64, error) {
	if len(data) == 0 {
		return nil, nil
	}
	if len(data)%8 != 0 {
		return nil, ErrCorruptCodec
	}
	n := len(data) / 8
	out := make([]float64, n)
	l0 := data[0*n : 1*n]
	l1 := data[1*n : 2*n]
	l2 := data[2*n : 3*n]
	l3 := data[3*n : 4*n]
	l4 := data[4*n : 5*n]
	l5 := data[5*n : 6*n]
	l6 := data[6*n : 7*n]
	l7 := data[7*n : 8*n]

	for i := 0; i < n; i++ {
		u := uint64(l0[i]) |
			(uint64(l1[i]) << 8) |
			(uint64(l2[i]) << 16) |
			(uint64(l3[i]) << 24) |
			(uint64(l4[i]) << 32) |
			(uint64(l5[i]) << 40) |
			(uint64(l6[i]) << 48) |
			(uint64(l7[i]) << 56)
		out[i] = math.Float64frombits(u)
	}
	return out, nil
}

// packByteStreamRLE compresses repeated byte runs produced by BYTE_STREAM_SPLIT (such as sign/exponent lanes).
func packByteStreamRLE(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	var buf bytes.Buffer
	var varBuf [binary.MaxVarintLen64]byte
	n := len(src)
	i := 0
	for i < n {
		b := src[i]
		run := 1
		for i+run < n && src[i+run] == b {
			run++
		}
		if run >= 4 {
			m := binary.PutUvarint(varBuf[:], (uint64(run)<<1)|0)
			buf.Write(varBuf[:m])
			buf.WriteByte(b)
			i += run
			continue
		}
		litStart := i
		for i < n {
			remRun := 1
			for i+remRun < n && src[i+remRun] == src[i] {
				remRun++
			}
			if remRun >= 4 {
				break
			}
			i += remRun
		}
		litLen := i - litStart
		m := binary.PutUvarint(varBuf[:], (uint64(litLen)<<1)|1)
		buf.Write(varBuf[:m])
		buf.Write(src[litStart:i])
	}
	return buf.Bytes()
}

func unpackByteStreamRLE(data []byte, expectedLen int) ([]byte, error) {
	if expectedLen == 0 {
		return nil, nil
	}
	out := make([]byte, 0, expectedLen)
	r := bytes.NewReader(data)
	for len(out) < expectedLen {
		hdr, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, ErrCorruptCodec
		}
		length := int(hdr >> 1)
		if length <= 0 || len(out)+length > expectedLen {
			return nil, ErrCorruptCodec
		}
		if (hdr & 1) == 0 {
			b, err := r.ReadByte()
			if err != nil {
				return nil, ErrCorruptCodec
			}
			for k := 0; k < length; k++ {
				out = append(out, b)
			}
		} else {
			if r.Len() < length {
				return nil, ErrCorruptCodec
			}
			start := len(out)
			out = out[:start+length]
			if _, err := r.Read(out[start : start+length]); err != nil {
				return nil, ErrCorruptCodec
			}
		}
	}
	return out, nil
}

// ============================================================================
// 2. Pure-Go xxHash64 & Parquet Split-Block Bloom Filter (8 × 32-bit Words)
// ============================================================================

const (
	xxPrime64_1 uint64 = 0x9E3779B185EBCA87
	xxPrime64_2 uint64 = 0xC2B2AE3D27D4EB4F
	xxPrime64_3 uint64 = 0x165667B19E3779F9
	xxPrime64_4 uint64 = 0x85EBCA77C2B2AE63
	xxPrime64_5 uint64 = 0x27D4EB2F165667C5
)

func xxRound64(acc, input uint64) uint64 {
	acc += input * xxPrime64_2
	acc = bits.RotateLeft64(acc, 31)
	acc *= xxPrime64_1
	return acc
}

func xxMergeRound64(acc, val uint64) uint64 {
	val = xxRound64(0, val)
	acc ^= val
	acc = acc*xxPrime64_1 + xxPrime64_4
	return acc
}

// XXHash64 computes the official 64-bit xxHash digest of data with seed in pure Go.
func XXHash64(data []byte, seed uint64) uint64 {
	n := len(data)
	var h64 uint64
	p := 0

	if n >= 32 {
		v1 := seed + xxPrime64_1 + xxPrime64_2
		v2 := seed + xxPrime64_2
		v3 := seed
		v4 := seed - xxPrime64_1
		limit := n - 32
		for p <= limit {
			v1 = xxRound64(v1, binary.LittleEndian.Uint64(data[p:p+8]))
			v2 = xxRound64(v2, binary.LittleEndian.Uint64(data[p+8:p+16]))
			v3 = xxRound64(v3, binary.LittleEndian.Uint64(data[p+16:p+24]))
			v4 = xxRound64(v4, binary.LittleEndian.Uint64(data[p+24:p+32]))
			p += 32
		}
		h64 = bits.RotateLeft64(v1, 1) +
			bits.RotateLeft64(v2, 7) +
			bits.RotateLeft64(v3, 12) +
			bits.RotateLeft64(v4, 18)
		h64 = xxMergeRound64(h64, v1)
		h64 = xxMergeRound64(h64, v2)
		h64 = xxMergeRound64(h64, v3)
		h64 = xxMergeRound64(h64, v4)
	} else {
		h64 = seed + xxPrime64_5
	}

	h64 += uint64(n)

	for p+8 <= n {
		k1 := xxRound64(0, binary.LittleEndian.Uint64(data[p:p+8]))
		h64 ^= k1
		h64 = bits.RotateLeft64(h64, 27)*xxPrime64_1 + xxPrime64_4
		p += 8
	}
	if p+4 <= n {
		h64 ^= uint64(binary.LittleEndian.Uint32(data[p:p+4])) * xxPrime64_1
		h64 = bits.RotateLeft64(h64, 23)*xxPrime64_2 + xxPrime64_3
		p += 4
	}
	for p < n {
		h64 ^= uint64(data[p]) * xxPrime64_5
		h64 = bits.RotateLeft64(h64, 11) * xxPrime64_1
		p++
	}

	h64 ^= h64 >> 33
	h64 *= xxPrime64_2
	h64 ^= h64 >> 29
	h64 *= xxPrime64_3
	h64 ^= h64 >> 32
	return h64
}

// Official Apache Parquet Split-Block Bloom Filter 8-lane odd multipliers.
var parquetBloomSalt = [8]uint32{
	0x47b6137b,
	0x44974d91,
	0x8824ad5b,
	0xa2b7289d,
	0x705495c7,
	0x2df1424b,
	0x9efc4947,
	0x5c6bfb31,
}

// SplitBlockBloomFilter implements the Apache Parquet 256-bit Split-Block Bloom Filter
// (each block is 8 × uint32 = 32 bytes) using pure-Go XXHash64.
type SplitBlockBloomFilter struct {
	blocks [][8]uint32
}

// NewSplitBlockBloomFilter allocates a Parquet Split-Block Bloom Filter sized for expectedNDV
// distinct items at target false-positive probability fpp (defaults to 0.01 if out of (0, 1)).
func NewSplitBlockBloomFilter(expectedNDV int, fpp float64) *SplitBlockBloomFilter {
	if expectedNDV < 1 {
		expectedNDV = 1
	}
	if fpp <= 0 || fpp >= 1 {
		fpp = 0.01
	}
	// Optimal SBBF sizing (~ -8 * n / ln(1 - fpp^(1/8)) bits), minimum 1 block (256 bits), power-of-two blocks.
	denom := -math.Log(1.0 - math.Pow(fpp, 1.0/8.0))
	numBits := float64(expectedNDV) * 8.0 / denom
	minBlocks := int(math.Ceil(numBits / 256.0))
	if minBlocks < 1 {
		minBlocks = 1
	}
	pow2Blocks := 1
	for pow2Blocks < minBlocks && pow2Blocks < (1<<20) {
		pow2Blocks <<= 1
	}
	return &SplitBlockBloomFilter{
		blocks: make([][8]uint32, pow2Blocks),
	}
}

func canonicalFloat64ParquetBits(f float64) uint64 {
	if f == 0 {
		return 0 // +0.0 and -0.0 hash identically
	}
	if math.IsNaN(f) {
		return 0x7ff8000000000001
	}
	return math.Float64bits(f)
}

func hashInt64XX(v int64) uint64 {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(v))
	return XXHash64(b[:], 0)
}

func hashFloat64XX(v float64) uint64 {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], canonicalFloat64ParquetBits(v))
	return XXHash64(b[:], 0)
}

// NumBlocks returns the number of 256-bit (32-byte) blocks in the filter.
func (bf *SplitBlockBloomFilter) NumBlocks() int {
	if bf == nil {
		return 0
	}
	return len(bf.blocks)
}

// InsertHash inserts a 64-bit xxHash digest into the Split-Block Bloom Filter.
func (bf *SplitBlockBloomFilter) InsertHash(h uint64) {
	if bf == nil || len(bf.blocks) == 0 {
		return
	}
	nb := uint64(len(bf.blocks))
	blockIdx := int((uint64(uint32(h>>32)) * nb) >> 32)
	key := uint32(h)
	blk := &bf.blocks[blockIdx]
	for i := 0; i < 8; i++ {
		bit := (key * parquetBloomSalt[i]) >> 27
		blk[i] |= uint32(1) << bit
	}
}

// MayContainHash tests whether a 64-bit xxHash digest may be present in the filter.
func (bf *SplitBlockBloomFilter) MayContainHash(h uint64) bool {
	if bf == nil || len(bf.blocks) == 0 {
		return false
	}
	nb := uint64(len(bf.blocks))
	blockIdx := int((uint64(uint32(h>>32)) * nb) >> 32)
	key := uint32(h)
	blk := &bf.blocks[blockIdx]
	for i := 0; i < 8; i++ {
		bit := (key * parquetBloomSalt[i]) >> 27
		if (blk[i] & (uint32(1) << bit)) == 0 {
			return false
		}
	}
	return true
}

// InsertBytes hashes v with XXHash64(seed=0) and inserts it into the filter.
func (bf *SplitBlockBloomFilter) InsertBytes(v []byte) {
	bf.InsertHash(XXHash64(v, 0))
}

// MayContainBytes reports whether v may be present in the filter.
func (bf *SplitBlockBloomFilter) MayContainBytes(v []byte) bool {
	return bf.MayContainHash(XXHash64(v, 0))
}

// InsertInt64 inserts an int64 value into the filter.
func (bf *SplitBlockBloomFilter) InsertInt64(v int64) {
	bf.InsertHash(hashInt64XX(v))
}

// MayContainInt64 reports whether v may be present in the filter.
func (bf *SplitBlockBloomFilter) MayContainInt64(v int64) bool {
	return bf.MayContainHash(hashInt64XX(v))
}

// InsertFloat64 inserts a float64 value into the filter.
func (bf *SplitBlockBloomFilter) InsertFloat64(v float64) {
	bf.InsertHash(hashFloat64XX(v))
}

// MayContainFloat64 reports whether v may be present in the filter.
func (bf *SplitBlockBloomFilter) MayContainFloat64(v float64) bool {
	return bf.MayContainHash(hashFloat64XX(v))
}

// InsertString inserts a string value into the filter.
func (bf *SplitBlockBloomFilter) InsertString(v string) {
	bf.InsertHash(XXHash64([]byte(v), 0))
}

// MayContainString reports whether v may be present in the filter.
func (bf *SplitBlockBloomFilter) MayContainString(v string) bool {
	return bf.MayContainHash(XXHash64([]byte(v), 0))
}

// MarshalBinary serializes the Split-Block Bloom Filter (`numBlocks * 32` little-endian bytes).
func (bf *SplitBlockBloomFilter) MarshalBinary() ([]byte, error) {
	if bf == nil || len(bf.blocks) == 0 {
		return nil, nil
	}
	out := make([]byte, len(bf.blocks)*32)
	for bIdx, blk := range bf.blocks {
		base := bIdx * 32
		for w := 0; w < 8; w++ {
			binary.LittleEndian.PutUint32(out[base+w*4:base+w*4+4], blk[w])
		}
	}
	return out, nil
}

// UnmarshalBinary reconstructs a Split-Block Bloom Filter from raw 32-byte blocks.
func (bf *SplitBlockBloomFilter) UnmarshalBinary(data []byte) error {
	if bf == nil || len(data) == 0 || len(data)%32 != 0 {
		return ErrCorruptCodec
	}
	nb := len(data) / 32
	blocks := make([][8]uint32, nb)
	for bIdx := 0; bIdx < nb; bIdx++ {
		base := bIdx * 32
		for w := 0; w < 8; w++ {
			blocks[bIdx][w] = binary.LittleEndian.Uint32(data[base+w*4 : base+w*4+4])
		}
	}
	bf.blocks = blocks
	return nil
}

// ============================================================================
// 3. ColumnarTableWriter & ColumnarTableScanner (v0.2.0)
//    - Supports int64, float64, string + Nullable DefinitionLevels
//    - Per-(RowGroup, Column) ZoneMap + SplitBlockBloomFilter Pruning
//    - Column Projection Pushdown (ProjectedColumns skips unrequested chunks)
//    - Detailed ScanStats (TotalRowGroups, ZoneMapPruned, BloomPruned, BytesRead, BytesSkipped)
// ============================================================================

const rgpqV2Magic = "RGP2"

// ExtendedZoneMap stores typed min/max and null statistics for v0.2.0 column chunks.
type ExtendedZoneMap struct {
	HasNonNull bool    `json:"has_non_null"`
	NullCount  int     `json:"null_count,omitempty"`
	MinInt     int64   `json:"min_int,omitempty"`
	MaxInt     int64   `json:"max_int,omitempty"`
	MinFloat   float64 `json:"min_float,omitempty"`
	MaxFloat   float64 `json:"max_float,omitempty"`
	MinStr     string  `json:"min_str,omitempty"`
	MaxStr     string  `json:"max_str,omitempty"`
}

// ColumnChunkMetaV2 describes a v0.2.0 column chunk with optional definition levels and SBBF offset.
type ColumnChunkMetaV2 struct {
	Name        string          `json:"name"`
	Type        ColumnType      `json:"type"`
	Encoding    string          `json:"encoding"`
	Nullable    bool            `json:"nullable,omitempty"`
	NonNullRows int             `json:"non_null_rows"`
	DataOffset  int             `json:"data_offset"`
	DataLength  int             `json:"data_length"`
	DefOffset   int             `json:"def_offset,omitempty"`
	DefLength   int             `json:"def_length,omitempty"`
	BloomOffset int             `json:"bloom_offset,omitempty"`
	BloomLength int             `json:"bloom_length,omitempty"`
	Zone        ExtendedZoneMap `json:"zone"`
}

// RowGroupMetaV2 describes a horizontal partition of rows in a v0.2.0 columnar table.
type RowGroupMetaV2 struct {
	NumRows int                 `json:"num_rows"`
	Columns []ColumnChunkMetaV2 `json:"columns"`
}

// FileFooterV2 is serialized at the tail of a v0.2.0 RGP2 columnar table file.
type FileFooterV2 struct {
	Version   string           `json:"version"`
	Schema    []ColumnSchema   `json:"schema"`
	RowGroups []RowGroupMetaV2 `json:"row_groups"`
}

// ColumnarRowGroupBatch supplies column slices and optional nullable DefinitionLevels (0=NULL, 1=valid)
// for one horizontal RowGroup written to ColumnarTableWriter.
type ColumnarRowGroupBatch struct {
	NumRows          int
	Int64Cols        map[string][]int64
	Float64Cols      map[string][]float64
	StringCols       map[string][]string
	DefinitionLevels map[string][]uint32
}

// ColumnarTableWriter writes v0.2.0 columnar files with DELTA_BINARY_PACKED int64 pages,
// BYTE_STREAM_SPLIT float64 pages, Hybrid RLE/Bit-Packed dictionary strings & definition levels,
// ZoneMaps, and per-(row_group, column) SplitBlockBloomFilters.
type ColumnarTableWriter struct {
	schema   []ColumnSchema
	bloomFPP float64
	buf      bytes.Buffer
	footer   FileFooterV2
}

// NewColumnarTableWriter creates a v0.2.0 ColumnarTableWriter for schema.
func NewColumnarTableWriter(schema []ColumnSchema) *ColumnarTableWriter {
	w := &ColumnarTableWriter{
		schema:   schema,
		bloomFPP: 0.01,
		footer: FileFooterV2{
			Version: Version,
			Schema:  schema,
		},
	}
	w.buf.WriteString(rgpqV2Magic)
	return w
}

// SetBloomFPP configures the target false-positive probability for per-chunk SplitBlockBloomFilters.
func (w *ColumnarTableWriter) SetBloomFPP(fpp float64) {
	if fpp > 0 && fpp < 1 {
		w.bloomFPP = fpp
	}
}

func encodeDictRLEHybridStrings(vals []string) ([]byte, error) {
	if len(vals) == 0 {
		return nil, nil
	}
	dictMap := make(map[string]uint32, 64)
	var dict []string
	ordinals := make([]uint32, len(vals))
	for i, s := range vals {
		idx, ok := dictMap[s]
		if !ok {
			idx = uint32(len(dict))
			dictMap[s] = idx
			dict = append(dict, s)
		}
		ordinals[i] = idx
	}

	bw := 0
	if len(dict) > 1 {
		bw = bits.Len(uint(len(dict) - 1))
	}
	rleBytes, err := EncodeRLEBitPackedHybrid(ordinals, bw)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], uint64(len(dict)))
	buf.Write(tmp[:n])
	for _, entry := range dict {
		n = binary.PutUvarint(tmp[:], uint64(len(entry)))
		buf.Write(tmp[:n])
		buf.WriteString(entry)
	}
	buf.WriteByte(byte(bw))
	n = binary.PutUvarint(tmp[:], uint64(len(rleBytes)))
	buf.Write(tmp[:n])
	buf.Write(rleBytes)
	return buf.Bytes(), nil
}

func decodeDictRLEHybridStrings(data []byte, count int) ([]string, error) {
	if count == 0 {
		return nil, nil
	}
	r := bytes.NewReader(data)
	dictLen, err := binary.ReadUvarint(r)
	if err != nil || dictLen == 0 || dictLen > uint64(count) {
		return nil, ErrCorruptCodec
	}
	dict := make([]string, dictLen)
	for i := uint64(0); i < dictLen; i++ {
		sLen, err := binary.ReadUvarint(r)
		if err != nil || uint64(r.Len()) < sLen {
			return nil, ErrCorruptCodec
		}
		b := make([]byte, sLen)
		if _, err := r.Read(b); err != nil {
			return nil, ErrCorruptCodec
		}
		dict[i] = string(b)
	}
	bwByte, err := r.ReadByte()
	if err != nil {
		return nil, ErrCorruptCodec
	}
	rleLen, err := binary.ReadUvarint(r)
	if err != nil || uint64(r.Len()) < rleLen {
		return nil, ErrCorruptCodec
	}
	rlePayload := make([]byte, rleLen)
	if _, err := r.Read(rlePayload); err != nil {
		return nil, ErrCorruptCodec
	}
	ordinals, err := DecodeRLEBitPackedHybrid(rlePayload, int(bwByte), count)
	if err != nil {
		return nil, err
	}
	out := make([]string, count)
	for i, ord := range ordinals {
		if uint64(ord) >= dictLen {
			return nil, ErrCorruptCodec
		}
		out[i] = dict[ord]
	}
	return out, nil
}

// WriteRowGroup encodes and appends a batch of rows (including optional nullable DefinitionLevels)
// along with per-column ZoneMaps and SplitBlockBloomFilters.
func (w *ColumnarTableWriter) WriteRowGroup(batch ColumnarRowGroupBatch) error {
	numRows := batch.NumRows
	if numRows <= 0 {
		return nil
	}
	var rg RowGroupMetaV2
	rg.NumRows = numRows

	for _, col := range w.schema {
		var defLevels []uint32
		hasDef := false
		nonNullTarget := numRows
		if batch.DefinitionLevels != nil {
			if dl, ok := batch.DefinitionLevels[col.Name]; ok && dl != nil {
				if len(dl) != numRows {
					return ErrSchemaMismatch
				}
				hasDef = true
				defLevels = dl
				nonNullTarget = 0
				for _, lv := range dl {
					if lv > 1 {
						return ErrValueOverflow
					}
					if lv == 1 {
						nonNullTarget++
					}
				}
			}
		}

		var defOff, defLen int
		if hasDef {
			encDef, err := EncodeRLEBitPackedHybrid(defLevels, 1)
			if err != nil {
				return err
			}
			defOff = w.buf.Len()
			w.buf.Write(encDef)
			defLen = len(encDef)
		}

		meta := ColumnChunkMetaV2{
			Name:        col.Name,
			Type:        col.Type,
			Nullable:    hasDef,
			NonNullRows: nonNullTarget,
			DefOffset:   defOff,
			DefLength:   defLen,
			Zone: ExtendedZoneMap{
				HasNonNull: nonNullTarget > 0,
				NullCount:  numRows - nonNullTarget,
			},
		}

		switch col.Type {
		case ColInt64:
			rawVals := batch.Int64Cols[col.Name]
			var nonNull []int64
			if !hasDef {
				if len(rawVals) != numRows {
					return ErrSchemaMismatch
				}
				nonNull = rawVals
			} else if len(rawVals) == numRows {
				nonNull = make([]int64, 0, nonNullTarget)
				for r := 0; r < numRows; r++ {
					if defLevels[r] == 1 {
						nonNull = append(nonNull, rawVals[r])
					}
				}
			} else if len(rawVals) == nonNullTarget {
				nonNull = rawVals
			} else {
				return ErrSchemaMismatch
			}

			meta.Encoding = "DELTA_BINARY_PACKED"
			if len(nonNull) > 0 {
				minV, maxV := nonNull[0], nonNull[0]
				bf := NewSplitBlockBloomFilter(len(nonNull), w.bloomFPP)
				for _, v := range nonNull {
					if v < minV {
						minV = v
					}
					if v > maxV {
						maxV = v
					}
					bf.InsertInt64(v)
				}
				meta.Zone.MinInt = minV
				meta.Zone.MaxInt = maxV

				encData := EncodeDeltaBinaryPackedInt64(nonNull)
				meta.DataOffset = w.buf.Len()
				w.buf.Write(encData)
				meta.DataLength = len(encData)

				bfBytes, err := bf.MarshalBinary()
				if err != nil {
					return err
				}
				meta.BloomOffset = w.buf.Len()
				w.buf.Write(bfBytes)
				meta.BloomLength = len(bfBytes)
			}

		case ColFloat64:
			rawVals := batch.Float64Cols[col.Name]
			var nonNull []float64
			if !hasDef {
				if len(rawVals) != numRows {
					return ErrSchemaMismatch
				}
				nonNull = rawVals
			} else if len(rawVals) == numRows {
				nonNull = make([]float64, 0, nonNullTarget)
				for r := 0; r < numRows; r++ {
					if defLevels[r] == 1 {
						nonNull = append(nonNull, rawVals[r])
					}
				}
			} else if len(rawVals) == nonNullTarget {
				nonNull = rawVals
			} else {
				return ErrSchemaMismatch
			}

			meta.Encoding = "BYTE_STREAM_SPLIT"
			if len(nonNull) > 0 {
				minF, maxF := nonNull[0], nonNull[0]
				bf := NewSplitBlockBloomFilter(len(nonNull), w.bloomFPP)
				for _, v := range nonNull {
					if v < minF {
						minF = v
					}
					if v > maxF {
						maxF = v
					}
					bf.InsertFloat64(v)
				}
				meta.Zone.MinFloat = minF
				meta.Zone.MaxFloat = maxF

				transposed := EncodeByteStreamSplitFloat64(nonNull)
				encData := packByteStreamRLE(transposed)
				meta.DataOffset = w.buf.Len()
				w.buf.Write(encData)
				meta.DataLength = len(encData)

				bfBytes, err := bf.MarshalBinary()
				if err != nil {
					return err
				}
				meta.BloomOffset = w.buf.Len()
				w.buf.Write(bfBytes)
				meta.BloomLength = len(bfBytes)
			}

		case ColString:
			rawVals := batch.StringCols[col.Name]
			var nonNull []string
			if !hasDef {
				if len(rawVals) != numRows {
					return ErrSchemaMismatch
				}
				nonNull = rawVals
			} else if len(rawVals) == numRows {
				nonNull = make([]string, 0, nonNullTarget)
				for r := 0; r < numRows; r++ {
					if defLevels[r] == 1 {
						nonNull = append(nonNull, rawVals[r])
					}
				}
			} else if len(rawVals) == nonNullTarget {
				nonNull = rawVals
			} else {
				return ErrSchemaMismatch
			}

			meta.Encoding = "RLE_DICTIONARY"
			if len(nonNull) > 0 {
				minS, maxS := nonNull[0], nonNull[0]
				bf := NewSplitBlockBloomFilter(len(nonNull), w.bloomFPP)
				for _, s := range nonNull {
					if s < minS {
						minS = s
					}
					if s > maxS {
						maxS = s
					}
					bf.InsertString(s)
				}
				meta.Zone.MinStr = minS
				meta.Zone.MaxStr = maxS

				encData, err := encodeDictRLEHybridStrings(nonNull)
				if err != nil {
					return err
				}
				meta.DataOffset = w.buf.Len()
				w.buf.Write(encData)
				meta.DataLength = len(encData)

				bfBytes, err := bf.MarshalBinary()
				if err != nil {
					return err
				}
				meta.BloomOffset = w.buf.Len()
				w.buf.Write(bfBytes)
				meta.BloomLength = len(bfBytes)
			}

		default:
			return ErrSchemaMismatch
		}

		rg.Columns = append(rg.Columns, meta)
	}

	w.footer.RowGroups = append(w.footer.RowGroups, rg)
	return nil
}

// Bytes finalizes the v0.2.0 columnar file with JSON FileFooterV2, 4-byte footer length,
// 4-byte IEEE CRC32 checksum, and trailing "RGP2" magic.
func (w *ColumnarTableWriter) Bytes() ([]byte, error) {
	footerBytes, err := json.Marshal(w.footer)
	if err != nil {
		return nil, err
	}
	out := make([]byte, w.buf.Len(), w.buf.Len()+len(footerBytes)+12)
	copy(out, w.buf.Bytes())
	out = append(out, footerBytes...)

	var tail [12]byte
	binary.LittleEndian.PutUint32(tail[0:4], uint32(len(footerBytes)))
	binary.LittleEndian.PutUint32(tail[4:8], crc32.ChecksumIEEE(footerBytes))
	copy(tail[8:12], rgpqV2Magic)
	out = append(out, tail[:]...)
	return out, nil
}

// ColumnPredicateOp identifies the pushdown operator for ColumnarTableScanner.
type ColumnPredicateOp uint8

const (
	PredEq ColumnPredicateOp = iota + 1
	PredIn
	PredRange
)

// ColumnPredicate expresses a typed ZoneMap + SplitBlockBloomFilter pushdown filter.
type ColumnPredicate struct {
	Column   string
	Op       ColumnPredicateOp
	IntVal   int64
	IntSet   []int64
	MinInt   int64
	MaxInt   int64
	FloatVal float64
	FloatSet []float64
	MinFloat float64
	MaxFloat float64
	StrVal   string
	StrSet   []string
	MinStr   string
	MaxStr   string
}

// EqInt64 builds an equality predicate `col = val`.
func EqInt64(col string, val int64) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredEq, IntVal: val}
}

// InInt64 builds a set-membership predicate `col IN (vals...)`.
func InInt64(col string, vals ...int64) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredIn, IntSet: vals}
}

// RangeInt64 builds a closed-interval predicate `col BETWEEN minVal AND maxVal`.
func RangeInt64(col string, minVal, maxVal int64) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredRange, MinInt: minVal, MaxInt: maxVal}
}

// EqFloat64 builds an equality predicate `col = val`.
func EqFloat64(col string, val float64) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredEq, FloatVal: val}
}

// InFloat64 builds a set-membership predicate `col IN (vals...)`.
func InFloat64(col string, vals ...float64) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredIn, FloatSet: vals}
}

// RangeFloat64 builds a closed-interval predicate `col BETWEEN minVal AND maxVal`.
func RangeFloat64(col string, minVal, maxVal float64) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredRange, MinFloat: minVal, MaxFloat: maxVal}
}

// EqString builds an equality predicate `col = val`.
func EqString(col string, val string) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredEq, StrVal: val}
}

// InString builds a set-membership predicate `col IN (vals...)`.
func InString(col string, vals ...string) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredIn, StrSet: vals}
}

// RangeString builds a closed-interval predicate `col BETWEEN minVal AND maxVal`.
func RangeString(col string, minVal, maxVal string) ColumnPredicate {
	return ColumnPredicate{Column: col, Op: PredRange, MinStr: minVal, MaxStr: maxVal}
}

// ColumnarScanOptions configures column projection and predicate pushdown for ColumnarTableScanner.
type ColumnarScanOptions struct {
	ProjectedColumns []string
	Predicates       []ColumnPredicate
}

// ScanStats reports exact RowGroup pruning and column chunk byte I/O accounting.
type ScanStats struct {
	TotalRowGroups   int `json:"total_row_groups"`
	RowGroupsScanned int `json:"row_groups_scanned"`
	ZoneMapPruned    int `json:"zone_map_pruned"`
	BloomPruned      int `json:"bloom_pruned"`
	BytesRead        int `json:"bytes_read"`
	BytesSkipped     int `json:"bytes_skipped"`
}

// ColumnarScanResult holds projected rows and ScanStats produced by ColumnarTableScanner.
type ColumnarScanResult struct {
	Rows  []map[string]any `json:"rows"`
	Stats ScanStats        `json:"stats"`
}

// ColumnarTableScanner reads v0.2.0 RGP2 columnar files with ZoneMap pruning,
// SplitBlockBloomFilter equality/IN pruning, and column projection pushdown.
type ColumnarTableScanner struct {
	raw      []byte
	footer   FileFooterV2
	colTypes map[string]ColumnType
}

// NewColumnarTableScanner validates and opens a v0.2.0 RGP2 columnar byte slice.
func NewColumnarTableScanner(raw []byte) (*ColumnarTableScanner, error) {
	if len(raw) < 16 || string(raw[:4]) != rgpqV2Magic || string(raw[len(raw)-4:]) != rgpqV2Magic {
		return nil, ErrInvalidFile
	}
	footerLen := int(binary.LittleEndian.Uint32(raw[len(raw)-12 : len(raw)-8]))
	expectedCRC := binary.LittleEndian.Uint32(raw[len(raw)-8 : len(raw)-4])
	footerStart := len(raw) - 12 - footerLen
	if footerStart < 4 || footerLen < 0 {
		return nil, ErrInvalidFile
	}
	footerBytes := raw[footerStart : len(raw)-12]
	if crc32.ChecksumIEEE(footerBytes) != expectedCRC {
		return nil, ErrChecksumFailed
	}

	var footer FileFooterV2
	if err := json.Unmarshal(footerBytes, &footer); err != nil {
		return nil, err
	}
	colTypes := make(map[string]ColumnType, len(footer.Schema))
	for _, s := range footer.Schema {
		colTypes[s.Name] = s.Type
	}
	return &ColumnarTableScanner{
		raw:      raw,
		footer:   footer,
		colTypes: colTypes,
	}, nil
}

// Schema returns a copy of the file's table schema.
func (s *ColumnarTableScanner) Schema() []ColumnSchema {
	out := make([]ColumnSchema, len(s.footer.Schema))
	copy(out, s.footer.Schema)
	return out
}

func chunkDataBytes(c ColumnChunkMetaV2) int {
	return c.DefLength + c.DataLength
}

func rowGroupDataBytes(rg RowGroupMetaV2) int {
	sum := 0
	for _, c := range rg.Columns {
		sum += chunkDataBytes(c)
	}
	return sum
}

func zoneMapPrunesChunk(c ColumnChunkMetaV2, p ColumnPredicate) bool {
	if !c.Zone.HasNonNull {
		return true
	}
	switch c.Type {
	case ColInt64:
		switch p.Op {
		case PredEq:
			return p.IntVal < c.Zone.MinInt || p.IntVal > c.Zone.MaxInt
		case PredRange:
			return c.Zone.MaxInt < p.MinInt || c.Zone.MinInt > p.MaxInt
		case PredIn:
			if len(p.IntSet) == 0 {
				return true
			}
			for _, v := range p.IntSet {
				if v >= c.Zone.MinInt && v <= c.Zone.MaxInt {
					return false
				}
			}
			return true
		}
	case ColFloat64:
		switch p.Op {
		case PredEq:
			return p.FloatVal < c.Zone.MinFloat || p.FloatVal > c.Zone.MaxFloat
		case PredRange:
			return c.Zone.MaxFloat < p.MinFloat || c.Zone.MinFloat > p.MaxFloat
		case PredIn:
			if len(p.FloatSet) == 0 {
				return true
			}
			for _, v := range p.FloatSet {
				if v >= c.Zone.MinFloat && v <= c.Zone.MaxFloat {
					return false
				}
			}
			return true
		}
	case ColString:
		switch p.Op {
		case PredEq:
			return p.StrVal < c.Zone.MinStr || p.StrVal > c.Zone.MaxStr
		case PredRange:
			return c.Zone.MaxStr < p.MinStr || c.Zone.MinStr > p.MaxStr
		case PredIn:
			if len(p.StrSet) == 0 {
				return true
			}
			for _, v := range p.StrSet {
				if v >= c.Zone.MinStr && v <= c.Zone.MaxStr {
					return false
				}
			}
			return true
		}
	}
	return false
}

func bloomPrunesChunk(bf *SplitBlockBloomFilter, cType ColumnType, p ColumnPredicate) bool {
	if bf == nil {
		return false
	}
	switch cType {
	case ColInt64:
		switch p.Op {
		case PredEq:
			return !bf.MayContainInt64(p.IntVal)
		case PredIn:
			for _, v := range p.IntSet {
				if bf.MayContainInt64(v) {
					return false
				}
			}
			return true
		}
	case ColFloat64:
		switch p.Op {
		case PredEq:
			return !bf.MayContainFloat64(p.FloatVal)
		case PredIn:
			for _, v := range p.FloatSet {
				if bf.MayContainFloat64(v) {
					return false
				}
			}
			return true
		}
	case ColString:
		switch p.Op {
		case PredEq:
			return !bf.MayContainString(p.StrVal)
		case PredIn:
			for _, v := range p.StrSet {
				if bf.MayContainString(v) {
					return false
				}
			}
			return true
		}
	}
	return false
}

type decodedColValues struct {
	cType     ColumnType
	nullable  bool
	defLevels []uint32
	ints      []int64
	floats    []float64
	strs      []string
}

func (d *decodedColValues) isNull(row int) bool {
	return d.nullable && d.defLevels[row] == 0
}

func evalRowPredicate(d *decodedColValues, row int, p ColumnPredicate) bool {
	if d.isNull(row) {
		return false
	}
	switch d.cType {
	case ColInt64:
		v := d.ints[row]
		switch p.Op {
		case PredEq:
			return v == p.IntVal
		case PredRange:
			return v >= p.MinInt && v <= p.MaxInt
		case PredIn:
			for _, cand := range p.IntSet {
				if v == cand {
					return true
				}
			}
			return false
		}
	case ColFloat64:
		v := d.floats[row]
		switch p.Op {
		case PredEq:
			return v == p.FloatVal
		case PredRange:
			return v >= p.MinFloat && v <= p.MaxFloat
		case PredIn:
			for _, cand := range p.FloatSet {
				if v == cand {
					return true
				}
			}
			return false
		}
	case ColString:
		v := d.strs[row]
		switch p.Op {
		case PredEq:
			return v == p.StrVal
		case PredRange:
			return v >= p.MinStr && v <= p.MaxStr
		case PredIn:
			for _, cand := range p.StrSet {
				if v == cand {
					return true
				}
			}
			return false
		}
	}
	return true
}

func (s *ColumnarTableScanner) decodeColumnChunk(chunk ColumnChunkMetaV2, numRows int) (*decodedColValues, error) {
	out := &decodedColValues{
		cType:    chunk.Type,
		nullable: chunk.Nullable,
	}
	if chunk.Nullable {
		if chunk.DefOffset < 4 || chunk.DefOffset+chunk.DefLength > len(s.raw) {
			return nil, ErrInvalidFile
		}
		dl, err := DecodeRLEBitPackedHybrid(s.raw[chunk.DefOffset:chunk.DefOffset+chunk.DefLength], 1, numRows)
		if err != nil {
			return nil, err
		}
		out.defLevels = dl
	}

	var nonNullInts []int64
	var nonNullFloats []float64
	var nonNullStrs []string

	if chunk.NonNullRows > 0 {
		if chunk.DataOffset < 4 || chunk.DataOffset+chunk.DataLength > len(s.raw) {
			return nil, ErrInvalidFile
		}
		page := s.raw[chunk.DataOffset : chunk.DataOffset+chunk.DataLength]
		var err error
		switch chunk.Type {
		case ColInt64:
			nonNullInts, err = DecodeDeltaBinaryPackedInt64(page)
		case ColFloat64:
			transposed, uerr := unpackByteStreamRLE(page, chunk.NonNullRows*8)
			if uerr != nil {
				return nil, uerr
			}
			nonNullFloats, err = DecodeByteStreamSplitFloat64(transposed)
		case ColString:
			nonNullStrs, err = decodeDictRLEHybridStrings(page, chunk.NonNullRows)
		default:
			return nil, ErrSchemaMismatch
		}
		if err != nil {
			return nil, err
		}
	}

	if !chunk.Nullable {
		out.ints = nonNullInts
		out.floats = nonNullFloats
		out.strs = nonNullStrs
		return out, nil
	}

	// Expand compact non-null values to row-aligned slice indexed by [0..numRows).
	pos := 0
	switch chunk.Type {
	case ColInt64:
		out.ints = make([]int64, numRows)
		for r := 0; r < numRows; r++ {
			if out.defLevels[r] == 1 {
				if pos >= len(nonNullInts) {
					return nil, ErrCorruptCodec
				}
				out.ints[r] = nonNullInts[pos]
				pos++
			}
		}
	case ColFloat64:
		out.floats = make([]float64, numRows)
		for r := 0; r < numRows; r++ {
			if out.defLevels[r] == 1 {
				if pos >= len(nonNullFloats) {
					return nil, ErrCorruptCodec
				}
				out.floats[r] = nonNullFloats[pos]
				pos++
			}
		}
	case ColString:
		out.strs = make([]string, numRows)
		for r := 0; r < numRows; r++ {
			if out.defLevels[r] == 1 {
				if pos >= len(nonNullStrs) {
					return nil, ErrCorruptCodec
				}
				out.strs[r] = nonNullStrs[pos]
				pos++
			}
		}
	}
	return out, nil
}

// Scan executes a columnar scan with ZoneMap pruning, SplitBlockBloomFilter equality/IN pruning,
// and Column Projection Pushdown (skipping unrequested column chunks entirely).
func (s *ColumnarTableScanner) Scan(opts ColumnarScanOptions) (ColumnarScanResult, error) {
	projCols := opts.ProjectedColumns
	if len(projCols) == 0 {
		projCols = make([]string, len(s.footer.Schema))
		for i, col := range s.footer.Schema {
			projCols[i] = col.Name
		}
	} else {
		for _, pc := range projCols {
			if _, ok := s.colTypes[pc]; !ok {
				return ColumnarScanResult{}, ErrUnknownColumn
			}
		}
	}
	for _, pred := range opts.Predicates {
		if _, ok := s.colTypes[pred.Column]; !ok {
			return ColumnarScanResult{}, ErrUnknownColumn
		}
	}

	needed := make(map[string]bool, len(projCols)+len(opts.Predicates))
	for _, pc := range projCols {
		needed[pc] = true
	}
	for _, pred := range opts.Predicates {
		needed[pred.Column] = true
	}

	var res ColumnarScanResult
	res.Stats.TotalRowGroups = len(s.footer.RowGroups)

	for _, rg := range s.footer.RowGroups {
		chunkByName := make(map[string]ColumnChunkMetaV2, len(rg.Columns))
		for _, c := range rg.Columns {
			chunkByName[c.Name] = c
		}

		rgBytes := rowGroupDataBytes(rg)

		// Stage 1: Footer ZoneMap min/max pruning (0 page bytes read).
		zonePruned := false
		for _, pred := range opts.Predicates {
			if c, ok := chunkByName[pred.Column]; ok && zoneMapPrunesChunk(c, pred) {
				zonePruned = true
				break
			}
		}
		if zonePruned {
			res.Stats.ZoneMapPruned++
			res.Stats.BytesSkipped += rgBytes
			continue
		}

		// Stage 2: Per-(row_group, column) SplitBlockBloomFilter pruning for Eq / In predicates
		// whose ZoneMap [min, max] overlapped!
		bloomPruned := false
		bloomBytesRead := 0
		loadedBlooms := make(map[string]*SplitBlockBloomFilter)
		for _, pred := range opts.Predicates {
			if pred.Op != PredEq && pred.Op != PredIn {
				continue
			}
			c, ok := chunkByName[pred.Column]
			if !ok || c.BloomLength == 0 {
				continue
			}
			bf, loaded := loadedBlooms[c.Name]
			if !loaded {
				if c.BloomOffset < 4 || c.BloomOffset+c.BloomLength > len(s.raw) {
					return ColumnarScanResult{}, ErrInvalidFile
				}
				bf = &SplitBlockBloomFilter{}
				if err := bf.UnmarshalBinary(s.raw[c.BloomOffset : c.BloomOffset+c.BloomLength]); err != nil {
					return ColumnarScanResult{}, err
				}
				loadedBlooms[c.Name] = bf
				bloomBytesRead += c.BloomLength
			}
			if bloomPrunesChunk(bf, c.Type, pred) {
				bloomPruned = true
				break
			}
		}
		res.Stats.BytesRead += bloomBytesRead
		if bloomPruned {
			res.Stats.BloomPruned++
			res.Stats.BytesSkipped += rgBytes
			continue
		}

		// Stage 3: Column Projection Pushdown — decode ONLY needed column chunks!
		res.Stats.RowGroupsScanned++
		decoded := make(map[string]*decodedColValues, len(needed))
		for _, chunk := range rg.Columns {
			cBytes := chunkDataBytes(chunk)
			if !needed[chunk.Name] {
				res.Stats.BytesSkipped += cBytes
				continue
			}
			res.Stats.BytesRead += cBytes
			colVals, err := s.decodeColumnChunk(chunk, rg.NumRows)
			if err != nil {
				return ColumnarScanResult{}, err
			}
			decoded[chunk.Name] = colVals
		}

		// Stage 4: Filter matching rows and materialize projected columns.
		for r := 0; r < rg.NumRows; r++ {
			matched := true
			for _, pred := range opts.Predicates {
				if !evalRowPredicate(decoded[pred.Column], r, pred) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}

			row := make(map[string]any, len(projCols))
			for _, colName := range projCols {
				dc := decoded[colName]
				if dc.isNull(r) {
					row[colName] = nil
					continue
				}
				switch dc.cType {
				case ColInt64:
					row[colName] = dc.ints[r]
				case ColFloat64:
					row[colName] = dc.floats[r]
				case ColString:
					row[colName] = dc.strs[r]
				}
			}
			res.Rows = append(res.Rows, row)
		}
	}

	return res, nil
}
