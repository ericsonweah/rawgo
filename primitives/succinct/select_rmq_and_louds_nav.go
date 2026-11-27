package succinct

import (
	"math/bits"
	"unsafe"
)

// ============================================================================
// 1. Inventory-Accelerated Constant-Time CompactRankSelect & Broadword Select
// ============================================================================

const (
	crsSuperBlockBits  = 512
	crsSuperBlockWords = crsSuperBlockBits / 64 // 8 words per superblock

	crsSelectQuantum     = 512   // Primary inventory sample every 512 set/unset bits
	crsSelectSubQuantum  = 32    // Dense bucket sub-sample every 32 bits (16 sub-samples per quantum)
	crsSparseSpanBitLim  = 16384 // Spans > 16,384 bits store exact bit offsets for O(1) lookup
	crsSubSamplesPerSpan = crsSelectQuantum / crsSelectSubQuantum
)

// Precomputed 8-bit broadword tables:
//   - byteSelectTable[b][r]: 0-based bit offset (0..7) of the r-th set bit in byte b
//   - byteExcessTotal[b]:    popcount(b) - (8 - popcount(b)) = 2*popcount(b) - 8
//   - byteMinExcess[b]:      minimum prefix excess within byte b (1='(', 0=')'), in [-8..+1]
//   - byteMinExcessPos[b]:   first bit index (0..7) achieving byteMinExcess[b]
var (
	byteSelectTable  [256][8]uint8
	byteExcessTotal  [256]int8
	byteMinExcess    [256]int8
	byteMinExcessPos [256]uint8
)

func init() {
	for b := 0; b < 256; b++ {
		cnt := 0
		curEx := int8(0)
		minEx := int8(127)
		minPos := uint8(0)
		for bit := 0; bit < 8; bit++ {
			if (b & (1 << uint(bit))) != 0 {
				byteSelectTable[b][cnt] = uint8(bit)
				cnt++
				curEx++
			} else {
				curEx--
			}
			if curEx < minEx {
				minEx = curEx
				minPos = uint8(bit)
			}
		}
		byteExcessTotal[b] = curEx
		byteMinExcess[b] = minEx
		byteMinExcessPos[b] = minPos
	}
}

// SelectInWord64 returns the 0-based bit position (0..63) of the r-th set 1-bit in word
// (where r=0 selects the least-significant set bit), or -1 if r < 0 or r >= bits.OnesCount64(word).
// It uses Vigna's SWAR/broadword parallel byte prefix-popcount comparison and a 2 KB L1 table
// with zero loops and zero heap allocations.
func SelectInWord64(word uint64, r int) int {
	if r < 0 {
		return -1
	}
	pop := bits.OnesCount64(word)
	if r >= pop {
		return -1
	}
	// Per-byte popcounts in each byte lane (each in [0..8]).
	b := word - ((word >> 1) & 0x5555555555555555)
	b = (b & 0x3333333333333333) + ((b >> 2) & 0x3333333333333333)
	b = (b + (b >> 4)) & 0x0f0f0f0f0f0f0f0f

	// Cumulative byte popcounts S_0..S_7 in bytes 0..7 (max sum 64 < 128, so zero inter-byte carry).
	ps := b * 0x0101010101010101

	// Parallel byte comparison: bit 7 of byte k is 1 iff S_k <= r.
	// Since 0 <= S_k <= 64 and 0 <= r <= 63, (128 + r - S_k) is in [64..191], so zero inter-byte borrow.
	repR := uint64(r) * 0x0101010101010101
	cmp := ((repR | 0x8080808080808080) - ps) & 0x8080808080808080
	byteIdx := bits.OnesCount64(cmp) // 0..7

	prevOnes := 0
	if byteIdx > 0 {
		prevOnes = int((ps >> uint((byteIdx-1)*8)) & 0xff)
	}
	byteVal := uint8(word >> uint(byteIdx*8))
	return byteIdx*8 + int(byteSelectTable[byteVal][r-prevOnes])
}

// rankSuperBlock packs a 64-bit cumulative 1-bit base count before a 512-bit superblock
// together with seven 9-bit relative cumulative popcounts for words 1..7 within the superblock.
type rankSuperBlock struct {
	base uint64
	rel  uint64 // bits [(j-1)*9 .. j*9-1] store ones in words[sb*8 .. sb*8+j-1] for j=1..7 (max 448 < 512)
}

type selectInventory struct {
	count      int
	primary    []int64  // negative => -(exactBase + 1) in exactPos; non-negative => base index in subWords
	subWords   []uint32 // word index of every 32nd target bit inside dense spans
	exactPos   []int    // exact bit index of every target bit inside sparse spans
}

// CompactRankSelect is an inventory-accelerated succinct bitvector supporting O(1) Rank1/Rank0
// via 512-bit superblock + 9-bit packed sub-block headers and O(1) Select1/Select0 via sampled
// dense/sparse select inventories + broadword SelectInWord64.
type CompactRankSelect struct {
	numBits   int
	onesCount int
	words     []uint64
	rankDir   []rankSuperBlock
	sel1      selectInventory
	sel0      selectInventory
}

// NewCompactRankSelect constructs an inventory-accelerated CompactRankSelect from bitsSlice.
func NewCompactRankSelect(bitsSlice []bool) *CompactRankSelect {
	n := len(bitsSlice)
	numWords := (n + 63) / 64
	words := make([]uint64, numWords)
	for i, b := range bitsSlice {
		if b {
			words[i>>6] |= uint64(1) << (uint(i) & 63)
		}
	}
	return newCompactRankSelectFromOwnedWords(words, n)
}

func newCompactRankSelectFromOwnedWords(words []uint64, n int) *CompactRankSelect {
	numWords := (n + 63) / 64
	if len(words) > numWords {
		words = words[:numWords]
	}
	// Mask any trailing unused bits in the final word so OnesCount and ~words[last] are clean.
	if rem := uint(n & 63); rem != 0 && numWords > 0 {
		words[numWords-1] &= (uint64(1) << rem) - 1
	}

	numSB := (numWords + crsSuperBlockWords - 1) / crsSuperBlockWords
	rankDir := make([]rankSuperBlock, numSB+1)
	var cum uint64
	for sb := 0; sb < numSB; sb++ {
		rankDir[sb].base = cum
		wBase := sb * crsSuperBlockWords
		var local uint64
		var rel uint64
		for j := 0; j < crsSuperBlockWords && wBase+j < numWords; j++ {
			if j > 0 {
				rel |= local << uint((j-1)*9)
			}
			local += uint64(bits.OnesCount64(words[wBase+j]))
		}
		rankDir[sb].rel = rel
		cum += local
	}
	rankDir[numSB].base = cum

	ones := int(cum)
	zeros := n - ones

	crs := &CompactRankSelect{
		numBits:   n,
		onesCount: ones,
		words:     words,
		rankDir:   rankDir,
		sel1:      buildSelectInventory(words, n, ones, true),
		sel0:      buildSelectInventory(words, n, zeros, false),
	}
	return crs
}

func buildSelectInventory(words []uint64, numBits int, targetCount int, targetOne bool) selectInventory {
	if targetCount <= 0 || numBits <= 0 {
		return selectInventory{}
	}
	numQuanta := (targetCount + crsSelectQuantum - 1) / crsSelectQuantum
	inv := selectInventory{
		count:   targetCount,
		primary: make([]int64, numQuanta),
	}

	lastWord := len(words) - 1
	remBits := uint(numBits & 63)
	lastMask := ^uint64(0)
	if remBits != 0 {
		lastMask = (uint64(1) << remBits) - 1
	}

	// Single streaming pass collecting crsSelectQuantum positions per quantum block.
	var buf [crsSelectQuantum]int
	bufLen := 0
	qIdx := 0

	flushQuantum := func() {
		if bufLen == 0 {
			return
		}
		span := buf[bufLen-1] - buf[0]
		if span > crsSparseSpanBitLim {
			base := len(inv.exactPos)
			inv.primary[qIdx] = -int64(base + 1)
			inv.exactPos = append(inv.exactPos, buf[:bufLen]...)
		} else {
			base := len(inv.subWords)
			inv.primary[qIdx] = int64(base)
			for s := 0; s < bufLen; s += crsSelectSubQuantum {
				inv.subWords = append(inv.subWords, uint32(buf[s]>>6))
			}
		}
		qIdx++
		bufLen = 0
	}

	for w := 0; w <= lastWord; w++ {
		word := words[w]
		if !targetOne {
			word = ^word
			if w == lastWord {
				word &= lastMask
			}
		}
		baseBit := w << 6
		for word != 0 {
			tz := bits.TrailingZeros64(word)
			buf[bufLen] = baseBit + tz
			bufLen++
			if bufLen == crsSelectQuantum {
				flushQuantum()
			}
			word &= word - 1
		}
	}
	flushQuantum()
	return inv
}

// BitLen returns the total number of bits in the bitvector.
func (rs *CompactRankSelect) BitLen() int {
	return rs.numBits
}

// OnesCount returns the total number of 1-bits in the bitvector.
func (rs *CompactRankSelect) OnesCount() int {
	return rs.onesCount
}

// ZerosCount returns the total number of 0-bits in the bitvector.
func (rs *CompactRankSelect) ZerosCount() int {
	return rs.numBits - rs.onesCount
}

// ByteSize returns the exact memory footprint in bytes of the bitvector words and rank/select directories.
func (rs *CompactRankSelect) ByteSize() int {
	if rs == nil {
		return 0
	}
	total := int(unsafe.Sizeof(*rs))
	total += len(rs.words) * 8
	total += len(rs.rankDir) * int(unsafe.Sizeof(rankSuperBlock{}))
	total += len(rs.sel1.primary)*8 + len(rs.sel1.subWords)*4 + len(rs.sel1.exactPos)*int(unsafe.Sizeof(int(0)))
	total += len(rs.sel0.primary)*8 + len(rs.sel0.subWords)*4 + len(rs.sel0.exactPos)*int(unsafe.Sizeof(int(0)))
	return total
}

// Get returns the bit value at 0-based index i (false if out of range).
func (rs *CompactRankSelect) Get(i int) bool {
	if i < 0 || i >= rs.numBits {
		return false
	}
	return (rs.words[i>>6] & (uint64(1) << (uint(i) & 63))) != 0
}

func (rs *CompactRankSelect) wordPrefixOnes(w int) int {
	sb := w >> 3
	inSB := w & 7
	base := rs.rankDir[sb].base
	if inSB > 0 {
		base += (rs.rankDir[sb].rel >> uint((inSB-1)*9)) & 0x1ff
	}
	return int(base)
}

// Rank1 returns the number of 1-bits in the half-open prefix [0, pos) in O(1) time and 0 allocations.
func (rs *CompactRankSelect) Rank1(pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos >= rs.numBits {
		return rs.onesCount
	}
	w := pos >> 6
	rem := uint(pos & 63)
	mask := (uint64(1) << rem) - 1
	return rs.wordPrefixOnes(w) + bits.OnesCount64(rs.words[w]&mask)
}

// Rank0 returns the number of 0-bits in the half-open prefix [0, pos) in O(1) time and 0 allocations.
func (rs *CompactRankSelect) Rank0(pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos > rs.numBits {
		pos = rs.numBits
	}
	return pos - rs.Rank1(pos)
}

// Select1 returns the 0-based bit index of the k-th 1-bit (k=0 is the first 1-bit), or -1 if out of range.
func (rs *CompactRankSelect) Select1(k int) int {
	if k < 0 || k >= rs.onesCount {
		return -1
	}
	q := k / crsSelectQuantum
	inQ := k % crsSelectQuantum
	hdr := rs.sel1.primary[q]
	if hdr < 0 {
		exactBase := int(-hdr - 1)
		return rs.sel1.exactPos[exactBase+inQ]
	}

	subIdx := int(hdr) + (inQ / crsSelectSubQuantum)
	w := int(rs.sel1.subWords[subIdx])

	// Jump via 512-bit superblock directory if the sub-sample spans multiple superblocks.
	sb := w >> 3
	for sb+1 < len(rs.rankDir)-1 && int(rs.rankDir[sb+1].base) <= k {
		sb++
		w = sb << 3
	}

	rem := k - rs.wordPrefixOnes(w)
	for {
		pop := bits.OnesCount64(rs.words[w])
		if rem < pop {
			return (w << 6) + SelectInWord64(rs.words[w], rem)
		}
		rem -= pop
		w++
	}
}

// Select0 returns the 0-based bit index of the k-th 0-bit (k=0 is the first 0-bit), or -1 if out of range.
func (rs *CompactRankSelect) Select0(k int) int {
	totalZeros := rs.numBits - rs.onesCount
	if k < 0 || k >= totalZeros {
		return -1
	}
	q := k / crsSelectQuantum
	inQ := k % crsSelectQuantum
	hdr := rs.sel0.primary[q]
	if hdr < 0 {
		exactBase := int(-hdr - 1)
		return rs.sel0.exactPos[exactBase+inQ]
	}

	subIdx := int(hdr) + (inQ / crsSelectSubQuantum)
	w := int(rs.sel0.subWords[subIdx])

	sb := w >> 3
	for sb+1 < len(rs.rankDir)-1 {
		nextZeros := ((sb + 1) * crsSuperBlockBits) - int(rs.rankDir[sb+1].base)
		if nextZeros > k {
			break
		}
		sb++
		w = sb << 3
	}

	zerosBefore := (w << 6) - rs.wordPrefixOnes(w)
	rem := k - zerosBefore
	lastWord := len(rs.words) - 1
	for {
		invWord := ^rs.words[w]
		if w == lastWord {
			if tail := uint(rs.numBits & 63); tail != 0 {
				invWord &= (uint64(1) << tail) - 1
			}
		}
		pop := bits.OnesCount64(invWord)
		if rem < pop {
			pos := (w << 6) + SelectInWord64(invWord, rem)
			if pos >= rs.numBits {
				return -1
			}
			return pos
		}
		rem -= pop
		w++
	}
}

// ============================================================================
// 2. 2n-Bit Balanced-Parentheses Cartesian-Tree Range Minimum Query (SuccinctRMQ)
// ============================================================================

const (
	rmqSuperBlockWords = 16 // 1,024 bits per RMQ superblock
)

// SuccinctRMQ encodes the Cartesian-tree topology of an []int64 slice in a 2n-bit balanced
// parentheses bitvector plus a compact block/superblock min-excess summary, answering
// RangeMinIndex(l, r) in O(1) time without storing the original []int64 slice.
type SuccinctRMQ struct {
	n        int
	bp       *CompactRankSelect
	wordMin  []int32   // minimum prefix excess E(k) inside word w
	sbMin    []int32   // minimum prefix excess inside superblock s (16 words = 1024 bits)
	sbSparse [][]int32 // sparse table over superblocks storing leftmost superblock index with min excess
}

// BuildSuccinctRMQ constructs a 2n-bit Balanced-Parentheses Cartesian-Tree SuccinctRMQ over values.
// Ties are broken toward the leftmost minimum index. The input slice is not retained.
func BuildSuccinctRMQ(values []int64) *SuccinctRMQ {
	n := len(values)
	if n == 0 {
		return &SuccinctRMQ{
			n:  0,
			bp: NewCompactRankSelect(nil),
		}
	}

	// Step 1: O(n) monotonic-stack Binary Cartesian Tree construction (leftmost tie-breaking).
	leftChild := make([]int32, n)
	rightChild := make([]int32, n)
	for i := 0; i < n; i++ {
		leftChild[i] = -1
		rightChild[i] = -1
	}
	stack := make([]int32, 0, 64)
	for i := 0; i < n; i++ {
		lastPopped := int32(-1)
		vi := values[i]
		for len(stack) > 0 && values[stack[len(stack)-1]] > vi {
			lastPopped = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
		}
		leftChild[i] = lastPopped
		if len(stack) > 0 {
			rightChild[stack[len(stack)-1]] = int32(i)
		}
		stack = append(stack, int32(i))
	}
	root := stack[0]

	// Step 2: Iterative inorder balanced-parentheses encoding f(u) = '(' + f(u.left) + ')' + f(u.right)
	// in exactly 2n bits (1='(', 0=')'). Under this bijection, the i-th ')' (Select0(i)) is node i,
	// and the leftmost minimum prefix excess E(k) in [Select0(l), Select0(r)] occurs at Select0(argmin).
	bitLen := 2 * n
	numWords := (bitLen + 63) / 64
	words := make([]uint64, numWords)

	iterStk := stack[:0]
	cur := root
	bitPos := 0
	for cur != -1 || len(iterStk) > 0 {
		for cur != -1 {
			words[bitPos>>6] |= uint64(1) << (uint(bitPos) & 63) // '(' = 1
			bitPos++
			iterStk = append(iterStk, cur)
			cur = leftChild[cur]
		}
		u := iterStk[len(iterStk)-1]
		iterStk = iterStk[:len(iterStk)-1]
		// ')' = 0 (already zero in words)
		bitPos++
		cur = rightChild[u]
	}

	bp := newCompactRankSelectFromOwnedWords(words, bitLen)

	// Step 3: Build per-word min-excess summary and O(1) superblock Sparse Table.
	wordMin := make([]int32, numWords)
	runningEx := int32(0)
	for w := 0; w < numWords; w++ {
		limit := 64
		if (w+1)*64 > bitLen {
			limit = bitLen - w*64
		}
		wMin := int32(1<<31 - 1)
		word := words[w]
		fullBytes := limit >> 3
		for b := 0; b < fullBytes; b++ {
			bv := uint8(word >> uint(b*8))
			cand := runningEx + int32(byteMinExcess[bv])
			if cand < wMin {
				wMin = cand
			}
			runningEx += int32(byteExcessTotal[bv])
		}
		for bit := fullBytes * 8; bit < limit; bit++ {
			if (word & (uint64(1) << uint(bit))) != 0 {
				runningEx++
			} else {
				runningEx--
			}
			if runningEx < wMin {
				wMin = runningEx
			}
		}
		wordMin[w] = wMin
	}

	numSB := (numWords + rmqSuperBlockWords - 1) / rmqSuperBlockWords
	sbMin := make([]int32, numSB)
	for s := 0; s < numSB; s++ {
		wStart := s * rmqSuperBlockWords
		wEnd := wStart + rmqSuperBlockWords
		if wEnd > numWords {
			wEnd = numWords
		}
		m := wordMin[wStart]
		for w := wStart + 1; w < wEnd; w++ {
			if wordMin[w] < m {
				m = wordMin[w]
			}
		}
		sbMin[s] = m
	}

	var sbSparse [][]int32
	if numSB > 0 {
		levels := bits.Len(uint(numSB))
		sbSparse = make([][]int32, levels)
		sbSparse[0] = make([]int32, numSB)
		for s := 0; s < numSB; s++ {
			sbSparse[0][s] = int32(s)
		}
		for k := 1; k < levels; k++ {
			span := 1 << uint(k)
			half := 1 << uint(k-1)
			rowLen := numSB - span + 1
			row := make([]int32, rowLen)
			prev := sbSparse[k-1]
			for i := 0; i < rowLen; i++ {
				leftSB := prev[i]
				rightSB := prev[i+half]
				// Strict <= preserves leftmost superblock on tie!
				if sbMin[leftSB] <= sbMin[rightSB] {
					row[i] = leftSB
				} else {
					row[i] = rightSB
				}
			}
			sbSparse[k] = row
		}
	}

	return &SuccinctRMQ{
		n:        n,
		bp:       bp,
		wordMin:  wordMin,
		sbMin:    sbMin,
		sbSparse: sbSparse,
	}
}

// Len returns the length n of the original sequence.
func (rmq *SuccinctRMQ) Len() int {
	if rmq == nil {
		return 0
	}
	return rmq.n
}

// BitLen returns the length (2n) of the balanced-parentheses bitvector.
func (rmq *SuccinctRMQ) BitLen() int {
	if rmq == nil || rmq.bp == nil {
		return 0
	}
	return rmq.bp.BitLen()
}

// ByteSize returns the total memory footprint in bytes (containing zero copies of the original []int64).
func (rmq *SuccinctRMQ) ByteSize() int {
	if rmq == nil {
		return 0
	}
	sz := int(unsafe.Sizeof(*rmq)) + rmq.bp.ByteSize()
	sz += len(rmq.wordMin)*4 + len(rmq.sbMin)*4
	for _, row := range rmq.sbSparse {
		sz += int(unsafe.Sizeof(row)) + len(row)*4
	}
	return sz
}

// Excess returns the prefix excess (#open - #close) after bit position pos (0 <= pos < 2n),
// or 0 if pos is out of range.
func (rmq *SuccinctRMQ) Excess(pos int) int {
	if rmq == nil || pos < 0 || pos >= 2*rmq.n {
		return 0
	}
	ones := rmq.bp.Rank1(pos + 1)
	return 2*ones - (pos + 1)
}

func (rmq *SuccinctRMQ) prefixExcessBefore(pos int) int32 {
	if pos <= 0 {
		return 0
	}
	ones := rmq.bp.Rank1(pos)
	return int32(2*ones - pos)
}

// minExcessInWordSubrange returns (minExcess, leftmostBitPos) within word w for bit offsets [loBit..hiBit] inclusive.
func (rmq *SuccinctRMQ) minExcessInWordSubrange(w int, loBit, hiBit int) (int32, int) {
	word := rmq.bp.words[w]
	baseBit := w << 6
	ex := rmq.prefixExcessBefore(baseBit + loBit)
	bestEx := int32(1<<31 - 1)
	bestPos := baseBit + loBit

	b := loBit
	// Align to byte boundary.
	for b <= hiBit && (b&7) != 0 {
		if (word & (uint64(1) << uint(b))) != 0 {
			ex++
		} else {
			ex--
		}
		if ex < bestEx {
			bestEx = ex
			bestPos = baseBit + b
		}
		b++
	}
	// Process full bytes via lookup table.
	for b+7 <= hiBit {
		bv := uint8(word >> uint(b))
		cand := ex + int32(byteMinExcess[bv])
		if cand < bestEx {
			bestEx = cand
			bestPos = baseBit + b + int(byteMinExcessPos[bv])
		}
		ex += int32(byteExcessTotal[bv])
		b += 8
	}
	// Process remaining tail bits.
	for ; b <= hiBit; b++ {
		if (word & (uint64(1) << uint(b))) != 0 {
			ex++
		} else {
			ex--
		}
		if ex < bestEx {
			bestEx = ex
			bestPos = baseBit + b
		}
	}
	return bestEx, bestPos
}

func (rmq *SuccinctRMQ) wordBitLimit(w int) int {
	hi := 63
	if (w<<6)+hi >= 2*rmq.n {
		hi = 2*rmq.n - (w << 6) - 1
	}
	return hi
}

func (rmq *SuccinctRMQ) querySparseSuperBlock(sbL, sbR int) int {
	span := sbR - sbL + 1
	k := bits.Len(uint(span)) - 1
	leftSB := rmq.sbSparse[k][sbL]
	rightSB := rmq.sbSparse[k][sbR-(1<<uint(k))+1]
	if rmq.sbMin[leftSB] <= rmq.sbMin[rightSB] {
		return int(leftSB)
	}
	return int(rightSB)
}

func (rmq *SuccinctRMQ) minWordInRange(wL, wR int) int {
	if wL == wR {
		return wL
	}
	sbL := wL / rmqSuperBlockWords
	sbR := wR / rmqSuperBlockWords
	if sbL == sbR {
		bestW := wL
		bestVal := rmq.wordMin[wL]
		for w := wL + 1; w <= wR; w++ {
			if rmq.wordMin[w] < bestVal {
				bestVal = rmq.wordMin[w]
				bestW = w
			}
		}
		return bestW
	}

	bestW := wL
	bestVal := rmq.wordMin[wL]
	leftEnd := (sbL + 1) * rmqSuperBlockWords
	for w := wL + 1; w < leftEnd; w++ {
		if rmq.wordMin[w] < bestVal {
			bestVal = rmq.wordMin[w]
			bestW = w
		}
	}

	if sbL+1 <= sbR-1 {
		midSB := rmq.querySparseSuperBlock(sbL+1, sbR-1)
		if rmq.sbMin[midSB] < bestVal {
			mStart := midSB * rmqSuperBlockWords
			mEnd := mStart + rmqSuperBlockWords
			for w := mStart; w < mEnd; w++ {
				if rmq.wordMin[w] < bestVal {
					bestVal = rmq.wordMin[w]
					bestW = w
				}
			}
		}
	}

	rightStart := sbR * rmqSuperBlockWords
	for w := rightStart; w <= wR; w++ {
		if rmq.wordMin[w] < bestVal {
			bestVal = rmq.wordMin[w]
			bestW = w
		}
	}
	return bestW
}

// RangeMinIndex returns argmin_{i in [l..r]} values[i] (breaking ties to the smallest index i)
// in O(1) time without storing the original values slice, or -1 if [l, r] is invalid.
func (rmq *SuccinctRMQ) RangeMinIndex(l, r int) int {
	if rmq == nil || l < 0 || r < l || r >= rmq.n {
		return -1
	}
	if l == r {
		return l
	}
	pL := rmq.bp.Select0(l)
	pR := rmq.bp.Select0(r)
	wL := pL >> 6
	wR := pR >> 6

	var bestPos int
	if wL == wR {
		_, bestPos = rmq.minExcessInWordSubrange(wL, pL&63, pR&63)
		return rmq.bp.Rank0(bestPos)
	}

	bestEx, bestPos := rmq.minExcessInWordSubrange(wL, pL&63, 63)
	if wL+1 <= wR-1 {
		midW := rmq.minWordInRange(wL+1, wR-1)
		if rmq.wordMin[midW] < bestEx {
			bestEx, bestPos = rmq.minExcessInWordSubrange(midW, 0, rmq.wordBitLimit(midW))
		}
	}
	rEx, rPos := rmq.minExcessInWordSubrange(wR, 0, pR&63)
	if rEx < bestEx {
		bestPos = rPos
	}
	return rmq.bp.Rank0(bestPos)
}

// FindClose returns the matching ')' bit position for the '(' at openPos, or -1 if invalid.
func (rmq *SuccinctRMQ) FindClose(openPos int) int {
	if rmq == nil || openPos < 0 || openPos >= 2*rmq.n || !rmq.bp.Get(openPos) {
		return -1
	}
	target := int32(rmq.Excess(openPos) - 1)
	start := openPos + 1
	if start >= 2*rmq.n {
		return -1
	}

	wStart := start >> 6
	word := rmq.bp.words[wStart]
	ex := rmq.prefixExcessBefore(start)
	wLim := rmq.wordBitLimit(wStart)
	for bit := start & 63; bit <= wLim; bit++ {
		if (word & (uint64(1) << uint(bit))) != 0 {
			ex++
		} else {
			ex--
			if ex <= target {
				return (wStart << 6) + bit
			}
		}
	}

	numWords := len(rmq.wordMin)
	w := wStart + 1
	for w < numWords {
		if (w%rmqSuperBlockWords) == 0 && rmq.sbMin[w/rmqSuperBlockWords] > target {
			w += rmqSuperBlockWords
			continue
		}
		if rmq.wordMin[w] <= target {
			ex = rmq.prefixExcessBefore(w << 6)
			wd := rmq.bp.words[w]
			lim := rmq.wordBitLimit(w)
			for bit := 0; bit <= lim; bit++ {
				if (wd & (uint64(1) << uint(bit))) != 0 {
					ex++
				} else {
					ex--
					if ex <= target {
						return (w << 6) + bit
					}
				}
			}
		}
		w++
	}
	return -1
}

// lastIndexAtOrBelowExcess finds the largest index k <= hiPos where E(k) <= target, or -1 if none.
func (rmq *SuccinctRMQ) lastIndexAtOrBelowExcess(hiPos int, target int32) int {
	if hiPos < 0 {
		return -1
	}
	wHi := hiPos >> 6
	ex := int32(rmq.Excess(hiPos))
	wd := rmq.bp.words[wHi]
	for bit := hiPos & 63; bit >= 0; bit-- {
		if ex <= target {
			return (wHi << 6) + bit
		}
		if (wd & (uint64(1) << uint(bit))) != 0 {
			ex--
		} else {
			ex++
		}
	}

	w := wHi - 1
	for w >= 0 {
		if (w%rmqSuperBlockWords) == rmqSuperBlockWords-1 && rmq.sbMin[w/rmqSuperBlockWords] > target {
			w -= rmqSuperBlockWords
			continue
		}
		if rmq.wordMin[w] <= target {
			lim := rmq.wordBitLimit(w)
			ex = int32(rmq.Excess((w << 6) + lim))
			word := rmq.bp.words[w]
			for bit := lim; bit >= 0; bit-- {
				if ex <= target {
					return (w << 6) + bit
				}
				if (word & (uint64(1) << uint(bit))) != 0 {
					ex--
				} else {
					ex++
				}
			}
		}
		w--
	}
	return -1
}

// FindOpen returns the matching '(' bit position for the ')' at closePos, or -1 if invalid.
func (rmq *SuccinctRMQ) FindOpen(closePos int) int {
	if rmq == nil || closePos <= 0 || closePos >= 2*rmq.n || rmq.bp.Get(closePos) {
		return -1
	}
	target := int32(rmq.Excess(closePos))
	prev := rmq.lastIndexAtOrBelowExcess(closePos-1, target)
	if prev < 0 {
		if target == 0 {
			return 0
		}
		return -1
	}
	return prev + 1
}

// Enclose returns the bit position of the '(' that most tightly encloses the parenthesis at pos
// (or -1 if pos is at the top level or out of range).
func (rmq *SuccinctRMQ) Enclose(pos int) int {
	if rmq == nil || pos < 0 || pos >= 2*rmq.n {
		return -1
	}
	openPos := pos
	if !rmq.bp.Get(pos) {
		openPos = rmq.FindOpen(pos)
	}
	if openPos <= 0 {
		return -1
	}
	exBefore := rmq.prefixExcessBefore(openPos)
	if exBefore <= 0 {
		return -1
	}
	target := exBefore - 1
	prev := rmq.lastIndexAtOrBelowExcess(openPos-2, target)
	if prev < 0 {
		return 0
	}
	return prev + 1
}

// ============================================================================
// 3. Full LOUDS Tree Navigation (LOUDSNavigator) over 2n+1 Succinct Bitvectors
// ============================================================================

// LOUDSNavigator provides complete ordinal/cardinal tree navigation over a succinct 2n+1 bitvector
// backed by CompactRankSelect. Nodes are numbered 0..NodeCount-1 in BFS level-order (root == 0).
type LOUDSNavigator struct {
	NodeCount int                `json:"node_count"`
	Bits      *CompactRankSelect `json:"-"`
}

// BuildLOUDSNavigator builds a succinct 2n+1 bitvector LOUDSNavigator from BFS adjacency lists.
func BuildLOUDSNavigator(bfsChildren [][]int) *LOUDSNavigator {
	n := len(bfsChildren)
	if n == 0 {
		return &LOUDSNavigator{
			NodeCount: 0,
			Bits:      NewCompactRankSelect([]bool{false}),
		}
	}
	raw := make([]bool, 0, 2*n+1)
	// Super-root "10" followed by "1^deg(u) 0" for u = 0..n-1 (2 + (n-1) + n = 2n+1 bits).
	raw = append(raw, true, false)
	for u := 0; u < n; u++ {
		deg := len(bfsChildren[u])
		for k := 0; k < deg; k++ {
			raw = append(raw, true)
		}
		raw = append(raw, false)
	}
	return &LOUDSNavigator{
		NodeCount: n,
		Bits:      NewCompactRankSelect(raw),
	}
}

// BitLen returns the exact LOUDS bit length (2n+1 for n >= 1).
func (nav *LOUDSNavigator) BitLen() int {
	if nav == nil || nav.Bits == nil {
		return 0
	}
	return nav.Bits.BitLen()
}

// Degree returns the number of children of node u in O(1) time.
func (nav *LOUDSNavigator) Degree(u int) int {
	if nav == nil || u < 0 || u >= nav.NodeCount {
		return 0
	}
	zStart := nav.Bits.Select0(u)
	zEnd := nav.Bits.Select0(u + 1)
	if zStart < 0 || zEnd < 0 {
		return 0
	}
	return zEnd - zStart - 1
}

// Parent returns the BFS node index of the parent of u, or -1 if u == 0 (root) or out of range.
func (nav *LOUDSNavigator) Parent(u int) int {
	if nav == nil || u <= 0 || u >= nav.NodeCount {
		return -1
	}
	onePos := nav.Bits.Select1(u)
	if onePos < 0 {
		return -1
	}
	return nav.Bits.Rank0(onePos) - 1
}

// FirstChild returns the BFS node index of the first child of u, or -1 if u is a leaf.
func (nav *LOUDSNavigator) FirstChild(u int) int {
	if nav == nil || u < 0 || u >= nav.NodeCount {
		return -1
	}
	zStart := nav.Bits.Select0(u)
	if zStart < 0 || !nav.Bits.Get(zStart+1) {
		return -1
	}
	return nav.Bits.Rank1(zStart + 1)
}

// LastChild returns the BFS node index of the last child of u, or -1 if u is a leaf.
func (nav *LOUDSNavigator) LastChild(u int) int {
	if nav == nil || u < 0 || u >= nav.NodeCount {
		return -1
	}
	zEnd := nav.Bits.Select0(u + 1)
	if zEnd <= 0 || !nav.Bits.Get(zEnd-1) {
		return -1
	}
	return nav.Bits.Rank1(zEnd - 1)
}

// NextSibling returns the BFS node index of the next sibling of u, or -1 if u is the root or last child.
func (nav *LOUDSNavigator) NextSibling(u int) int {
	if nav == nil || u <= 0 || u >= nav.NodeCount {
		return -1
	}
	onePos := nav.Bits.Select1(u)
	if onePos < 0 || !nav.Bits.Get(onePos+1) {
		return -1
	}
	return u + 1
}

// ChildRank returns the 0-based ordinal rank of u among its parent's children
// (so FirstChild(Parent(u)) + ChildRank(u) == u), or -1 if u is the root or out of range.
func (nav *LOUDSNavigator) ChildRank(u int) int {
	if nav == nil || u <= 0 || u >= nav.NodeCount {
		return -1
	}
	onePos := nav.Bits.Select1(u)
	if onePos < 0 {
		return -1
	}
	pIdx := nav.Bits.Rank0(onePos) - 1
	pZero := nav.Bits.Select0(pIdx)
	return onePos - pZero - 1
}

// SubtreeSize returns the total number of nodes in the subtree rooted at u (including u itself),
// or 0 if u is out of range.
func (nav *LOUDSNavigator) SubtreeSize(u int) int {
	if nav == nil || u < 0 || u >= nav.NodeCount {
		return 0
	}
	if u == 0 {
		return nav.NodeCount
	}
	deg := nav.Degree(u)
	if deg == 0 {
		return 1
	}
	fc := nav.FirstChild(u)
	var stackBuf [64][2]int
	stack := stackBuf[:0]
	stack = append(stack, [2]int{fc, fc + deg})
	total := 1
	for len(stack) > 0 {
		rng := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		total += rng[1] - rng[0]
		for c := rng[0]; c < rng[1]; c++ {
			d := nav.Degree(c)
			if d > 0 {
				cf := nav.FirstChild(c)
				stack = append(stack, [2]int{cf, cf + d})
			}
		}
	}
	return total
}

// LCA returns the BFS node index of the Lowest Common Ancestor of u and v in O(depth) time
// and 0 heap allocations by exploiting BFS level-order monotonicity (max(u, v) is never above min(u, v)).
func (nav *LOUDSNavigator) LCA(u, v int) int {
	if nav == nil || u < 0 || u >= nav.NodeCount || v < 0 || v >= nav.NodeCount {
		return -1
	}
	for u != v {
		if u > v {
			u = nav.Parent(u)
		} else {
			v = nav.Parent(v)
		}
	}
	return u
}
