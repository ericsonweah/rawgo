package sais

import (
	"bytes"
	"math/bits"
	"sort"
)

// Version is the semantic version of RawGo's standalone SA-IS & Enhanced Suffix Array primitive.
const Version = "v0.2.0"

// SupermaximalRepeat describes a substring that is both left- and right-maximal and is never a
// proper substring of any longer repeat (Abouelhoda, Kurtz & Ohlebusch 2004).
type SupermaximalRepeat struct {
	Substring string `json:"substring"`
	Length    int    `json:"length"`
	Count     int    `json:"count"`
	Positions []int  `json:"positions"`
}

const esaRMQBlockShift = 4
const esaRMQBlockSize = 1 << esaRMQBlockShift // 16 entries per RMQ block

// EnhancedSuffixArray combines a Nong–Zhang–Chan O(n) SA-IS suffix array, inverse suffix array,
// Kärkkäinen–Manzini–Puglisi O(n) Phi-LCP array, sentinel BWT, and an O(n)-space Block+Sparse-Table
// O(1)-query Range Minimum Query (RMQ) structure for Enhanced Suffix Array stringology.
type EnhancedSuffixArray struct {
	Data            []byte
	SA              []int
	ISA             []int
	LCP             []int
	BWT             []byte
	PrimaryBWTIndex int

	blockSparse [][]int // sparse table over 16-element LCP block minima
}

// BuildSAIS constructs the standard length-n suffix array (a permutation of 0..n-1) for arbitrary
// byte slices (including embedded 0x00 bytes) in O(n) worst-case time via Nong–Zhang–Chan SA-IS.
func BuildSAIS(data []byte) []int {
	n := len(data)
	if n == 0 {
		return []int{}
	}
	if n == 1 {
		return []int{0}
	}
	t := make([]int, n+1)
	for i, b := range data {
		t[i] = int(b) + 1
	}
	t[n] = 0
	saSentinel := saisCoreLinear(t, 257)
	out := make([]int, n)
	copy(out, saSentinel[1:])
	return out
}

// BuildSAISInt constructs the standard length-n suffix array (a permutation of 0..n-1) over an
// arbitrary integer alphabet (supporting negative, sparse, or dense int values) in O(n) time
// once rank-mapped, handling multi-level recursive LMS subproblems cleanly.
func BuildSAISInt(seq []int) []int {
	n := len(seq)
	if n == 0 {
		return []int{}
	}
	if n == 1 {
		return []int{0}
	}

	minV, maxV := seq[0], seq[0]
	for i := 1; i < n; i++ {
		if seq[i] < minV {
			minV = seq[i]
		}
		if seq[i] > maxV {
			maxV = seq[i]
		}
	}

	t := make([]int, n+1)
	var alphaSize int
	// Fast O(n) dense-range path when alphabet span fits within 4*n+256 without overflow.
	if maxV >= minV && uint64(maxV)-uint64(minV) <= uint64(4*n+256) {
		span := int(uint64(maxV) - uint64(minV))
		for i, v := range seq {
			t[i] = int(uint64(v)-uint64(minV)) + 1
		}
		t[n] = 0
		alphaSize = span + 2
	} else {
		// Coordinate-compress sparse/huge integer alphabets to 1..K (K <= n).
		sortedUnique := make([]int, n)
		copy(sortedUnique, seq)
		sort.Ints(sortedUnique)
		u := 0
		for i := 0; i < n; i++ {
			if i == 0 || sortedUnique[i] != sortedUnique[i-1] {
				sortedUnique[u] = sortedUnique[i]
				u++
			}
		}
		sortedUnique = sortedUnique[:u]
		for i, v := range seq {
			rank := sort.SearchInts(sortedUnique, v)
			t[i] = rank + 1
		}
		t[n] = 0
		alphaSize = u + 1
	}

	saSentinel := saisCoreLinear(t, alphaSize)
	out := make([]int, n)
	copy(out, saSentinel[1:])
	return out
}

// saisCoreLinear executes Nong–Zhang–Chan (2009/2011) induced sorting on t[0..m-1] where t[m-1] == 0
// is the unique lexicographically smallest sentinel, reusing sa[m/2:] as the LMS naming workspace.
func saisCoreLinear(t []int, alphaSize int) []int {
	m := len(t)
	if m == 1 {
		return []int{0}
	}
	if m == 2 {
		return []int{1, 0}
	}

	// Compact bitpacked S-type array (1 bit per position -> m/64 words).
	isSWords := make([]uint64, (m+63)>>6)
	setS := func(i int) { isSWords[i>>6] |= uint64(1) << (uint(i) & 63) }
	getS := func(i int) bool { return (isSWords[i>>6] & (uint64(1) << (uint(i) & 63))) != 0 }
	isLMS := func(i int) bool { return i > 0 && getS(i) && !getS(i-1) }

	setS(m - 1) // unique sentinel is S-type
	// m-2 is strictly > t[m-1]==0, so m-2 is L-type (bit remains 0)
	for i := m - 3; i >= 0; i-- {
		c0, c1 := t[i], t[i+1]
		if c0 < c1 || (c0 == c1 && getS(i+1)) {
			setS(i)
		}
	}

	cnt := make([]int, alphaSize)
	for _, c := range t {
		cnt[c]++
	}
	bktHead := make([]int, alphaSize)
	bktTail := make([]int, alphaSize)
	sum := 0
	for c := 0; c < alphaSize; c++ {
		bktHead[c] = sum
		sum += cnt[c]
		bktTail[c] = sum - 1
	}

	sa := make([]int, m)
	ptr := make([]int, alphaSize)

	induceLAndS := func() {
		copy(ptr, bktHead)
		for i := 0; i < m; i++ {
			p := sa[i] - 1
			if p >= 0 && !getS(p) {
				c := t[p]
				sa[ptr[c]] = p
				ptr[c]++
			}
		}
		copy(ptr, bktTail)
		for i := m - 1; i >= 0; i-- {
			p := sa[i] - 1
			if p >= 0 && getS(p) {
				c := t[p]
				sa[ptr[c]] = p
				ptr[c]--
			}
		}
	}

	// Step 1: Collect LMS positions in text order and induce-sort LMS substrings.
	lmsPos := make([]int, 0, m/2+1)
	for i := 1; i < m; i++ {
		if isLMS(i) {
			lmsPos = append(lmsPos, i)
		}
	}
	k := len(lmsPos)

	for i := range sa {
		sa[i] = -1
	}
	copy(ptr, bktTail)
	for i := k - 1; i >= 0; i-- {
		p := lmsPos[i]
		c := t[p]
		sa[ptr[c]] = p
		ptr[c]--
	}
	induceLAndS()

	// Step 2: Compact sorted LMS positions into sa[:k], and use sa[k:] (mapped by p>>1 since
	// adjacent LMS positions are at least 2 indices apart!) to assign reduced names in O(1) extra space.
	sortedCnt := 0
	for i := 0; i < m; i++ {
		if isLMS(sa[i]) {
			sa[sortedCnt] = sa[i]
			sortedCnt++
		}
	}
	nameWork := sa[k:]
	for i := range nameWork {
		nameWork[i] = -1
	}

	lmsSubstrEqual := func(p, q int) bool {
		for d := 0; ; d++ {
			if t[p+d] != t[q+d] || getS(p+d) != getS(q+d) {
				return false
			}
			if d > 0 {
				lp, lq := isLMS(p+d), isLMS(q+d)
				if lp || lq {
					return lp && lq
				}
			}
		}
	}

	curName := 0
	nameWork[sa[0]>>1] = 0
	for i := 1; i < k; i++ {
		prev, curr := sa[i-1], sa[i]
		if !lmsSubstrEqual(prev, curr) {
			curName++
		}
		nameWork[curr>>1] = curName
	}

	t1 := make([]int, k)
	for i, p := range lmsPos {
		t1[i] = nameWork[p>>1]
	}
	numNames := curName + 1

	// Step 3: Solve reduced problem recursively if LMS names are not yet unique.
	var sa1 []int
	if numNames < k {
		// Note: t1[k-1] == 0 uniquely because lmsPos[k-1] == m-1 (the unique global sentinel)!
		sa1 = saisCoreLinear(t1, numNames)
	} else {
		sa1 = make([]int, k)
		for i, nm := range t1 {
			sa1[nm] = i
		}
	}

	// Step 4: Place LMS suffixes in exact global rank order and run final L/S induction.
	for i := range sa {
		sa[i] = -1
	}
	copy(ptr, bktTail)
	for i := k - 1; i >= 0; i-- {
		p := lmsPos[sa1[i]]
		c := t[p]
		sa[ptr[c]] = p
		ptr[c]--
	}
	induceLAndS()
	return sa
}

// BuildBWTFromSA constructs the reversible sentinel Burrows–Wheeler Transform of length len(data)+1
// and returns (bwt, primaryIdx), where primaryIdx is the BWT row corresponding to full text offset 0.
// Accepts either a standard length-n suffix array (from BuildSAIS) or a sentinel length-(n+1) SA (from SuffixArray).
func BuildBWTFromSA(data []byte, sa []int) ([]byte, int) {
	n := len(data)
	if n == 0 {
		return []byte{0}, 0
	}
	if len(sa) == n+1 {
		bwt := make([]byte, n+1)
		primary := 0
		for r, pos := range sa {
			if pos == 0 {
				primary = r
				bwt[r] = 0
			} else {
				bwt[r] = data[pos-1]
			}
		}
		return bwt, primary
	}
	// Standard length-n SA: virtual sentinel '$' sits at global rank 0 (pos == n -> preceding byte data[n-1]).
	bwt := make([]byte, n+1)
	bwt[0] = data[n-1]
	primary := 0
	for r, pos := range sa {
		if pos == 0 {
			primary = r + 1
			bwt[r+1] = 0
		} else {
			bwt[r+1] = data[pos-1]
		}
	}
	return bwt, primary
}

// InvertBWT reconstructs the exact original byte slice (including any embedded 0x00 bytes)
// from (bwt, primaryIdx) produced by BuildBWTFromSA in O(n) time via LF-mapping.
func InvertBWT(bwt []byte, primaryIdx int) []byte {
	m := len(bwt)
	if m <= 1 {
		return []byte{}
	}
	n := m - 1
	var counts [257]int // symbol 0 = virtual sentinel at primaryIdx; symbols 1..256 = byte+1
	for r, b := range bwt {
		if r == primaryIdx {
			counts[0]++
		} else {
			counts[int(b)+1]++
		}
	}
	var cum [257]int
	total := 0
	for sym := 0; sym < 257; sym++ {
		cum[sym] = total
		total += counts[sym]
	}
	lf := make([]int, m)
	for r, b := range bwt {
		sym := int(b) + 1
		if r == primaryIdx {
			sym = 0
		}
		lf[r] = cum[sym]
		cum[sym]++
	}
	out := make([]byte, n)
	cur := 0 // rank 0 is virtual sentinel '$', whose preceding byte is data[n-1]
	for i := n - 1; i >= 0; i-- {
		out[i] = bwt[cur]
		cur = lf[cur]
	}
	return out
}

// BuildLCPPhi computes the Longest Common Prefix (LCP) array in O(n) time using the
// Kärkkäinen–Manzini–Puglisi (2009) Phi-algorithm (sequential PLCP construction without ISA).
// Accepts either a standard length-n SA (returning length-n LCP with LCP[0]=0) or a sentinel
// length-(n+1) SA (returning length-(n+1) LCP identical to KasaiLCP).
func BuildLCPPhi(data []byte, sa []int) []int {
	n := len(data)
	m := len(sa)
	if m == 0 {
		return []int{}
	}
	phi := make([]int, m)
	for i := range phi {
		phi[i] = -1
	}
	for r := 1; r < m; r++ {
		phi[sa[r]] = sa[r-1]
	}

	plcp := make([]int, m)
	h := 0
	for i := 0; i < n; i++ {
		j := phi[i]
		if j < 0 || j >= n {
			plcp[i] = 0
			h = 0
			continue
		}
		for i+h < n && j+h < n && data[i+h] == data[j+h] {
			h++
		}
		plcp[i] = h
		if h > 0 {
			h--
		}
	}

	lcp := make([]int, m)
	for r, pos := range sa {
		lcp[r] = plcp[pos]
	}
	lcp[0] = 0
	return lcp
}

// BuildEnhancedSuffixArray constructs an O(n) EnhancedSuffixArray over data using BuildSAIS,
// BuildLCPPhi, BuildBWTFromSA, and an O(n)-space Block+Sparse-Table O(1) RMQ index.
func BuildEnhancedSuffixArray(data []byte) *EnhancedSuffixArray {
	buf := make([]byte, len(data))
	copy(buf, data)
	n := len(buf)
	sa := BuildSAIS(buf)
	isa := make([]int, n)
	for r, pos := range sa {
		isa[pos] = r
	}
	lcp := BuildLCPPhi(buf, sa)
	bwt, primary := BuildBWTFromSA(buf, sa)

	esa := &EnhancedSuffixArray{
		Data:            buf,
		SA:              sa,
		ISA:             isa,
		LCP:             lcp,
		BWT:             bwt,
		PrimaryBWTIndex: primary,
	}
	esa.initBlockSparseRMQ()
	return esa
}

// NewEnhancedSuffixArray is an alias for BuildEnhancedSuffixArray.
func NewEnhancedSuffixArray(data []byte) *EnhancedSuffixArray {
	return BuildEnhancedSuffixArray(data)
}

func (esa *EnhancedSuffixArray) initBlockSparseRMQ() {
	n := len(esa.LCP)
	if n == 0 {
		return
	}
	numBlocks := (n + esaRMQBlockSize - 1) >> esaRMQBlockShift
	levels := bits.Len(uint(numBlocks))
	if levels == 0 {
		levels = 1
	}
	st := make([][]int, levels)
	st[0] = make([]int, numBlocks)
	for b := 0; b < numBlocks; b++ {
		start := b << esaRMQBlockShift
		end := start + esaRMQBlockSize
		if end > n {
			end = n
		}
		mn := esa.LCP[start]
		for i := start + 1; i < end; i++ {
			if esa.LCP[i] < mn {
				mn = esa.LCP[i]
			}
		}
		st[0][b] = mn
	}
	for lvl := 1; lvl < levels; lvl++ {
		span := 1 << lvl
		half := span >> 1
		limit := numBlocks - span + 1
		if limit <= 0 {
			break
		}
		st[lvl] = make([]int, limit)
		for b := 0; b < limit; b++ {
			x, y := st[lvl-1][b], st[lvl-1][b+half]
			if x < y {
				st[lvl][b] = x
			} else {
				st[lvl][b] = y
			}
		}
	}
	esa.blockSparse = st
}

// RMQ returns min(LCP[l .. r]) inclusive in O(1) worst-case time using the Block+Sparse-Table index.
func (esa *EnhancedSuffixArray) RMQ(l, r int) int {
	if l > r || l < 0 || r >= len(esa.LCP) {
		return 0
	}
	bl := l >> esaRMQBlockShift
	br := r >> esaRMQBlockShift
	if bl == br {
		mn := esa.LCP[l]
		for i := l + 1; i <= r; i++ {
			if esa.LCP[i] < mn {
				mn = esa.LCP[i]
			}
		}
		return mn
	}

	// Left boundary partial block
	leftEnd := (bl + 1) << esaRMQBlockShift
	mn := esa.LCP[l]
	for i := l + 1; i < leftEnd; i++ {
		if esa.LCP[i] < mn {
			mn = esa.LCP[i]
		}
	}

	// Right boundary partial block
	rightStart := br << esaRMQBlockShift
	for i := rightStart; i <= r; i++ {
		if esa.LCP[i] < mn {
			mn = esa.LCP[i]
		}
	}

	// Full interior blocks [bl+1 .. br-1] in O(1) via Sparse Table
	if bl+1 <= br-1 {
		ibL, ibR := bl+1, br-1
		length := ibR - ibL + 1
		lvl := bits.Len(uint(length)) - 1
		a := esa.blockSparse[lvl][ibL]
		b := esa.blockSparse[lvl][ibR-(1<<lvl)+1]
		if a < mn {
			mn = a
		}
		if b < mn {
			mn = b
		}
	}
	return mn
}

// LCE returns the exact Longest Common Extension length between Data[i:] and Data[j:] in O(1) time.
func (esa *EnhancedSuffixArray) LCE(i, j int) int {
	n := len(esa.Data)
	if i < 0 || j < 0 || i >= n || j >= n {
		return 0
	}
	if i == j {
		return n - i
	}
	ri, rj := esa.ISA[i], esa.ISA[j]
	if ri > rj {
		ri, rj = rj, ri
	}
	return esa.RMQ(ri+1, rj)
}

// CountDistinctSubstrings returns the exact number of distinct non-empty substrings of Data:
// n*(n+1)/2 - sum_{r=1..n-1} LCP[r].
func (esa *EnhancedSuffixArray) CountDistinctSubstrings() int64 {
	n := int64(len(esa.Data))
	if n == 0 {
		return 0
	}
	total := n * (n + 1) / 2
	var shared int64
	for r := 1; r < len(esa.LCP); r++ {
		shared += int64(esa.LCP[r])
	}
	return total - shared
}

// LongestRepeatedSubstring returns the longest substring occurring at least twice in Data
// (lexicographically smallest on ties) and its byte length.
func (esa *EnhancedSuffixArray) LongestRepeatedSubstring() (string, int) {
	bestLen := 0
	bestRank := 0
	for r := 1; r < len(esa.LCP); r++ {
		if esa.LCP[r] > bestLen {
			bestLen = esa.LCP[r]
			bestRank = r
		}
	}
	if bestLen == 0 {
		return "", 0
	}
	pos := esa.SA[bestRank]
	return string(esa.Data[pos : pos+bestLen]), bestLen
}

// FindSupermaximalRepeats finds all supermaximal repeats of length >= minLen in O(n) time
// using Abouelhoda–Kurtz–Ohlebusch LCP local-maximum interval detection and O(1) BWT/left-char stamping.
func (esa *EnhancedSuffixArray) FindSupermaximalRepeats(minLen int) []SupermaximalRepeat {
	if minLen <= 0 {
		minLen = 1
	}
	n := len(esa.Data)
	if n < 2 {
		return nil
	}

	var seenLeft [256]int
	stamp := 0
	var out []SupermaximalRepeat

	// Scan flat runs of positive LCP values: an interval [lb..rb] is a supermaximal candidate iff
	// LCP[lb+1] == LCP[lb+2] == ... == LCP[rb] == h >= minLen,
	// (lb == 0 || LCP[lb] < h), and (rb == n-1 || LCP[rb+1] < h),
	// AND all suffixes in SA[lb..rb] have pairwise distinct preceding bytes (treating pos==0 as unique '$').
	r := 1
	for r < n {
		h := esa.LCP[r]
		if h < minLen {
			r++
			continue
		}
		runStart := r
		for r+1 < n && esa.LCP[r+1] == h {
			r++
		}
		runEnd := r

		lb := runStart - 1
		rb := runEnd
		leftBoundSmaller := lb == 0 || esa.LCP[lb] < h
		rightBoundSmaller := rb == n-1 || esa.LCP[rb+1] < h

		if leftBoundSmaller && rightBoundSmaller && (rb-lb+1) <= 257 {
			stamp++
			allDistinctLeft := true
			for k := lb; k <= rb; k++ {
				pos := esa.SA[k]
				if pos == 0 {
					// Virtual '$' at pos - 1 occurs at most once across all suffixes.
					continue
				}
				prevByte := esa.Data[pos-1]
				if seenLeft[prevByte] == stamp {
					allDistinctLeft = false
					break
				}
				seenLeft[prevByte] = stamp
			}
			if allDistinctLeft {
				positions := make([]int, rb-lb+1)
				copy(positions, esa.SA[lb:rb+1])
				sort.Ints(positions)
				p0 := positions[0]
				out = append(out, SupermaximalRepeat{
					Substring: string(esa.Data[p0 : p0+h]),
					Length:    h,
					Count:     len(positions),
					Positions: positions,
				})
			}
		}
		r = runEnd + 1
	}
	return out
}

// Search locates all sorted 0-based starting positions of pattern in Data in O(|pattern| log n) time.
func (esa *EnhancedSuffixArray) Search(pattern []byte) []int {
	if len(pattern) == 0 || len(esa.SA) == 0 {
		return nil
	}
	n := len(esa.Data)
	cmpRank := func(r int) int {
		pos := esa.SA[r]
		rem := n - pos
		k := len(pattern)
		if rem < k {
			k = rem
		}
		if c := bytes.Compare(esa.Data[pos:pos+k], pattern[:k]); c != 0 {
			return c
		}
		if rem < len(pattern) {
			return -1
		}
		return 0
	}
	lo := sort.Search(n, func(r int) bool { return cmpRank(r) >= 0 })
	hi := sort.Search(n, func(r int) bool { return cmpRank(r) > 0 })
	if lo >= hi {
		return nil
	}
	hits := make([]int, hi-lo)
	copy(hits, esa.SA[lo:hi])
	sort.Ints(hits)
	return hits
}
