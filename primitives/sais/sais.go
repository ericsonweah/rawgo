// Package sais implements zero-dependency Ge Nong, Sen Zhang & Wai Hong Chan (2009/2011)
// O(N) linear-time Suffix Array by Induced Sorting (SA-IS) via S/L/LMS classification and
// recursive LMS-substring bucket induction, Kasai et al. (2001) O(N) LCP construction,
// O(1) Sparse-Table RMQ Longest-Common-Extension (LCE) queries, BWT extraction, and
// exact lexicographic / pattern-search verification.
package sais

import (
	"bytes"
	"errors"
	"math/bits"
	"sort"
)

// LCEPair specifies a pair of 0-based text offsets (I, J) for O(1) Longest-Common-Extension verification.
type LCEPair struct {
	I int `json:"i"`
	J int `json:"j"`
}

// IndexRequest configures linear-time SA-IS suffix indexing, LCP/RMQ analysis, and pattern queries.
type IndexRequest struct {
	Text     string    `json:"text,omitempty"`
	Payload  []byte    `json:"payload,omitempty"`
	Patterns []string  `json:"patterns,omitempty"`
	LCEQuery []LCEPair `json:"lce_queries,omitempty"`
}

// PatternMatch records all sorted 0-based occurrences of a query pattern in the indexed text.
type PatternMatch struct {
	Pattern   string `json:"pattern"`
	Count     int    `json:"count"`
	Positions []int  `json:"positions"`
}

// LCEResult records an O(1) RMQ longest-common-extension query result.
type LCEResult struct {
	I      int `json:"i"`
	J      int `json:"j"`
	Length int `json:"length"`
}

// IndexResult summarizes the SA-IS suffix array, Kasai LCP array, BWT, distinct-substring count,
// longest repeated substring, pattern matches, LCE answers, and formal mathematical certificates.
type IndexResult struct {
	TextLength                         int            `json:"text_length"`
	SuffixArrayLength                  int            `json:"suffix_array_length"`
	LMSCount                           int            `json:"lms_count"`
	RecursionDepth                     int            `json:"recursion_depth"`
	SuffixArray                        []int          `json:"suffix_array"`
	InverseSuffixArray                 []int          `json:"inverse_suffix_array"`
	LCP                                []int          `json:"lcp"`
	BWT                                []byte         `json:"bwt"`
	PrimaryBWTIndex                    int            `json:"primary_bwt_index"`
	DistinctSubstrings                 int64          `json:"distinct_substrings"`
	LongestRepeatedSubstring           string         `json:"longest_repeated_substring"`
	LongestRepeatedLength              int            `json:"longest_repeated_length"`
	Matches                            []PatternMatch `json:"matches,omitempty"`
	LCEAnswers                         []LCEResult    `json:"lce_answers,omitempty"`
	PermutationAndSentinelVerified     bool           `json:"permutation_and_sentinel_verified"`
	StrictLexicographicAndLCPVerified  bool           `json:"strict_lexicographic_and_lcp_verified"`
	RMQLongestCommonExtensionVerified  bool           `json:"rmq_longest_common_extension_verified"`
	PatternSearchExactMatchVerified    bool           `json:"pattern_search_exact_match_verified"`
}

// RMQIndex holds an SA-IS suffix array, inverse suffix array, Kasai LCP array, and an O(N log N)-space,
// O(1)-query Sparse Table over LCP for constant-time Longest Common Extension (LCE) queries.
type RMQIndex struct {
	Data  []byte
	SA    []int // length N+1 (SA[0] == N is sentinel)
	ISA   []int // length N+1
	LCP   []int // length N+1 (LCP[r] = lcp(SA[r-1], SA[r]) for r >= 1)
	Depth int
	st    [][]int
}

// BuildRepetitiveGenomicSAISBenchmark constructs a highly repetitive Fibonacci + tandem genomic
// sequence that forces multi-level recursive SA-IS LMS-substring reduction.
func BuildRepetitiveGenomicSAISBenchmark() IndexRequest {
	// Generate Fibonacci word F_9 ("abaababaabaab...") concatenated with tandem genomic repeats
	fPrev, fCurr := "b", "a"
	for k := 0; k < 7; k++ {
		fPrev, fCurr = fCurr, fCurr+fPrev
	}
	text := fCurr + "|ACGTACGTACGT$ACGTACGT|" + fCurr
	return IndexRequest{
		Text:     text,
		Patterns: []string{"abaababa", "ACGTACGT", "baab", "ZZZZ"},
		LCEQuery: []LCEPair{
			{I: 0, J: len(fCurr) + len("|ACGTACGTACGT$ACGTACGT|")},
			{I: 2, J: 7},
			{I: len(fCurr) + 1, J: len(fCurr) + 5},
		},
	}
}

// SuffixArray constructs the length-(len(data)+1) suffix array (with virtual sentinel '$' < all bytes
// at index len(data), so SA[0] == len(data)) in O(N) worst-case time via Nong-Zhang-Chan SA-IS,
// returning (SA, recursionDepth).
func SuffixArray(data []byte) ([]int, int) {
	n := len(data)
	t := make([]int, n+1)
	for i, b := range data {
		t[i] = int(b) + 1 // [1..256] so 0 at t[n] is strictly unique sentinel even if data contains 0x00
	}
	t[n] = 0
	return saisInt(t, 257)
}

func saisInt(t []int, alphaSize int) ([]int, int) {
	m := len(t)
	if m == 1 {
		return []int{0}, 0
	}
	if m == 2 {
		return []int{1, 0}, 0
	}

	isS := make([]bool, m)
	isS[m-1] = true
	isS[m-2] = false
	for i := m - 3; i >= 0; i-- {
		if t[i] < t[i+1] || (t[i] == t[i+1] && isS[i+1]) {
			isS[i] = true
		}
	}
	isLMS := func(i int) bool {
		return i > 0 && isS[i] && !isS[i-1]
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
	head := make([]int, alphaSize)
	tail := make([]int, alphaSize)

	induce := func(lms []int) {
		for i := range sa {
			sa[i] = -1
		}
		copy(tail, bktTail)
		for i := len(lms) - 1; i >= 0; i-- {
			p := lms[i]
			c := t[p]
			sa[tail[c]] = p
			tail[c]--
		}
		copy(head, bktHead)
		for i := 0; i < m; i++ {
			p := sa[i] - 1
			if p >= 0 && !isS[p] {
				c := t[p]
				sa[head[c]] = p
				head[c]++
			}
		}
		copy(tail, bktTail)
		for i := m - 1; i >= 0; i-- {
			p := sa[i] - 1
			if p >= 0 && isS[p] {
				c := t[p]
				sa[tail[c]] = p
				tail[c]--
			}
		}
	}

	lmsPos := make([]int, 0, m/2+1)
	lmsIdxAt := make([]int, m)
	for i := range lmsIdxAt {
		lmsIdxAt[i] = -1
	}
	for i := 1; i < m; i++ {
		if isLMS(i) {
			lmsIdxAt[i] = len(lmsPos)
			lmsPos = append(lmsPos, i)
		}
	}

	induce(lmsPos)

	sortedLMS := make([]int, 0, len(lmsPos))
	for _, p := range sa {
		if p >= 0 && lmsIdxAt[p] >= 0 {
			sortedLMS = append(sortedLMS, p)
		}
	}

	lmsEqual := func(p, q int) bool {
		for d := 0; ; d++ {
			if t[p+d] != t[q+d] || isS[p+d] != isS[q+d] {
				return false
			}
			if d > 0 && (isLMS(p+d) || isLMS(q+d)) {
				return isLMS(p+d) && isLMS(q+d)
			}
		}
	}

	k := len(lmsPos)
	t1 := make([]int, k)
	curName := 0
	t1[lmsIdxAt[sortedLMS[0]]] = 0
	for i := 1; i < len(sortedLMS); i++ {
		if !lmsEqual(sortedLMS[i-1], sortedLMS[i]) {
			curName++
		}
		t1[lmsIdxAt[sortedLMS[i]]] = curName
	}
	numNames := curName + 1

	var sa1 []int
	recDepth := 0
	if numNames < k {
		var sub int
		sa1, sub = saisInt(t1, numNames)
		recDepth = 1 + sub
	} else {
		sa1 = make([]int, k)
		for i, name := range t1 {
			sa1[name] = i
		}
	}

	orderedLMS := make([]int, k)
	for i, idx := range sa1 {
		orderedLMS[i] = lmsPos[idx]
	}
	induce(orderedLMS)
	return sa, recDepth
}

// KasaiLCP computes the inverse suffix array ISA and Kasai's O(N) LCP array for data and SA
// (where len(SA) == len(data)+1 and SA[0] == len(data) is the virtual sentinel).
func KasaiLCP(data []byte, sa []int) ([]int, []int) {
	n := len(data)
	m := len(sa)
	isa := make([]int, m)
	for r, p := range sa {
		isa[p] = r
	}
	lcp := make([]int, m)
	h := 0
	for i := 0; i < n; i++ {
		r := isa[i]
		if r == 0 {
			h = 0
			continue
		}
		j := sa[r-1]
		for i+h < n && j+h < n && data[i+h] == data[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}
	return isa, lcp
}

// NewRMQIndex constructs a full O(N) SA-IS + Kasai LCP + Sparse-Table RMQ index over data.
func NewRMQIndex(data []byte) *RMQIndex {
	buf := make([]byte, len(data))
	copy(buf, data)
	sa, depth := SuffixArray(buf)
	isa, lcp := KasaiLCP(buf, sa)
	m := len(lcp)
	levels := bits.Len(uint(m))
	if levels == 0 {
		levels = 1
	}
	st := make([][]int, levels)
	st[0] = make([]int, m)
	copy(st[0], lcp)
	for lvl := 1; lvl < levels; lvl++ {
		span := 1 << lvl
		half := span >> 1
		limit := m - span + 1
		if limit <= 0 {
			break
		}
		st[lvl] = make([]int, limit)
		for i := 0; i < limit; i++ {
			a, b := st[lvl-1][i], st[lvl-1][i+half]
			if a < b {
				st[lvl][i] = a
			} else {
				st[lvl][i] = b
			}
		}
	}
	return &RMQIndex{
		Data:  buf,
		SA:    sa,
		ISA:   isa,
		LCP:   lcp,
		Depth: depth,
		st:    st,
	}
}

// LCE returns the exact Longest Common Extension length between Data[i:] and Data[j:] in O(1) time.
func (idx *RMQIndex) LCE(i, j int) int {
	n := len(idx.Data)
	if i < 0 || j < 0 || i > n || j > n {
		return 0
	}
	if i == j {
		return n - i
	}
	ri, rj := idx.ISA[i], idx.ISA[j]
	if ri > rj {
		ri, rj = rj, ri
	}
	// Minimum over LCP[ri+1 .. rj] inclusive
	l, r := ri+1, rj
	length := r - l + 1
	lvl := bits.Len(uint(length)) - 1
	a := idx.st[lvl][l]
	b := idx.st[lvl][r-(1<<lvl)+1]
	if a < b {
		return a
	}
	return b
}

// Search locates all sorted 0-based occurrences of pattern in Data in O(|P| log N) time.
func (idx *RMQIndex) Search(pattern []byte) []int {
	if len(pattern) == 0 {
		return nil
	}
	n := len(idx.Data)
	m := len(idx.SA)
	cmpAtRank := func(rank int) int {
		pos := idx.SA[rank]
		rem := n - pos
		plen := len(pattern)
		k := rem
		if plen < k {
			k = plen
		}
		c := bytes.Compare(idx.Data[pos:pos+k], pattern[:k])
		if c != 0 {
			return c
		}
		if rem < plen {
			return -1 // sentinel at end of suffix is strictly smaller than remaining pattern bytes
		}
		return 0
	}

	lo := sort.Search(m, func(r int) bool { return cmpAtRank(r) >= 0 })
	hi := sort.Search(m, func(r int) bool { return cmpAtRank(r) > 0 })
	if lo >= hi {
		return nil
	}
	out := make([]int, hi-lo)
	copy(out, idx.SA[lo:hi])
	sort.Ints(out)
	return out
}

// BuildIndex executes SA-IS suffix construction, Kasai LCP, RMQ LCE, BWT, distinct-substring
// counting, pattern search, and formal lexicographic/RMQ verification.
func BuildIndex(req IndexRequest) (IndexResult, error) {
	data := req.Payload
	if len(data) == 0 && req.Text != "" {
		data = []byte(req.Text)
	}
	if len(data) == 0 {
		return IndexResult{}, errors.New("sais: non-empty Text or Payload required")
	}
	n := len(data)
	idx := NewRMQIndex(data)
	m := len(idx.SA)

	// Count LMS positions for telemetry
	lmsCount := countLMSBytes(data)

	// Extract BWT over virtual sentinel '$' (0x00) at index n
	bwt := make([]byte, m)
	primary := 0
	for r, pos := range idx.SA {
		if pos == 0 {
			primary = r
			bwt[r] = 0
		} else {
			bwt[r] = data[pos-1]
		}
	}

	// Distinct non-empty substrings = n*(n+1)/2 - sum_{r=1..n} LCP[r]
	totalSub := int64(n) * int64(n+1) / 2
	var lcpSum int64
	maxLCP, maxLCPRank := 0, 0
	for r := 1; r < m; r++ {
		lcpSum += int64(idx.LCP[r])
		if idx.LCP[r] > maxLCP {
			maxLCP = idx.LCP[r]
			maxLCPRank = r
		}
	}
	lrs := ""
	if maxLCP > 0 {
		start := idx.SA[maxLCPRank]
		lrs = string(data[start : start+maxLCP])
	}

	// Verify permutation + sentinel
	permOK := idx.SA[0] == n
	if permOK {
		seen := make([]bool, m)
		for r, pos := range idx.SA {
			if pos < 0 || pos >= m || seen[pos] || idx.ISA[pos] != r {
				permOK = false
				break
			}
			seen[pos] = true
		}
	}

	// Simultaneous global lexicographic order + exact LCP verification:
	// For every r in [1..n]:
	//   1) data[SA[r-1] : SA[r-1]+k] == data[SA[r] : SA[r]+k] where k = LCP[r]
	//   2) virtualChar(SA[r-1]+k) < virtualChar(SA[r]+k), where virtualChar(n) == -1 < all bytes [0..255]!
	lexOK := permOK
	if lexOK {
		vChar := func(pos int) int {
			if pos >= n {
				return -1
			}
			return int(data[pos])
		}
		for r := 1; r < m; r++ {
			p, q, k := idx.SA[r-1], idx.SA[r], idx.LCP[r]
			if p+k > n || q+k > n {
				lexOK = false
				break
			}
			if !bytes.Equal(data[p:p+k], data[q:q+k]) {
				lexOK = false
				break
			}
			if vChar(p+k) >= vChar(q+k) {
				lexOK = false
				break
			}
		}
	}

	// Evaluate and verify LCE queries against direct character scan
	queries := req.LCEQuery
	if len(queries) == 0 && n >= 2 {
		queries = []LCEPair{{I: 0, J: n / 2}, {I: 0, J: n - 1}}
	}
	lceAns := make([]LCEResult, len(queries))
	rmqOK := true
	for qi, q := range queries {
		got := idx.LCE(q.I, q.J)
		lceAns[qi] = LCEResult{I: q.I, J: q.J, Length: got}
		if q.I >= 0 && q.J >= 0 && q.I <= n && q.J <= n {
			want := 0
			for q.I+want < n && q.J+want < n && data[q.I+want] == data[q.J+want] {
				want++
			}
			if got != want {
				rmqOK = false
			}
		}
	}

	// Evaluate and verify pattern searches against naive scan
	patOK := true
	matches := make([]PatternMatch, len(req.Patterns))
	for pi, pat := range req.Patterns {
		pb := []byte(pat)
		pos := idx.Search(pb)
		matches[pi] = PatternMatch{Pattern: pat, Count: len(pos), Positions: pos}
		if len(pb) > 0 {
			var want []int
			for i := 0; i+len(pb) <= n; i++ {
				if bytes.Equal(data[i:i+len(pb)], pb) {
					want = append(want, i)
				}
			}
			if len(pos) != len(want) {
				patOK = false
			} else {
				for k := range want {
					if pos[k] != want[k] {
						patOK = false
						break
					}
				}
			}
		}
	}

	return IndexResult{
		TextLength:                        n,
		SuffixArrayLength:                 m,
		LMSCount:                          lmsCount,
		RecursionDepth:                    idx.Depth,
		SuffixArray:                       idx.SA,
		InverseSuffixArray:                idx.ISA,
		LCP:                               idx.LCP,
		BWT:                               bwt,
		PrimaryBWTIndex:                   primary,
		DistinctSubstrings:                totalSub - lcpSum,
		LongestRepeatedSubstring:          lrs,
		LongestRepeatedLength:             maxLCP,
		Matches:                           matches,
		LCEAnswers:                        lceAns,
		PermutationAndSentinelVerified:    permOK,
		StrictLexicographicAndLCPVerified: lexOK,
		RMQLongestCommonExtensionVerified: rmqOK,
		PatternSearchExactMatchVerified:   patOK,
	}, nil
}

func countLMSBytes(data []byte) int {
	m := len(data) + 1
	if m < 2 {
		return 0
	}
	isS := make([]bool, m)
	isS[m-1] = true
	isS[m-2] = false
	for i := m - 3; i >= 0; i-- {
		c0, c1 := int(data[i])+1, int(data[i+1])+1
		if c0 < c1 || (c0 == c1 && isS[i+1]) {
			isS[i] = true
		}
	}
	cnt := 0
	for i := 1; i < m; i++ {
		if isS[i] && !isS[i-1] {
			cnt++
		}
	}
	return cnt
}
