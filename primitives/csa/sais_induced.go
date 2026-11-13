package csa

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/sais
// (Nong, Zhang & Chan O(N) Suffix Array by Induced Sorting SA-IS & Kasai LCP).

import "bytes"

// SAISReport summarizes O(N) SA-IS suffix array and LCP construction inside primitives/csa.
type SAISReport struct {
	TextLength                        int   `json:"text_length"`
	RecursionDepth                    int   `json:"recursion_depth"`
	SuffixArray                       []int `json:"suffix_array"`
	LCP                               []int `json:"lcp"`
	StrictLexicographicAndLCPVerified bool  `json:"strict_lexicographic_and_lcp_verified"`
}

// ConstructSuffixArraySAIS computes the length-(len(text)+1) suffix array (SA[0] == len(text))
// and Kasai LCP array in O(N) worst-case time via Nong-Zhang-Chan Induced Sorting.
func ConstructSuffixArraySAIS(text []byte) SAISReport {
	n := len(text)
	t := make([]int, n+1)
	for i, b := range text {
		t[i] = int(b) + 1
	}
	t[n] = 0
	sa, depth := csaSAISInt(t, 257)
	isa := make([]int, n+1)
	for r, p := range sa {
		isa[p] = r
	}
	lcp := make([]int, n+1)
	h := 0
	for i := 0; i < n; i++ {
		r := isa[i]
		if r == 0 {
			h = 0
			continue
		}
		j := sa[r-1]
		for i+h < n && j+h < n && text[i+h] == text[j+h] {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}

	lexOK := sa[0] == n
	vChar := func(pos int) int {
		if pos >= n {
			return -1
		}
		return int(text[pos])
	}
	for r := 1; lexOK && r <= n; r++ {
		p, q, k := sa[r-1], sa[r], lcp[r]
		if p+k > n || q+k > n || !bytes.Equal(text[p:p+k], text[q:q+k]) || vChar(p+k) >= vChar(q+k) {
			lexOK = false
		}
	}
	return SAISReport{
		TextLength:                        n,
		RecursionDepth:                    depth,
		SuffixArray:                       sa,
		LCP:                               lcp,
		StrictLexicographicAndLCPVerified: lexOK,
	}
}

// BuildCSASAIS constructs a Grossi-Vitter CompressedSuffixArray in O(N) time using SA-IS.
func BuildCSASAIS(text []byte, sampleStride int) (*CompressedSuffixArray, SAISReport) {
	if sampleStride <= 0 {
		sampleStride = 4
	}
	rep := ConstructSuffixArraySAIS(text)
	buf := make([]byte, len(text)+1)
	copy(buf, text)
	buf[len(text)] = 0
	n := len(buf)
	sa := rep.SuffixArray
	isa := make([]int, n)
	sampled := make(map[int]int)
	firstCol := make([]byte, n)
	bwt := make([]byte, n)
	for rank, pos := range sa {
		isa[pos] = rank
		firstCol[rank] = buf[pos]
		bwt[rank] = buf[(pos+n-1)%n]
		if rank%sampleStride == 0 || pos == 0 || pos == n-1 {
			sampled[rank] = pos
		}
	}
	psi := make([]int, n)
	for i := 0; i < n; i++ {
		psi[i] = isa[(sa[i]+1)%n]
	}
	return &CompressedSuffixArray{
		Text:         text,
		N:            n,
		SampleStride: sampleStride,
		SampledSA:    sampled,
		Psi:          psi,
		FirstCol:     firstCol,
		BWT:          bwt,
		LCP:          rep.LCP,
		isa:          isa,
		fullSA:       sa,
	}, rep
}

func csaSAISInt(t []int, alphaSize int) ([]int, int) {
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
	isLMS := func(i int) bool { return i > 0 && isS[i] && !isS[i-1] }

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
	lmsEq := func(p, q int) bool {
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
	cur := 0
	t1[lmsIdxAt[sortedLMS[0]]] = 0
	for i := 1; i < len(sortedLMS); i++ {
		if !lmsEq(sortedLMS[i-1], sortedLMS[i]) {
			cur++
		}
		t1[lmsIdxAt[sortedLMS[i]]] = cur
	}
	var sa1 []int
	depth := 0
	if cur+1 < k {
		var sub int
		sa1, sub = csaSAISInt(t1, cur+1)
		depth = 1 + sub
	} else {
		sa1 = make([]int, k)
		for i, name := range t1 {
			sa1[name] = i
		}
	}
	ord := make([]int, k)
	for i, idx := range sa1 {
		ord[i] = lmsPos[idx]
	}
	induce(ord)
	return sa, depth
}
