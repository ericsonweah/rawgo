package fmindex

import (
	"math/bits"
	"sort"
)

const defaultWaveletSampleRate = 16

// wtBitVector is a compact 64-bit word bitvector with 512-bit superblock and
// 64-bit block cumulative popcount directory for O(1), zero-allocation Rank0/Rank1.
type wtBitVector struct {
	words  []uint64
	super  []uint32 // super[s] = popcount in words[0 : s*8]
	blocks []uint16 // blocks[w] = popcount in words[(w&^7) : w] (0..512)
	bitLen int
	ones   int
}

func newWTBitVector(words []uint64, bitLen int) wtBitVector {
	if bitLen <= 0 {
		return wtBitVector{}
	}
	needWords := (bitLen + 63) >> 6
	if len(words) > needWords {
		words = words[:needWords]
	}
	if rem := uint(bitLen & 63); rem != 0 && len(words) > 0 {
		words[len(words)-1] &= (uint64(1) << rem) - 1
	}
	numSuper := (len(words) + 7) >> 3
	super := make([]uint32, numSuper)
	blocks := make([]uint16, len(words))
	total := 0
	for s := 0; s < numSuper; s++ {
		super[s] = uint32(total)
		base := s << 3
		end := base + 8
		if end > len(words) {
			end = len(words)
		}
		local := 0
		for w := base; w < end; w++ {
			blocks[w] = uint16(local)
			cnt := bits.OnesCount64(words[w])
			local += cnt
			total += cnt
		}
	}
	return wtBitVector{
		words:  words,
		super:  super,
		blocks: blocks,
		bitLen: bitLen,
		ones:   total,
	}
}

func (bv *wtBitVector) get(i int) bool {
	return (bv.words[i>>6]>>(uint(i)&63))&1 != 0
}

// rank1 returns the count of 1-bits in [0, i).
func (bv *wtBitVector) rank1(i int) int {
	if i <= 0 {
		return 0
	}
	if i >= bv.bitLen {
		return bv.ones
	}
	w := i >> 6
	rem := uint(i & 63)
	mask := (uint64(1) << rem) - 1
	return int(bv.super[w>>3]) + int(bv.blocks[w]) + bits.OnesCount64(bv.words[w]&mask)
}

func (bv *wtBitVector) byteSize() int {
	return len(bv.words)*8 + len(bv.super)*4 + len(bv.blocks)*2 + 24
}

type waveletNode struct {
	bv    wtBitVector
	left  int32 // -1 if leaf
	right int32 // -1 if leaf
	lo    uint16
	hi    uint16 // [lo, hi) over compact alphabet codes
}

type waveletTree struct {
	nodes []waveletNode
	sigma int
	n     int
}

func buildWaveletTree(codes []uint16, sigma int) waveletTree {
	wt := waveletTree{
		sigma: sigma,
		n:     len(codes),
	}
	if len(codes) == 0 || sigma <= 0 {
		return wt
	}
	wt.nodes = make([]waveletNode, 0, 2*sigma)
	wt.buildRec(codes, 0, uint16(sigma))
	return wt
}

func (wt *waveletTree) buildRec(seq []uint16, lo, hi uint16) int32 {
	idx := int32(len(wt.nodes))
	wt.nodes = append(wt.nodes, waveletNode{
		left:  -1,
		right: -1,
		lo:    lo,
		hi:    hi,
	})
	if hi-lo <= 1 {
		return idx
	}
	mid := lo + (hi-lo)/2
	words := make([]uint64, (len(seq)+63)>>6)
	leftCap := 0
	for _, c := range seq {
		if c < mid {
			leftCap++
		}
	}
	leftSeq := make([]uint16, 0, leftCap)
	rightSeq := make([]uint16, 0, len(seq)-leftCap)
	for i, c := range seq {
		if c < mid {
			leftSeq = append(leftSeq, c)
		} else {
			words[i>>6] |= uint64(1) << uint(i&63)
			rightSeq = append(rightSeq, c)
		}
	}
	wt.nodes[idx].bv = newWTBitVector(words, len(seq))
	if len(leftSeq) > 0 {
		wt.nodes[idx].left = wt.buildRec(leftSeq, lo, mid)
	} else {
		wt.nodes[idx].left = wt.buildEmptyRec(lo, mid)
	}
	if len(rightSeq) > 0 {
		wt.nodes[idx].right = wt.buildRec(rightSeq, mid, hi)
	} else {
		wt.nodes[idx].right = wt.buildEmptyRec(mid, hi)
	}
	return idx
}

func (wt *waveletTree) buildEmptyRec(lo, hi uint16) int32 {
	idx := int32(len(wt.nodes))
	wt.nodes = append(wt.nodes, waveletNode{
		left:  -1,
		right: -1,
		lo:    lo,
		hi:    hi,
	})
	if hi-lo <= 1 {
		return idx
	}
	mid := lo + (hi-lo)/2
	wt.nodes[idx].left = wt.buildEmptyRec(lo, mid)
	wt.nodes[idx].right = wt.buildEmptyRec(mid, hi)
	return idx
}

// rank returns occurrences of compact code in seq[0:pos].
func (wt *waveletTree) rank(code uint16, pos int) int {
	if pos <= 0 || len(wt.nodes) == 0 {
		return 0
	}
	if pos > wt.n {
		pos = wt.n
	}
	u := int32(0)
	for {
		nd := &wt.nodes[u]
		if nd.hi-nd.lo <= 1 {
			return pos
		}
		mid := nd.lo + (nd.hi-nd.lo)/2
		r1 := nd.bv.rank1(pos)
		if code < mid {
			pos = pos - r1
			u = nd.left
		} else {
			pos = r1
			u = nd.right
		}
		if pos == 0 {
			return 0
		}
	}
}

// accessCode returns seq[pos].
func (wt *waveletTree) accessCode(pos int) uint16 {
	u := int32(0)
	for {
		nd := &wt.nodes[u]
		if nd.hi-nd.lo <= 1 {
			return nd.lo
		}
		r1 := nd.bv.rank1(pos)
		if !nd.bv.get(pos) {
			pos = pos - r1
			u = nd.left
		} else {
			pos = r1
			u = nd.right
		}
	}
}

// accessAndRank returns (code = seq[pos], rankBefore = count of code in seq[0:pos])
// in a single root-to-leaf walk for zero-allocation LF-mapping steps.
func (wt *waveletTree) accessAndRank(pos int) (uint16, int) {
	u := int32(0)
	for {
		nd := &wt.nodes[u]
		if nd.hi-nd.lo <= 1 {
			return nd.lo, pos
		}
		r1 := nd.bv.rank1(pos)
		if !nd.bv.get(pos) {
			pos = pos - r1
			u = nd.left
		} else {
			pos = r1
			u = nd.right
		}
	}
}

// rankAndRangeCountLess returns:
//   - rankL: count of code in seq[0:l]
//   - eq:    count of code in seq[l:r]
//   - lt:    count of symbols strictly smaller than code in seq[l:r]
//
// in a single O(log sigma) root-to-leaf walk.
func (wt *waveletTree) rankAndRangeCountLess(l, r int, code uint16) (rankL, eq, lt int) {
	if l >= r || len(wt.nodes) == 0 {
		return wt.rank(code, l), 0, 0
	}
	u := int32(0)
	curL, curR := l, r
	for {
		nd := &wt.nodes[u]
		if nd.hi-nd.lo <= 1 {
			return curL, curR - curL, lt
		}
		mid := nd.lo + (nd.hi-nd.lo)/2
		onesL := nd.bv.rank1(curL)
		onesR := nd.bv.rank1(curR)
		zerosL := curL - onesL
		zerosR := curR - onesR
		if code < mid {
			curL = zerosL
			curR = zerosR
			u = nd.left
		} else {
			lt += zerosR - zerosL
			curL = onesL
			curR = onesR
			u = nd.right
		}
	}
}

type wtDistinctEntry struct {
	code  uint16
	rankL int
	eq    int
	lt    int
}

// collectNonSentinelInRange appends all non-sentinel codes (code > 0) occurring in seq[l:r],
// along with their exact (rankL, eq, lt) values, pruning empty subtrees in O(k_active log sigma).
func (wt *waveletTree) collectNonSentinelInRange(l, r int, dst []wtDistinctEntry) []wtDistinctEntry {
	if l >= r || len(wt.nodes) == 0 {
		return dst
	}
	return wt.collectRec(0, l, r, 0, dst)
}

func (wt *waveletTree) collectRec(u int32, l, r, ltAcc int, dst []wtDistinctEntry) []wtDistinctEntry {
	if l >= r || u < 0 {
		return dst
	}
	nd := &wt.nodes[u]
	if nd.hi-nd.lo <= 1 {
		if nd.lo > 0 { // exclude sentinel code 0
			dst = append(dst, wtDistinctEntry{
				code:  nd.lo,
				rankL: l,
				eq:    r - l,
				lt:    ltAcc,
			})
		}
		return dst
	}
	onesL := nd.bv.rank1(l)
	onesR := nd.bv.rank1(r)
	zerosL := l - onesL
	zerosR := r - onesR
	if zerosR > zerosL {
		dst = wt.collectRec(nd.left, zerosL, zerosR, ltAcc, dst)
	}
	if onesR > onesL {
		dst = wt.collectRec(nd.right, onesL, onesR, ltAcc+(zerosR-zerosL), dst)
	}
	return dst
}

func (wt *waveletTree) byteSize() int {
	sz := 24
	for i := range wt.nodes {
		sz += wt.nodes[i].bv.byteSize() + 16
	}
	return sz
}

// WaveletFMIndex is a compressed Ferragina-Manzini full-text index backed by an SA-IS
// BWT Wavelet Tree and sampled SA/ISA checkpoints, answering O(|P| log sigma) Count,
// Locate, and lossless Extract queries without storing the raw text.
type WaveletFMIndex struct {
	SampleRate int

	textLen        int
	sigma          int
	symToCode      [257]int16
	codeToSym      []uint16
	cTable         []int
	wt             waveletTree
	saSampleBits   wtBitVector
	sampledSA      []int
	isaCheckpoints []int // isaCheckpoints[k] = ISA[k * SampleRate] for k*SampleRate < textLen
	isaEnd         int   // ISA[textLen] (always 0 for sentinel $)
}

// BuildWaveletFMIndex constructs a Wavelet-Tree-backed FM-Index over text using O(N) SA-IS
// suffix sorting and sampled SA/ISA checkpoints (default SampleRate = 16).
// Raw text is never retained inside WaveletFMIndex.
func BuildWaveletFMIndex(text []byte, sampleRate ...int) *WaveletFMIndex {
	sr := defaultWaveletSampleRate
	if len(sampleRate) > 0 && sampleRate[0] > 0 {
		sr = sampleRate[0]
	}

	n := len(text)
	sa, _, _ := SuffixArraySAIS(text)
	m := len(sa) // n + 1

	// Build compact lexicographic alphabet over active symbols (0 = sentinel $, 1..256 = bytes 0..255).
	var symFreq [257]int
	symFreq[0] = 1
	for _, b := range text {
		symFreq[int(b)+1]++
	}

	var symToCode [257]int16
	for i := range symToCode {
		symToCode[i] = -1
	}
	var codeToSym []uint16
	for sym := 0; sym < 257; sym++ {
		if symFreq[sym] > 0 {
			symToCode[sym] = int16(len(codeToSym))
			codeToSym = append(codeToSym, uint16(sym))
		}
	}
	sigma := len(codeToSym)
	cTable := make([]int, sigma+1)
	cum := 0
	for code, sym := range codeToSym {
		cTable[code] = cum
		cum += symFreq[sym]
	}
	cTable[sigma] = cum

	// Construct BWT in compact alphabet codes + sampled SA + sampled ISA checkpoints.
	bwtCodes := make([]uint16, m)
	sampleWords := make([]uint64, (m+63)>>6)
	sampledSA := make([]int, 0, n/sr+2)
	numISACheckpoints := 0
	if n > 0 {
		numISACheckpoints = (n-1)/sr + 1
	}
	isaCheckpoints := make([]int, numISACheckpoints)
	isaEnd := 0

	for r, pos := range sa {
		var sym int
		if pos == 0 {
			sym = 0
		} else {
			sym = int(text[pos-1]) + 1
		}
		bwtCodes[r] = uint16(symToCode[sym])

		if pos == n || pos%sr == 0 {
			sampleWords[r>>6] |= uint64(1) << uint(r&63)
			sampledSA = append(sampledSA, pos)
		}
		if pos == n {
			isaEnd = r
		} else if pos%sr == 0 {
			isaCheckpoints[pos/sr] = r
		}
	}

	return &WaveletFMIndex{
		SampleRate:     sr,
		textLen:        n,
		sigma:          sigma,
		symToCode:      symToCode,
		codeToSym:      codeToSym,
		cTable:         cTable,
		wt:             buildWaveletTree(bwtCodes, sigma),
		saSampleBits:   newWTBitVector(sampleWords, m),
		sampledSA:      sampledSA,
		isaCheckpoints: isaCheckpoints,
		isaEnd:         isaEnd,
	}
}

// TextLen returns the byte length of the indexed text.
func (idx *WaveletFMIndex) TextLen() int {
	if idx == nil {
		return 0
	}
	return idx.textLen
}

// AlphabetSize returns the active alphabet cardinality (including the sentinel).
func (idx *WaveletFMIndex) AlphabetSize() int {
	if idx == nil {
		return 0
	}
	return idx.sigma
}

// ByteSize returns the approximate in-memory footprint in bytes of the compressed index.
func (idx *WaveletFMIndex) ByteSize() int {
	if idx == nil {
		return 0
	}
	return idx.wt.byteSize() +
		idx.saSampleBits.byteSize() +
		len(idx.sampledSA)*8 +
		len(idx.isaCheckpoints)*8 +
		len(idx.cTable)*8 +
		len(idx.codeToSym)*2 +
		len(idx.symToCode)*2 + 64
}

func (idx *WaveletFMIndex) backwardInterval(pattern []byte) (int, int) {
	if idx == nil || len(pattern) == 0 || len(pattern) > idx.textLen {
		return 0, 0
	}
	sp := 0
	ep := idx.textLen + 1
	for i := len(pattern) - 1; i >= 0; i-- {
		c := idx.symToCode[int(pattern[i])+1]
		if c < 0 {
			return 0, 0
		}
		code := uint16(c)
		base := idx.cTable[code]
		sp = base + idx.wt.rank(code, sp)
		ep = base + idx.wt.rank(code, ep)
		if sp >= ep {
			return 0, 0
		}
	}
	return sp, ep
}

func (idx *WaveletFMIndex) locateRow(r int) int {
	steps := 0
	for !idx.saSampleBits.get(r) {
		code, rnk := idx.wt.accessAndRank(r)
		r = idx.cTable[code] + rnk
		steps++
	}
	return idx.sampledSA[idx.saSampleBits.rank1(r)] + steps
}

// Count returns the exact number of occurrences of pattern in O(|P| log sigma) time
// with zero heap allocations.
func (idx *WaveletFMIndex) Count(pattern []byte) int {
	sp, ep := idx.backwardInterval(pattern)
	return ep - sp
}

// Locate returns all 0-based byte offsets of pattern in the indexed text in sorted order.
func (idx *WaveletFMIndex) Locate(pattern []byte) []int {
	sp, ep := idx.backwardInterval(pattern)
	if sp >= ep {
		return nil
	}
	out := make([]int, ep-sp)
	for r := sp; r < ep; r++ {
		out[r-sp] = idx.locateRow(r)
	}
	sort.Ints(out)
	return out
}

// Extract losslessly reconstructs text[pos : min(pos+length, TextLen)] directly from the
// Wavelet Tree BWT and sampled ISA checkpoints without storing raw text.
func (idx *WaveletFMIndex) Extract(pos, length int) []byte {
	if idx == nil || pos < 0 || length <= 0 || pos >= idx.textLen {
		return nil
	}
	end := pos + length
	if end > idx.textLen {
		end = idx.textLen
		length = end - pos
	}

	nextBlk := (end + idx.SampleRate - 1) / idx.SampleRate
	anchorPos := nextBlk * idx.SampleRate
	var row int
	if anchorPos >= idx.textLen || nextBlk >= len(idx.isaCheckpoints) {
		anchorPos = idx.textLen
		row = idx.isaEnd
	} else {
		row = idx.isaCheckpoints[nextBlk]
	}

	for k := anchorPos; k > end; k-- {
		code, rnk := idx.wt.accessAndRank(row)
		row = idx.cTable[code] + rnk
	}

	out := make([]byte, length)
	for i := length - 1; i >= 0; i-- {
		code, rnk := idx.wt.accessAndRank(row)
		sym := idx.codeToSym[code]
		out[i] = byte(sym - 1)
		row = idx.cTable[code] + rnk
	}
	return out
}

// BidiInterval represents a synchronized forward and reverse BWT suffix array interval
// [Sp, Ep) in SA(T$) and [SpRev, EpRev) in SA(reverse(T)$).
type BidiInterval struct {
	Sp    int `json:"sp"`
	Ep    int `json:"ep"`
	SpRev int `json:"sp_rev"`
	EpRev int `json:"ep_rev"`
}

// Size returns the number of matching occurrences represented by the interval.
func (iv BidiInterval) Size() int {
	if iv.Ep <= iv.Sp {
		return 0
	}
	return iv.Ep - iv.Sp
}

// KMismatchMatch records a text offset matching a query pattern within k Hamming mismatches.
type KMismatchMatch struct {
	Offset     int `json:"offset"`
	Mismatches int `json:"mismatches"`
}

// MaximalExactMatch records a left- and right-maximal exact common substring between
// the indexed text and a query byte slice.
type MaximalExactMatch struct {
	TextPos  int `json:"text_pos"`
	QueryPos int `json:"query_pos"`
	Length   int `json:"length"`
}

// BidirectionalFMIndex maintains synchronized forward and reverse Wavelet-Tree BWTs,
// supporting O(log sigma) ExtendLeft and ExtendRight transitions, Pigeonhole-seeded
// k-mismatch search (k <= 2), and Maximal Exact Matches (MEMs).
type BidirectionalFMIndex struct {
	SampleRate int

	fwd   *WaveletFMIndex
	wtRev waveletTree
}

// BuildBidirectionalFMIndex constructs a synchronized forward and reverse Wavelet-Tree
// FM-Index over text in O(N) SA-IS construction steps.
func BuildBidirectionalFMIndex(text []byte, sampleRate ...int) *BidirectionalFMIndex {
	fwd := BuildWaveletFMIndex(text, sampleRate...)
	n := len(text)
	revText := make([]byte, n)
	for i := 0; i < n; i++ {
		revText[i] = text[n-1-i]
	}
	saRev, _, _ := SuffixArraySAIS(revText)
	bwtRevCodes := make([]uint16, len(saRev))
	for r, pos := range saRev {
		var sym int
		if pos == 0 {
			sym = 0
		} else {
			sym = int(revText[pos-1]) + 1
		}
		bwtRevCodes[r] = uint16(fwd.symToCode[sym])
	}
	return &BidirectionalFMIndex{
		SampleRate: fwd.SampleRate,
		fwd:        fwd,
		wtRev:      buildWaveletTree(bwtRevCodes, fwd.sigma),
	}
}

// TextLen returns the byte length of the indexed text.
func (bi *BidirectionalFMIndex) TextLen() int {
	if bi == nil || bi.fwd == nil {
		return 0
	}
	return bi.fwd.textLen
}

// FullInterval returns the initial synchronized bidirectional interval covering the empty pattern.
func (bi *BidirectionalFMIndex) FullInterval() BidiInterval {
	if bi == nil || bi.fwd == nil {
		return BidiInterval{}
	}
	m := bi.fwd.textLen + 1
	return BidiInterval{Sp: 0, Ep: m, SpRev: 0, EpRev: m}
}

func (bi *BidirectionalFMIndex) extendLeftCode(iv BidiInterval, code uint16) (BidiInterval, bool) {
	if iv.Sp >= iv.Ep {
		return BidiInterval{}, false
	}
	rankL, eq, lt := bi.fwd.wt.rankAndRangeCountLess(iv.Sp, iv.Ep, code)
	if eq == 0 {
		return BidiInterval{}, false
	}
	newSp := bi.fwd.cTable[code] + rankL
	newSpRev := iv.SpRev + lt
	return BidiInterval{
		Sp:    newSp,
		Ep:    newSp + eq,
		SpRev: newSpRev,
		EpRev: newSpRev + eq,
	}, true
}

func (bi *BidirectionalFMIndex) extendRightCode(iv BidiInterval, code uint16) (BidiInterval, bool) {
	if iv.Sp >= iv.Ep {
		return BidiInterval{}, false
	}
	rankL, eq, lt := bi.wtRev.rankAndRangeCountLess(iv.SpRev, iv.EpRev, code)
	if eq == 0 {
		return BidiInterval{}, false
	}
	newSpRev := bi.fwd.cTable[code] + rankL
	newSp := iv.Sp + lt
	return BidiInterval{
		Sp:    newSp,
		Ep:    newSp + eq,
		SpRev: newSpRev,
		EpRev: newSpRev + eq,
	}, true
}

// ExtendLeft prepends byte c to the pattern represented by iv (P -> cP) in O(log sigma) time.
func (bi *BidirectionalFMIndex) ExtendLeft(iv BidiInterval, c byte) (BidiInterval, bool) {
	if bi == nil || bi.fwd == nil || iv.Sp >= iv.Ep {
		return BidiInterval{}, false
	}
	mapped := bi.fwd.symToCode[int(c)+1]
	if mapped < 0 {
		return BidiInterval{}, false
	}
	return bi.extendLeftCode(iv, uint16(mapped))
}

// ExtendRight appends byte c to the pattern represented by iv (P -> Pc) in O(log sigma) time.
func (bi *BidirectionalFMIndex) ExtendRight(iv BidiInterval, c byte) (BidiInterval, bool) {
	if bi == nil || bi.fwd == nil || iv.Sp >= iv.Ep {
		return BidiInterval{}, false
	}
	mapped := bi.fwd.symToCode[int(c)+1]
	if mapped < 0 {
		return BidiInterval{}, false
	}
	return bi.extendRightCode(iv, uint16(mapped))
}

// LocateInterval returns sorted 0-based text starting offsets for all occurrences in iv.
func (bi *BidirectionalFMIndex) LocateInterval(iv BidiInterval) []int {
	if bi == nil || bi.fwd == nil || iv.Sp >= iv.Ep {
		return nil
	}
	out := make([]int, iv.Ep-iv.Sp)
	for r := iv.Sp; r < iv.Ep; r++ {
		out[r-iv.Sp] = bi.fwd.locateRow(r)
	}
	sort.Ints(out)
	return out
}

// SearchKBoundedMismatches finds all substring occurrences of pattern in the indexed text with
// at most maxMismatches Hamming mismatches (optimized for k <= 2 via Pigeonhole seed partitioning
// and bidirectional ExtendLeft/ExtendRight switching). Results are sorted by ascending Offset.
func (bi *BidirectionalFMIndex) SearchKBoundedMismatches(pattern []byte, maxMismatches int) []KMismatchMatch {
	if bi == nil || bi.fwd == nil || len(pattern) == 0 || maxMismatches < 0 || len(pattern) > bi.fwd.textLen {
		return nil
	}
	m := len(pattern)
	if maxMismatches == 0 {
		offsets := bi.fwd.Locate(pattern)
		if len(offsets) == 0 {
			return nil
		}
		res := make([]KMismatchMatch, len(offsets))
		for i, off := range offsets {
			res[i] = KMismatchMatch{Offset: off, Mismatches: 0}
		}
		return res
	}

	bestByOffset := make(map[int]int)
	emit := func(iv BidiInterval, dist int) {
		for r := iv.Sp; r < iv.Ep; r++ {
			off := bi.fwd.locateRow(r)
			if prev, exists := bestByOffset[off]; !exists || dist < prev {
				bestByOffset[off] = dist
			}
		}
	}

	// Short patterns (m < maxMismatches + 1): direct Wavelet-Tree branch-and-bound.
	if m < maxMismatches+1 {
		bi.dfsRightRange(bi.FullInterval(), pattern, 0, m, 0, maxMismatches, emit)
		return finalizeKMismatchMatches(bestByOffset)
	}

	// Partition pattern[0:m] into s = maxMismatches + 1 contiguous non-empty seeds.
	// Every alignment with <= maxMismatches mismatches has a unique first exact seed p in [0..s-1]
	// where seed p has 0 mismatches and every earlier seed q < p has >= 1 mismatch.
	s := maxMismatches + 1
	bounds := make([]int, s+1)
	for i := 0; i <= s; i++ {
		bounds[i] = (i * m) / s
	}

	for p := 0; p < s; p++ {
		seedStart, seedEnd := bounds[p], bounds[p+1]
		iv := bi.FullInterval()
		exactOK := true
		for i := seedStart; i < seedEnd; i++ {
			var ok bool
			iv, ok = bi.ExtendRight(iv, pattern[i])
			if !ok {
				exactOK = false
				break
			}
		}
		if !exactOK {
			continue
		}

		// Extend LEFT across seeds p-1 down to 0, enforcing >= 1 mismatch in each seed q < p,
		// then switch direction and extend RIGHT across pattern[seedEnd:m] with remaining budget.
		var expandLeftSeeds func(q int, curIV BidiInterval, used int)
		expandLeftSeeds = func(q int, curIV BidiInterval, used int) {
			if q < 0 {
				if seedEnd == m {
					emit(curIV, used)
					return
				}
				bi.dfsRightRange(curIV, pattern, seedEnd, m, used, maxMismatches, emit)
				return
			}
			// Remaining seeds 0..q-1 each require >= 1 mismatch, so seed q can use at most
			// (maxMismatches - used - q) mismatches and must use at least 1 mismatch.
			maxInSeedQ := maxMismatches - used - q
			if maxInSeedQ < 1 {
				return
			}
			bi.dfsLeftSeedMin1(curIV, pattern, bounds[q], bounds[q+1]-1, 0, maxInSeedQ, func(nextIV BidiInterval, seedErrs int) {
				expandLeftSeeds(q-1, nextIV, used+seedErrs)
			})
		}
		expandLeftSeeds(p-1, iv, 0)
	}

	return finalizeKMismatchMatches(bestByOffset)
}

func finalizeKMismatchMatches(bestByOffset map[int]int) []KMismatchMatch {
	if len(bestByOffset) == 0 {
		return nil
	}
	res := make([]KMismatchMatch, 0, len(bestByOffset))
	for off, dist := range bestByOffset {
		res = append(res, KMismatchMatch{Offset: off, Mismatches: dist})
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].Offset < res[j].Offset
	})
	return res
}

// dfsLeftSeedMin1 extends left from idx = curPos down to seedStart, requiring at least 1
// and at most maxSeedErrs mismatches within this seed.
func (bi *BidirectionalFMIndex) dfsLeftSeedMin1(
	iv BidiInterval,
	pattern []byte,
	seedStart, curPos int,
	seedErrs, maxSeedErrs int,
	onDone func(BidiInterval, int),
) {
	if curPos < seedStart {
		if seedErrs >= 1 {
			onDone(iv, seedErrs)
		}
		return
	}
	remPositions := curPos - seedStart + 1
	if seedErrs == 0 && remPositions == 0 {
		return
	}
	wantSym := uint16(int(pattern[curPos]) + 1)
	wantMapped := bi.fwd.symToCode[wantSym]

	if seedErrs == maxSeedErrs {
		// Must match remaining characters in this seed exactly.
		cur := iv
		for i := curPos; i >= seedStart; i-- {
			var ok bool
			cur, ok = bi.ExtendLeft(cur, pattern[i])
			if !ok {
				return
			}
		}
		if seedErrs >= 1 {
			onDone(cur, seedErrs)
		}
		return
	}

	var stackBuf [64]wtDistinctEntry
	entries := bi.fwd.wt.collectNonSentinelInRange(iv.Sp, iv.Ep, stackBuf[:0])
	for _, e := range entries {
		addErr := 1
		if int16(e.code) == wantMapped {
			addErr = 0
		}
		nextErr := seedErrs + addErr
		if nextErr > maxSeedErrs {
			continue
		}
		// If this is the last character of the seed and nextErr == 0, prune immediately.
		if curPos == seedStart && nextErr == 0 {
			continue
		}
		newSp := bi.fwd.cTable[e.code] + e.rankL
		newSpRev := iv.SpRev + e.lt
		nextIV := BidiInterval{
			Sp:    newSp,
			Ep:    newSp + e.eq,
			SpRev: newSpRev,
			EpRev: newSpRev + e.eq,
		}
		bi.dfsLeftSeedMin1(nextIV, pattern, seedStart, curPos-1, nextErr, maxSeedErrs, onDone)
	}
}

// dfsRightRange extends right from idx = pos up to end-1 allowing total errors <= maxErrs.
func (bi *BidirectionalFMIndex) dfsRightRange(
	iv BidiInterval,
	pattern []byte,
	pos, end int,
	curErrs, maxErrs int,
	emit func(BidiInterval, int),
) {
	if pos >= end {
		emit(iv, curErrs)
		return
	}
	if curErrs == maxErrs {
		cur := iv
		for i := pos; i < end; i++ {
			var ok bool
			cur, ok = bi.ExtendRight(cur, pattern[i])
			if !ok {
				return
			}
		}
		emit(cur, curErrs)
		return
	}

	wantMapped := bi.fwd.symToCode[int(pattern[pos])+1]
	var stackBuf [64]wtDistinctEntry
	entries := bi.wtRev.collectNonSentinelInRange(iv.SpRev, iv.EpRev, stackBuf[:0])
	for _, e := range entries {
		addErr := 1
		if int16(e.code) == wantMapped {
			addErr = 0
		}
		if curErrs+addErr > maxErrs {
			continue
		}
		newSpRev := bi.fwd.cTable[e.code] + e.rankL
		newSp := iv.Sp + e.lt
		nextIV := BidiInterval{
			Sp:    newSp,
			Ep:    newSp + e.eq,
			SpRev: newSpRev,
			EpRev: newSpRev + e.eq,
		}
		bi.dfsRightRange(nextIV, pattern, pos+1, end, curErrs+addErr, maxErrs, emit)
	}
}

// FindMaximalExactMatches returns all left- and right-maximal exact matches (MEMs) of
// length >= minLen between the indexed text and query, sorted by (QueryPos, TextPos, Length).
func (bi *BidirectionalFMIndex) FindMaximalExactMatches(query []byte, minLen int) []MaximalExactMatch {
	if bi == nil || bi.fwd == nil || len(query) == 0 || bi.fwd.textLen == 0 {
		return nil
	}
	if minLen < 1 {
		minLen = 1
	}
	if len(query) < minLen || bi.fwd.textLen < minLen {
		return nil
	}

	var mems []MaximalExactMatch
	emitRightMaximalRange := func(subSp, subEp, qStart, curLen int, prevMapped int16) {
		if subSp >= subEp {
			return
		}
		if qStart > 0 && prevMapped >= 0 {
			_, eqPrev, _ := bi.fwd.wt.rankAndRangeCountLess(subSp, subEp, uint16(prevMapped))
			if eqPrev == subEp-subSp {
				return // Entire sub-interval is preceded by query[qStart-1] (not left-maximal).
			}
		}
		for r := subSp; r < subEp; r++ {
			if qStart > 0 && prevMapped >= 0 && bi.fwd.wt.accessCode(r) == uint16(prevMapped) {
				continue
			}
			mems = append(mems, MaximalExactMatch{
				TextPos:  bi.fwd.locateRow(r),
				QueryPos: qStart,
				Length:   curLen,
			})
		}
	}

	m := len(query)
	for qStart := 0; qStart <= m-minLen; qStart++ {
		var prevMapped int16 = -1
		if qStart > 0 {
			prevMapped = bi.fwd.symToCode[int(query[qStart-1])+1]
		}
		iv := bi.FullInterval()
		for qEnd := qStart; qEnd < m; qEnd++ {
			ivNext, ok := bi.ExtendRight(iv, query[qEnd])
			curLen := qEnd - qStart
			if !ok {
				if curLen >= minLen {
					emitRightMaximalRange(iv.Sp, iv.Ep, qStart, curLen, prevMapped)
				}
				iv = BidiInterval{}
				break
			}
			if curLen >= minLen && ivNext.Size() < iv.Size() {
				emitRightMaximalRange(iv.Sp, ivNext.Sp, qStart, curLen, prevMapped)
				emitRightMaximalRange(ivNext.Ep, iv.Ep, qStart, curLen, prevMapped)
			}
			iv = ivNext
		}
		fullLen := m - qStart
		if iv.Size() > 0 && fullLen >= minLen {
			emitRightMaximalRange(iv.Sp, iv.Ep, qStart, fullLen, prevMapped)
		}
	}

	sort.Slice(mems, func(i, j int) bool {
		if mems[i].QueryPos != mems[j].QueryPos {
			return mems[i].QueryPos < mems[j].QueryPos
		}
		if mems[i].TextPos != mems[j].TextPos {
			return mems[i].TextPos < mems[j].TextPos
		}
		return mems[i].Length < mems[j].Length
	})
	return mems
}
