package roaring

import "math/bits"

// EliasFanoSnapshot is a quasi-succinct Elias-Fano monotone posting list derived from a Roaring Bitmap.
// Self-contained inside primitives/roaring (zero sibling imports).
type EliasFanoSnapshot struct {
	Count          int      `json:"count"`
	UniverseMax    uint32   `json:"universe_max"`
	LowBitWidth    uint     `json:"low_bit_width"`
	LowWords       []uint64 `json:"low_words"`
	HighBits       []bool   `json:"high_bits"`
	BitsPerElement float64  `json:"bits_per_element"`
}

// CompactToEliasFano encodes all sorted uint32 postings of a Roaring Bitmap into an Elias-Fano monotone bitvector.
func (b *Bitmap) CompactToEliasFano() EliasFanoSnapshot {
	vals := b.ToSlice()
	n := len(vals)
	if n == 0 {
		return EliasFanoSnapshot{}
	}
	u := vals[n-1]
	var lowWidth uint
	if uint64(u) >= uint64(n) {
		avgGap := uint64(u) / uint64(n)
		if avgGap > 0 {
			lowWidth = uint(bits.Len64(avgGap) - 1)
		}
	}
	lowMask := (uint64(1) << lowWidth) - 1
	lowWords := make([]uint64, (n*int(lowWidth)+63)/64)
	maxHigh := int(uint64(u) >> lowWidth)
	highBits := make([]bool, n+maxHigh+2)

	for i, v := range vals {
		if lowWidth > 0 {
			lowVal := uint64(v) & lowMask
			bitIdx := i * int(lowWidth)
			wIdx := bitIdx / 64
			offset := uint(bitIdx % 64)
			lowWords[wIdx] |= lowVal << offset
			if offset+lowWidth > 64 && wIdx+1 < len(lowWords) {
				lowWords[wIdx+1] |= lowVal >> (64 - offset)
			}
		}
		highVal := int(uint64(v) >> lowWidth)
		highBits[highVal+i] = true
	}

	totalBits := len(highBits) + n*int(lowWidth)
	return EliasFanoSnapshot{
		Count:          n,
		UniverseMax:    u,
		LowBitWidth:    lowWidth,
		LowWords:       lowWords,
		HighBits:       highBits,
		BitsPerElement: float64(totalBits) / float64(n),
	}
}

// Get retrieves the i-th integer from the Elias-Fano snapshot.
func (ef EliasFanoSnapshot) Get(i int) uint32 {
	if i < 0 || i >= ef.Count {
		return 0
	}
	seenOnes := 0
	pos := 0
	for idx, bit := range ef.HighBits {
		if bit {
			if seenOnes == i {
				pos = idx
				break
			}
			seenOnes++
		}
	}
	highVal := uint64(pos - i)
	var lowVal uint64
	if ef.LowBitWidth > 0 {
		lowMask := (uint64(1) << ef.LowBitWidth) - 1
		bitIdx := i * int(ef.LowBitWidth)
		wIdx := bitIdx / 64
		offset := uint(bitIdx % 64)
		lowVal = (ef.LowWords[wIdx] >> offset) & lowMask
		if offset+ef.LowBitWidth > 64 && wIdx+1 < len(ef.LowWords) {
			lowVal |= (ef.LowWords[wIdx+1] << (64 - offset)) & lowMask
		}
	}
	return uint32((highVal << ef.LowBitWidth) | lowVal)
}

// NextGEQ returns the smallest element >= target in the Elias-Fano snapshot.
func (ef EliasFanoSnapshot) NextGEQ(target uint32) (uint32, bool) {
	if ef.Count == 0 || target > ef.UniverseMax {
		return 0, false
	}
	for i := 0; i < ef.Count; i++ {
		v := ef.Get(i)
		if v >= target {
			return v, true
		}
	}
	return 0, false
}
