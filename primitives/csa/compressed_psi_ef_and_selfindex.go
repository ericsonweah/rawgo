package csa

import (
	"math/bits"
	"sort"
)

// Version is the semantic version of RawGo's standalone Compressed Suffix Array primitive.
const Version = "v0.2.0"

const (
	efSelectQuantumShift = 5
	efSelectQuantum      = 1 << efSelectQuantumShift // sample every 32 set bits
	rankSuperblockShift  = 9
	rankSuperblockBits   = 1 << rankSuperblockShift // 512 bits (8 uint64 words) per popcount superblock
)

// EliasFanoMonotone encodes a strictly increasing sequence of non-negative integers in [0, U)
// in m * floor(log2(U/m)) + 2*m + o(m) bits with O(1) random access via quantum Select1 pointers.
type EliasFanoMonotone struct {
	count      int
	universe   int
	lowWidth   uint8
	lowMask    uint64
	lowBits    []uint64
	highBits   []uint64
	selSamples []uint32 // bit index of the (q * 32)-th 1-bit in highBits
}

// BuildEliasFanoMonotone compresses a monotonically non-decreasing sequence vals in [0, universe).
func BuildEliasFanoMonotone(vals []int, universe int) EliasFanoMonotone {
	m := len(vals)
	if m == 0 {
		return EliasFanoMonotone{universe: universe}
	}
	if universe <= vals[m-1] {
		universe = vals[m-1] + 1
	}
	var lowWidth uint8
	if universe > m {
		q := uint64(universe / m)
		if q > 1 {
			lowWidth = uint8(bits.Len64(q) - 1)
		}
	}
	var lowMask uint64
	if lowWidth > 0 {
		lowMask = (uint64(1) << lowWidth) - 1
	}

	var lowBits []uint64
	if lowWidth > 0 {
		totalLowBits := m * int(lowWidth)
		lowBits = make([]uint64, (totalLowBits+63)>>6)
	}

	maxHighPos := (vals[m-1] >> lowWidth) + (m - 1)
	highBits := make([]uint64, (maxHighPos+64)>>6)
	numSamples := (m + efSelectQuantum - 1) >> efSelectQuantumShift
	selSamples := make([]uint32, numSamples)

	lw := int(lowWidth)
	for i, v := range vals {
		uv := uint64(v)
		if lw > 0 {
			lowVal := uv & lowMask
			bitOff := i * lw
			wIdx := bitOff >> 6
			shift := uint(bitOff & 63)
			lowBits[wIdx] |= lowVal << shift
			if shift+uint(lw) > 64 {
				lowBits[wIdx+1] |= lowVal >> (64 - shift)
			}
		}
		highPos := int(uv>>lowWidth) + i
		highBits[highPos>>6] |= uint64(1) << (uint(highPos) & 63)
		if (i & (efSelectQuantum - 1)) == 0 {
			selSamples[i>>efSelectQuantumShift] = uint32(highPos)
		}
	}

	return EliasFanoMonotone{
		count:      m,
		universe:   universe,
		lowWidth:   lowWidth,
		lowMask:    lowMask,
		lowBits:    lowBits,
		highBits:   highBits,
		selSamples: selSamples,
	}
}

// Len returns the number of compressed integers.
func (ef *EliasFanoMonotone) Len() int {
	return ef.count
}

// SpaceBytes returns the exact memory footprint in bytes of this Elias–Fano array.
func (ef *EliasFanoMonotone) SpaceBytes() int {
	return 24 + len(ef.lowBits)*8 + len(ef.highBits)*8 + len(ef.selSamples)*4
}

// Get decodes the i-th integer (0 <= i < Len()) in O(1) time with 0 allocations.
func (ef *EliasFanoMonotone) Get(i int) int {
	// 1. Decode high part via sampled Select1(i) - i
	q := i >> efSelectQuantumShift
	rem := i & (efSelectQuantum - 1)
	bitStart := int(ef.selSamples[q])
	wIdx := bitStart >> 6
	word := ef.highBits[wIdx] &^ ((uint64(1) << (uint(bitStart) & 63)) - 1)
	for {
		pc := bits.OnesCount64(word)
		if pc > rem {
			break
		}
		rem -= pc
		wIdx++
		word = ef.highBits[wIdx]
	}
	for rem > 0 {
		word &= word - 1
		rem--
	}
	selPos := (wIdx << 6) + bits.TrailingZeros64(word)
	highVal := selPos - i

	// 2. Decode low part
	if ef.lowWidth == 0 {
		return highVal
	}
	lw := int(ef.lowWidth)
	bitOff := i * lw
	lwIdx := bitOff >> 6
	shift := uint(bitOff & 63)
	lowVal := ef.lowBits[lwIdx] >> shift
	if shift+uint(lw) > 64 {
		lowVal |= ef.lowBits[lwIdx+1] << (64 - shift)
	}
	lowVal &= ef.lowMask
	return (highVal << ef.lowWidth) | int(lowVal)
}

type efSelfIndex struct {
	n              int    // textLen + 1 (including unique sentinel at textLen)
	textLen        int    // len(original text)
	stride         int    // text-position SA/ISA sampling stride s
	alphabet       []byte // sorted distinct bytes present in original text (length sigma <= 256)
	byteToSym      [256]uint16
	cTable         []int               // length sigma + 2: sym 0 is sentinel [0,1), sym 1..sigma are alphabet[0..sigma-1]
	psiSentinel    int                 // Psi[0] = ISA[0] (when textLen > 0, else 0)
	psiRuns        []EliasFanoMonotone // length sigma + 1 (index 1..sigma store monotone Psi runs per symbol)
	sampledBits    []uint64            // bitvector of length n marking ranks r where SA[r] % stride == 0
	sampledSuper   []uint32            // cumulative popcounts every 512 bits
	sampledSAPos   []uint32            // SA[r] values in rank order for marked ranks
	sampledISARank []uint32            // ISA[q * stride] for q = 0 .. floor((textLen-1)/stride)
}

func buildEFSelfIndex(text []byte, sa []int, sampleStride int) *efSelfIndex {
	if sampleStride <= 0 {
		sampleStride = 16
	}
	textLen := len(text)
	n := textLen + 1

	var present [256]bool
	for _, b := range text {
		present[b] = true
	}
	var alphabet []byte
	var byteToSym [256]uint16
	for c := 0; c < 256; c++ {
		if present[c] {
			alphabet = append(alphabet, byte(c))
			byteToSym[c] = uint16(len(alphabet)) // 1-based symbol ID
		}
	}
	sigma := len(alphabet)

	isa := make([]int, n)
	for r, pos := range sa {
		isa[pos] = r
	}

	cTable := make([]int, sigma+2)
	cTable[0] = 0
	cTable[1] = 1 // sentinel at rank 0
	var symCounts [257]int
	for _, b := range text {
		symCounts[byteToSym[b]]++
	}
	for sym := 1; sym <= sigma; sym++ {
		cTable[sym+1] = cTable[sym] + symCounts[sym]
	}

	psiSentinel := 0
	if textLen > 0 {
		psiSentinel = isa[0]
	}

	// Build monotone Elias–Fano compressed Psi run per active alphabet character!
	// Within bucket [cTable[sym], cTable[sym+1]), suffixes share leading byte alphabet[sym-1],
	// so SA[r]+1 are ordered identically to SA[r], making Psi[r] = ISA[SA[r]+1] strictly increasing!
	psiRuns := make([]EliasFanoMonotone, sigma+1)
	for sym := 1; sym <= sigma; sym++ {
		start, end := cTable[sym], cTable[sym+1]
		runVals := make([]int, end-start)
		for r := start; r < end; r++ {
			nextPos := sa[r] + 1 // sa[r] < textLen for all r >= 1, so nextPos <= textLen
			runVals[r-start] = isa[nextPos]
		}
		psiRuns[sym] = BuildEliasFanoMonotone(runVals, n)
	}

	// Sample SA at text positions pos % sampleStride == 0 (worst-case < sampleStride Psi steps!).
	sampledBits := make([]uint64, (n+63)>>6)
	var sampledSAPos []uint32
	for r := 1; r < n; r++ {
		pos := sa[r]
		if pos%sampleStride == 0 {
			sampledBits[r>>6] |= uint64(1) << (uint(r) & 63)
			sampledSAPos = append(sampledSAPos, uint32(pos))
		}
	}
	numSuper := (len(sampledBits) + 7) >> 3
	sampledSuper := make([]uint32, numSuper)
	var running uint32
	for sb := 0; sb < numSuper; sb++ {
		sampledSuper[sb] = running
		wStart := sb << 3
		wEnd := wStart + 8
		if wEnd > len(sampledBits) {
			wEnd = len(sampledBits)
		}
		for w := wStart; w < wEnd; w++ {
			running += uint32(bits.OnesCount64(sampledBits[w]))
		}
	}

	// Sample ISA at text positions q * sampleStride for O(sampleStride + length) text-free Extract!
	var sampledISARank []uint32
	if textLen > 0 {
		numISASamples := (textLen + sampleStride - 1) / sampleStride
		sampledISARank = make([]uint32, numISASamples)
		for q := 0; q < numISASamples; q++ {
			sampledISARank[q] = uint32(isa[q*sampleStride])
		}
	}

	return &efSelfIndex{
		n:              n,
		textLen:        textLen,
		stride:         sampleStride,
		alphabet:       alphabet,
		byteToSym:      byteToSym,
		cTable:         cTable,
		psiSentinel:    psiSentinel,
		psiRuns:        psiRuns,
		sampledBits:    sampledBits,
		sampledSuper:   sampledSuper,
		sampledSAPos:   sampledSAPos,
		sampledISARank: sampledISARank,
	}
}

func (idx *efSelfIndex) symbolAtRank(r int) int {
	if r <= 0 {
		return 0
	}
	// Binary search cTable[1 .. sigma+1] for largest sym with cTable[sym] <= r
	lo, hi := 1, len(idx.alphabet)
	for lo < hi {
		mid := int(uint(lo+hi+1) >> 1)
		if idx.cTable[mid] <= r {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func (idx *efSelfIndex) psiAt(r int) int {
	if r <= 0 {
		return idx.psiSentinel
	}
	sym := idx.symbolAtRank(r)
	offset := r - idx.cTable[sym]
	return idx.psiRuns[sym].Get(offset)
}

func (idx *efSelfIndex) isSampledRank(r int) bool {
	return (idx.sampledBits[r>>6] & (uint64(1) << (uint(r) & 63))) != 0
}

func (idx *efSelfIndex) sampledRankIndex(r int) int {
	wIdx := r >> 6
	sb := wIdx >> 3
	acc := int(idx.sampledSuper[sb])
	for w := sb << 3; w < wIdx; w++ {
		acc += bits.OnesCount64(idx.sampledBits[w])
	}
	mask := (uint64(1) << (uint(r) & 63)) - 1
	acc += bits.OnesCount64(idx.sampledBits[wIdx] & mask)
	return acc
}

func (idx *efSelfIndex) lookupSA(rank int) int {
	if rank < 0 || rank >= idx.n {
		return -1
	}
	steps := 0
	cur := rank
	for {
		if cur == 0 {
			return idx.textLen - steps
		}
		if idx.isSampledRank(cur) {
			pos := int(idx.sampledSAPos[idx.sampledRankIndex(cur)])
			return pos - steps
		}
		cur = idx.psiAt(cur)
		steps++
	}
}

func (idx *efSelfIndex) spaceBytes() int {
	total := 64 + len(idx.alphabet) + len(idx.cTable)*8 +
		len(idx.sampledBits)*8 + len(idx.sampledSuper)*4 +
		len(idx.sampledSAPos)*4 + len(idx.sampledISARank)*4
	for i := 1; i < len(idx.psiRuns); i++ {
		total += idx.psiRuns[i].SpaceBytes()
	}
	return total
}

// NewCompressedSuffixArray constructs a Grossi–Vitter / Sadakane Compressed Suffix Array
// self-index in O(n) time via SA-IS, compressing Psi with per-character monotone Elias–Fano
// sequences and sampling SA & SA^-1 at stride sampleStride — WITHOUT storing the original text!
func NewCompressedSuffixArray(text []byte, sampleStride int) *CompressedSuffixArray {
	if sampleStride <= 0 {
		sampleStride = 16
	}
	n := len(text)
	t := make([]int, n+1)
	for i, b := range text {
		t[i] = int(b) + 1
	}
	t[n] = 0
	sa, _ := csaSAISInt(t, 257)
	ef := buildEFSelfIndex(text, sa, sampleStride)
	return &CompressedSuffixArray{
		N:            n + 1,
		SampleStride: sampleStride,
		ef:           ef,
	}
}

// BuildSelfIndexCSA is an alias for NewCompressedSuffixArray.
func BuildSelfIndexCSA(text []byte, sampleStride int) *CompressedSuffixArray {
	return NewCompressedSuffixArray(text, sampleStride)
}

func (c *CompressedSuffixArray) ensureEFSelfIndex() *efSelfIndex {
	if c.ef != nil {
		return c.ef
	}
	if len(c.fullSA) == c.N {
		c.ef = buildEFSelfIndex(c.Text, c.fullSA, c.SampleStride)
		return c.ef
	}
	return nil
}

// SpaceBytes returns the total compressed self-index memory footprint in bytes.
func (c *CompressedSuffixArray) SpaceBytes() int {
	if c == nil {
		return 0
	}
	ef := c.ensureEFSelfIndex()
	if ef == nil {
		return 0
	}
	return ef.spaceBytes()
}

// RawSABytes returns the uncompressed suffix array byte size (N * 8 bytes for []int on 64-bit platforms).
func (c *CompressedSuffixArray) RawSABytes() int {
	if c == nil {
		return 0
	}
	return c.N * 8
}

// PsiAt evaluates the Grossi–Vitter Psi(rank) = ISA[(SA[rank]+1) mod N] function from the
// Elias–Fano compressed character runs in O(1) time.
func (c *CompressedSuffixArray) PsiAt(rank int) int {
	if c == nil || rank < 0 || rank >= c.N {
		return -1
	}
	if ef := c.ensureEFSelfIndex(); ef != nil {
		return ef.psiAt(rank)
	}
	return c.Psi[rank]
}

// BackwardSearchRange performs Sadakane's O(|pattern| * log(n / |Sigma|)) backward binary search
// directly over the monotone Elias–Fano Psi character buckets, returning the half-open rank interval [lo, hi).
func (c *CompressedSuffixArray) BackwardSearchRange(pattern []byte) (int, int) {
	if c == nil || len(pattern) == 0 {
		return 0, 0
	}
	ef := c.ensureEFSelfIndex()
	if ef == nil || ef.textLen == 0 {
		return 0, 0
	}

	lastSym := int(ef.byteToSym[pattern[len(pattern)-1]])
	if lastSym == 0 {
		return 0, 0
	}
	lo, hi := ef.cTable[lastSym], ef.cTable[lastSym+1]

	for i := len(pattern) - 2; i >= 0 && lo < hi; i-- {
		sym := int(ef.byteToSym[pattern[i]])
		if sym == 0 {
			return 0, 0
		}
		bStart := ef.cTable[sym]
		bLen := ef.cTable[sym+1] - bStart
		run := &ef.psiRuns[sym]

		// Monotone Psi binary search for [lo, hi):
		// first idx in [0, bLen) with run.Get(idx) >= lo
		lIdx := sort.Search(bLen, func(k int) bool {
			return run.Get(k) >= lo
		})
		// first idx in [lIdx, bLen) with run.Get(idx) >= hi
		rIdx := lIdx + sort.Search(bLen-lIdx, func(k int) bool {
			return run.Get(lIdx+k) >= hi
		})
		lo = bStart + lIdx
		hi = bStart + rIdx
	}
	if lo >= hi {
		return 0, 0
	}
	return lo, hi
}

// ForwardSearchRange performs O(|pattern| * log n) forward binary search over suffix ranks using
// only C-table character decoding and Elias–Fano Psi transitions (without original text).
func (c *CompressedSuffixArray) ForwardSearchRange(pattern []byte) (int, int) {
	if c == nil || len(pattern) == 0 {
		return 0, 0
	}
	ef := c.ensureEFSelfIndex()
	if ef == nil || ef.textLen == 0 {
		return 0, 0
	}

	cmpRank := func(rank int) int {
		cur := rank
		for i := 0; i < len(pattern); i++ {
			if cur == 0 {
				return -1 // virtual sentinel '$' < any byte in pattern
			}
			sym := ef.symbolAtRank(cur)
			ch := ef.alphabet[sym-1]
			if ch < pattern[i] {
				return -1
			}
			if ch > pattern[i] {
				return 1
			}
			cur = ef.psiAt(cur)
		}
		return 0
	}

	lo := 1 + sort.Search(ef.n-1, func(k int) bool { return cmpRank(1+k) >= 0 })
	hi := lo + sort.Search(ef.n-lo, func(k int) bool { return cmpRank(lo+k) > 0 })
	if lo >= hi {
		return 0, 0
	}
	return lo, hi
}

// Count returns the exact number of occurrences of pattern in the indexed text in O(|pattern| log n) time
// without storing or touching the original text.
func (c *CompressedSuffixArray) Count(pattern []byte) int {
	lo, hi := c.BackwardSearchRange(pattern)
	return hi - lo
}

// Locate returns all sorted 0-based starting offsets of pattern in the indexed text using
// Elias–Fano Psi backward search and stride-s sampled SA reconstruction.
func (c *CompressedSuffixArray) Locate(pattern []byte) []int {
	lo, hi := c.BackwardSearchRange(pattern)
	if lo >= hi {
		return nil
	}
	ef := c.ensureEFSelfIndex()
	hits := make([]int, hi-lo)
	for r := lo; r < hi; r++ {
		hits[r-lo] = ef.lookupSA(r)
	}
	sort.Ints(hits)
	return hits
}

// Extract reconstructs the exact original substring text[start : start+length] using ONLY the
// sampled inverse suffix array SA^-1, C-table alphabet decoding, and Elias–Fano Psi navigation
// in O(sampleStride + length) time without storing the original text!
func (c *CompressedSuffixArray) Extract(start, length int) []byte {
	if c == nil || length <= 0 || start < 0 {
		return []byte{}
	}
	ef := c.ensureEFSelfIndex()
	if ef == nil || start >= ef.textLen {
		return []byte{}
	}
	if start+length > ef.textLen {
		length = ef.textLen - start
	}

	q := start / ef.stride
	rem := start - q*ef.stride
	curRank := int(ef.sampledISARank[q])
	for step := 0; step < rem; step++ {
		curRank = ef.psiAt(curRank)
	}

	out := make([]byte, length)
	for i := 0; i < length; i++ {
		sym := ef.symbolAtRank(curRank)
		out[i] = ef.alphabet[sym-1]
		if i+1 < length {
			curRank = ef.psiAt(curRank)
		}
	}
	return out
}
