package succinct

import (
	"math/bits"
)

// Version is the semantic version of RawGo's standalone succinct data structures primitive.
const Version = "v0.2.0"

// RankBitVector is a succinct bitvector supporting O(1) Rank1/Rank0 and logarithmic/sampled Select1/Select0.
type RankBitVector struct {
	NumBits   int      `json:"num_bits"`
	Words     []uint64 `json:"words"`
	PrefixOne []int    `json:"prefix_one"` // PrefixOne[w] = number of 1-bits in Words[0..w-1]
}

// NewRankBitVector constructs a RankBitVector from a boolean slice.
func NewRankBitVector(bitsSlice []bool) *RankBitVector {
	n := len(bitsSlice)
	numWords := (n + 63) / 64
	words := make([]uint64, numWords)
	for i, b := range bitsSlice {
		if b {
			words[i/64] |= uint64(1) << uint(i%64)
		}
	}
	prefix := make([]int, numWords+1)
	for w := 0; w < numWords; w++ {
		prefix[w+1] = prefix[w] + bits.OnesCount64(words[w])
	}
	return &RankBitVector{
		NumBits:   n,
		Words:     words,
		PrefixOne: prefix,
	}
}

// BitLen returns the total number of bits.
func (bv *RankBitVector) BitLen() int {
	return bv.NumBits
}

// OnesCount returns the total number of 1-bits in the bitvector.
func (bv *RankBitVector) OnesCount() int {
	if len(bv.PrefixOne) == 0 {
		return 0
	}
	return bv.PrefixOne[len(bv.PrefixOne)-1]
}

// Get returns the bit at index i (0 <= i < NumBits).
func (bv *RankBitVector) Get(i int) bool {
	if i < 0 || i >= bv.NumBits {
		return false
	}
	return (bv.Words[i/64] & (uint64(1) << uint(i%64))) != 0
}

// Rank1 returns the number of 1-bits in the half-open prefix [0, pos).
func (bv *RankBitVector) Rank1(pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos >= bv.NumBits {
		return bv.OnesCount()
	}
	w := pos / 64
	rem := uint(pos % 64)
	mask := (uint64(1) << rem) - 1
	return bv.PrefixOne[w] + bits.OnesCount64(bv.Words[w]&mask)
}

// Rank0 returns the number of 0-bits in the half-open prefix [0, pos).
func (bv *RankBitVector) Rank0(pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos > bv.NumBits {
		pos = bv.NumBits
	}
	return pos - bv.Rank1(pos)
}

// Select1 returns the 0-based index of the k-th 1-bit (0-indexed: k=0 is the first 1-bit), or -1 if out of range.
func (bv *RankBitVector) Select1(k int) int {
	if k < 0 || k >= bv.OnesCount() {
		return -1
	}
	// Binary search over word prefix directory
	lo, hi := 0, len(bv.Words)-1
	for lo < hi {
		mid := (lo + hi) / 2
		if bv.PrefixOne[mid+1] <= k {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	rem := k - bv.PrefixOne[lo]
	word := bv.Words[lo]
	for rem > 0 {
		word &= word - 1 // clear lowest set bit
		rem--
	}
	bitPos := lo*64 + bits.TrailingZeros64(word)
	if bitPos >= bv.NumBits {
		return -1
	}
	return bitPos
}

// Select0 returns the 0-based index of the k-th 0-bit (0-indexed: k=0 is the first 0-bit), or -1 if out of range.
func (bv *RankBitVector) Select0(k int) int {
	totalZeros := bv.NumBits - bv.OnesCount()
	if k < 0 || k >= totalZeros {
		return -1
	}
	lo, hi := 0, len(bv.Words)-1
	for lo < hi {
		mid := (lo + hi) / 2
		zerosBeforeNext := (mid+1)*64 - bv.PrefixOne[mid+1]
		if zerosBeforeNext <= k {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	zerosBefore := lo*64 - bv.PrefixOne[lo]
	rem := k - zerosBefore
	invWord := ^bv.Words[lo]
	for rem > 0 {
		invWord &= invWord - 1
		rem--
	}
	bitPos := lo*64 + bits.TrailingZeros64(invWord)
	if bitPos >= bv.NumBits {
		return -1
	}
	return bitPos
}

// EliasFano encodes a monotonically non-decreasing sequence of uint64 integers in quasi-succinct space.
type EliasFano struct {
	Count          int            `json:"count"`
	UniverseMax    uint64         `json:"universe_max"`
	LowBitWidth    uint           `json:"low_bit_width"`
	LowBits        []uint64       `json:"low_bits"`
	HighBits       *RankBitVector `json:"high_bits"`
	BitsPerElement float64        `json:"bits_per_element"`
}

// EncodeEliasFano compresses a sorted (monotonically non-decreasing) slice of uint64 values.
func EncodeEliasFano(sorted []uint64) *EliasFano {
	n := len(sorted)
	if n == 0 {
		return &EliasFano{HighBits: NewRankBitVector(nil)}
	}
	u := sorted[n-1]
	var lowWidth uint
	if u >= uint64(n) {
		avgGap := u / uint64(n)
		if avgGap > 0 {
			lowWidth = uint(bits.Len64(avgGap) - 1)
		}
	}
	lowMask := (uint64(1) << lowWidth) - 1
	lowWords := make([]uint64, (n*int(lowWidth)+63)/64)

	maxHigh := int(u >> lowWidth)
	highSlice := make([]bool, n+maxHigh+2)

	for i, val := range sorted {
		if lowWidth > 0 {
			lowVal := val & lowMask
			bitIdx := i * int(lowWidth)
			wIdx := bitIdx / 64
			offset := uint(bitIdx % 64)
			lowWords[wIdx] |= lowVal << offset
			if offset+lowWidth > 64 && wIdx+1 < len(lowWords) {
				lowWords[wIdx+1] |= lowVal >> (64 - offset)
			}
		}
		highVal := int(val >> lowWidth)
		highSlice[highVal+i] = true
	}

	hb := NewRankBitVector(highSlice)
	totalBits := len(highSlice) + n*int(lowWidth)
	return &EliasFano{
		Count:          n,
		UniverseMax:    u,
		LowBitWidth:    lowWidth,
		LowBits:        lowWords,
		HighBits:       hb,
		BitsPerElement: float64(totalBits) / float64(n),
	}
}

// Get retrieves the i-th integer (0 <= i < Count) in O(1) using Select1(i).
func (ef *EliasFano) Get(i int) uint64 {
	if i < 0 || i >= ef.Count {
		return 0
	}
	pos := ef.HighBits.Select1(i)
	highVal := uint64(pos - i)
	var lowVal uint64
	if ef.LowBitWidth > 0 {
		lowMask := (uint64(1) << ef.LowBitWidth) - 1
		bitIdx := i * int(ef.LowBitWidth)
		wIdx := bitIdx / 64
		offset := uint(bitIdx % 64)
		lowVal = (ef.LowBits[wIdx] >> offset) & lowMask
		if offset+ef.LowBitWidth > 64 && wIdx+1 < len(ef.LowBits) {
			lowVal |= (ef.LowBits[wIdx+1] << (64 - offset)) & lowMask
		}
	}
	return (highVal << ef.LowBitWidth) | lowVal
}

// NextGEQ returns the smallest encoded value >= target and its index, or (0, -1, false) if none exists.
func (ef *EliasFano) NextGEQ(target uint64) (uint64, int, bool) {
	if ef.Count == 0 || target > ef.UniverseMax {
		return 0, -1, false
	}
	if target == 0 {
		return ef.Get(0), 0, true
	}
	targetHigh := int(target >> ef.LowBitWidth)
	startIdx := 0
	if targetHigh > 0 {
		// Position of the (targetHigh - 1)-th zero bit tells us how many elements have high bits < targetHigh
		zeroPos := ef.HighBits.Select0(targetHigh - 1)
		if zeroPos >= 0 {
			startIdx = zeroPos - (targetHigh - 1)
		}
	}
	for i := startIdx; i < ef.Count; i++ {
		v := ef.Get(i)
		if v >= target {
			return v, i, true
		}
	}
	return 0, -1, false
}

// LOUDSTree encodes a rooted ordered tree of N nodes in 2N+1 bits using Level-Order Unary Degree Sequence.
type LOUDSTree struct {
	NodeCount int            `json:"node_count"`
	Bits      *RankBitVector `json:"bits"`
}

// BuildLOUDSTree builds a LOUDS succinct tree from an adjacency list `children[u]` (where root is node 0,
// and nodes are numbered 0..N-1 in BFS level-order).
func BuildLOUDSTree(bfsChildren [][]int) *LOUDSTree {
	n := len(bfsChildren)
	// Super-root "10" followed by "1^d 0" for each node in level-order
	raw := []bool{true, false}
	for u := 0; u < n; u++ {
		deg := len(bfsChildren[u])
		for k := 0; k < deg; k++ {
			raw = append(raw, true)
		}
		raw = append(raw, false)
	}
	return &LOUDSTree{
		NodeCount: n,
		Bits:      NewRankBitVector(raw),
	}
}

// Degree returns the number of children of BFS node u (0 <= u < NodeCount).
func (t *LOUDSTree) Degree(u int) int {
	if u < 0 || u >= t.NodeCount {
		return 0
	}
	zeroStart := t.Bits.Select0(u)
	zeroEnd := t.Bits.Select0(u + 1)
	if zeroStart < 0 || zeroEnd < 0 {
		return 0
	}
	return zeroEnd - zeroStart - 1
}

// FirstChild returns the BFS node index of the first child of u, or -1 if u is a leaf.
func (t *LOUDSTree) FirstChild(u int) int {
	if t.Degree(u) == 0 {
		return -1
	}
	firstOnePos := t.Bits.Select0(u) + 1
	// Child BFS number is Rank1(firstOnePos + 1) - 1
	return t.Bits.Rank1(firstOnePos+1) - 1
}

// Children returns all child BFS node indices of u.
func (t *LOUDSTree) Children(u int) []int {
	deg := t.Degree(u)
	if deg == 0 {
		return nil
	}
	first := t.FirstChild(u)
	out := make([]int, deg)
	for i := 0; i < deg; i++ {
		out[i] = first + i
	}
	return out
}

// Parent returns the BFS node index of the parent of u (or -1 for the root u == 0).
func (t *LOUDSTree) Parent(u int) int {
	if u <= 0 || u >= t.NodeCount {
		return -1
	}
	// The 1-bit representing node u is the u-th 1-bit (0-indexed: Select1(u))
	onePos := t.Bits.Select1(u)
	if onePos < 0 {
		return -1
	}
	// Number of 0-bits before onePos minus 1 is the BFS index of the parent
	return t.Bits.Rank0(onePos) - 1
}

// WaveletTree is a succinct hierarchical bitvector tree over an integer sequence supporting
// O(log Sigma) Access, Rank, Select, and RangeQuantile (k-th smallest element in [l, r)).
type WaveletTree struct {
	MinSym int            `json:"min_sym"`
	MaxSym int            `json:"max_sym"`
	BV     *RankBitVector `json:"bv,omitempty"`
	Left   *WaveletTree   `json:"left,omitempty"`
	Right  *WaveletTree   `json:"right,omitempty"`
}

// BuildWaveletTree constructs a WaveletTree over an integer slice.
func BuildWaveletTree(seq []int) *WaveletTree {
	if len(seq) == 0 {
		return &WaveletTree{}
	}
	minS, maxS := seq[0], seq[0]
	for _, v := range seq[1:] {
		if v < minS {
			minS = v
		}
		if v > maxS {
			maxS = v
		}
	}
	return buildWTNode(seq, minS, maxS)
}

func buildWTNode(seq []int, lo, hi int) *WaveletTree {
	node := &WaveletTree{MinSym: lo, MaxSym: hi}
	if lo == hi || len(seq) == 0 {
		return node
	}
	mid := lo + (hi-lo)/2
	bSlice := make([]bool, len(seq))
	var leftSeq, rightSeq []int
	for i, v := range seq {
		if v <= mid {
			bSlice[i] = false
			leftSeq = append(leftSeq, v)
		} else {
			bSlice[i] = true
			rightSeq = append(rightSeq, v)
		}
	}
	node.BV = NewRankBitVector(bSlice)
	node.Left = buildWTNode(leftSeq, lo, mid)
	node.Right = buildWTNode(rightSeq, mid+1, hi)
	return node
}

// Access recovers the original symbol at index i in O(log Sigma).
func (wt *WaveletTree) Access(i int) int {
	if wt.MinSym == wt.MaxSym || wt.BV == nil {
		return wt.MinSym
	}
	if !wt.BV.Get(i) {
		return wt.Left.Access(wt.BV.Rank0(i))
	}
	return wt.Right.Access(wt.BV.Rank1(i))
}

// Rank returns the number of occurrences of symbol in the prefix [0, pos) in O(log Sigma).
func (wt *WaveletTree) Rank(symbol, pos int) int {
	if pos <= 0 || symbol < wt.MinSym || symbol > wt.MaxSym {
		return 0
	}
	if wt.MinSym == wt.MaxSym {
		return pos
	}
	if wt.BV == nil {
		return 0
	}
	mid := wt.MinSym + (wt.MaxSym-wt.MinSym)/2
	if symbol <= mid {
		return wt.Left.Rank(symbol, wt.BV.Rank0(pos))
	}
	return wt.Right.Rank(symbol, wt.BV.Rank1(pos))
}

// RangeQuantile returns the k-th smallest value (0-indexed: k=0 is the minimum) in the subarray [l, r) in O(log Sigma).
func (wt *WaveletTree) RangeQuantile(l, r, k int) int {
	if wt.MinSym == wt.MaxSym || wt.BV == nil {
		return wt.MinSym
	}
	zerosInRange := wt.BV.Rank0(r) - wt.BV.Rank0(l)
	if k < zerosInRange {
		return wt.Left.RangeQuantile(wt.BV.Rank0(l), wt.BV.Rank0(r), k)
	}
	return wt.Right.RangeQuantile(wt.BV.Rank1(l), wt.BV.Rank1(r), k-zerosInRange)
}
