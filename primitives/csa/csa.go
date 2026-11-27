package csa

import (
	"bytes"
	"sort"
)

// CompressedSuffixArray implements a Grossi-Vitter Compressed Suffix Array with
// Psi-function rank navigation, sampled SA positions, and Kasai's O(N) LCP array.
type CompressedSuffixArray struct {
	Text         []byte
	N            int // len(Text) + 1 (including sentinel)
	SampleStride int
	SampledSA    map[int]int
	Psi          []int
	FirstCol     []byte
	BWT          []byte
	LCP          []int
	isa          []int
	fullSA       []int
	ef           *efSelfIndex
}

// BuildCSA constructs a CompressedSuffixArray with the given SA sampling stride,
// Grossi-Vitter Psi array, and Kasai O(N) LCP array.
func BuildCSA(text []byte, sampleStride int) *CompressedSuffixArray {
	if sampleStride <= 0 {
		sampleStride = 4
	}
	// Append 0x00 sentinel (lexicographically smallest)
	buf := make([]byte, len(text)+1)
	copy(buf, text)
	buf[len(text)] = 0
	n := len(buf)

	sa := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(buf[sa[i]:], buf[sa[j]:]) < 0
	})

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

	// Grossi-Vitter Psi[i] = ISA[(SA[i] + 1) % n]
	psi := make([]int, n)
	for i := 0; i < n; i++ {
		psi[i] = isa[(sa[i]+1)%n]
	}

	lcp := KasaiLCP(buf, sa, isa)

	return &CompressedSuffixArray{
		Text:         text,
		N:            n,
		SampleStride: sampleStride,
		SampledSA:    sampled,
		Psi:          psi,
		FirstCol:     firstCol,
		BWT:          bwt,
		LCP:          lcp,
		isa:          isa,
		fullSA:       sa,
	}
}

// LookupSA reconstructs SA[rank] using only the sampled SA entries and repeated Psi-steps:
// SA[rank] = (SA[Psi^k(rank)] - k) mod N.
func (c *CompressedSuffixArray) LookupSA(rank int) int {
	if c == nil || rank < 0 || rank >= c.N {
		return -1
	}
	if c.ef != nil {
		return c.ef.lookupSA(rank)
	}
	steps := 0
	cur := rank
	for {
		if pos, ok := c.SampledSA[cur]; ok {
			return (pos - steps + c.N) % c.N
		}
		cur = c.Psi[cur]
		steps++
	}
}

// SearchPattern performs binary search over the CSA using Psi-extracted characters
// and returns all sorted starting offsets of pattern in Text.
func (c *CompressedSuffixArray) SearchPattern(pattern []byte) []int {
	if c == nil || len(pattern) == 0 {
		return nil
	}
	if c.ef != nil {
		return c.Locate(pattern)
	}
	low := sort.Search(c.N, func(rank int) bool {
		return c.compareSuffixAtRank(rank, pattern) >= 0
	})
	high := sort.Search(c.N, func(rank int) bool {
		return c.compareSuffixAtRank(rank, pattern) > 0
	})
	if low >= high {
		return nil
	}
	matches := make([]int, 0, high-low)
	for r := low; r < high; r++ {
		matches = append(matches, c.LookupSA(r))
	}
	sort.Ints(matches)
	return matches
}

// compareSuffixAtRank compares the prefix of suffix at rank with pattern using Psi navigation.
func (c *CompressedSuffixArray) compareSuffixAtRank(rank int, pattern []byte) int {
	cur := rank
	for i := 0; i < len(pattern); i++ {
		ch := c.FirstCol[cur]
		if ch < pattern[i] {
			return -1
		}
		if ch > pattern[i] {
			return 1
		}
		cur = c.Psi[cur]
	}
	return 0
}

// KasaiLCP computes the Longest Common Prefix array in O(N) time using Kasai et al.'s algorithm
// where LCP[r] = lcp(SA[r-1], SA[r]) for r >= 1 and LCP[0] = 0.
func KasaiLCP(buf []byte, sa, isa []int) []int {
	n := len(buf)
	lcp := make([]int, n)
	h := 0
	for i := 0; i < n; i++ {
		r := isa[i]
		if r == 0 {
			h = 0
			continue
		}
		j := sa[r-1]
		for i+h < n && j+h < n && buf[i+h] == buf[j+h] && buf[i+h] != 0 {
			h++
		}
		lcp[r] = h
		if h > 0 {
			h--
		}
	}
	return lcp
}

// LongestCommonExtension computes the exact LCP length between Text[posA:] and Text[posB:]
// via a range-minimum query over the Kasai LCP array between ISA[posA] and ISA[posB].
func (c *CompressedSuffixArray) LongestCommonExtension(posA, posB int) int {
	if posA < 0 || posB < 0 || posA >= len(c.Text) || posB >= len(c.Text) {
		return 0
	}
	if posA == posB {
		return len(c.Text) - posA
	}
	rA := c.isa[posA]
	rB := c.isa[posB]
	if rA > rB {
		rA, rB = rB, rA
	}
	minLCP := c.LCP[rA+1]
	for r := rA + 2; r <= rB; r++ {
		if c.LCP[r] < minLCP {
			minLCP = c.LCP[r]
		}
	}
	return minLCP
}

// LongestRepeatedSubstring returns the longest substring occurring at least twice in Text.
func (c *CompressedSuffixArray) LongestRepeatedSubstring() (string, int) {
	bestLen := 0
	bestPos := 0
	for r := 1; r < c.N; r++ {
		if c.LCP[r] > bestLen {
			bestLen = c.LCP[r]
			bestPos = c.LookupSA(r)
		}
	}
	if bestLen == 0 {
		return "", 0
	}
	return string(c.Text[bestPos : bestPos+bestLen]), bestLen
}

// MaximalExactMatch represents a left- and right-maximal exact match between Reference and Query.
type MaximalExactMatch struct {
	RefOffset   int    `json:"ref_offset"`
	QueryOffset int    `json:"query_offset"`
	Length      int    `json:"length"`
	Substring   string `json:"substring"`
}

// FindMaximalExactMatches finds all Maximal Exact Matches (MEMs) of length >= minLen
// between c.Text (reference) and query.
func (c *CompressedSuffixArray) FindMaximalExactMatches(query []byte, minLen int) []MaximalExactMatch {
	if minLen <= 0 {
		minLen = 1
	}
	var mems []MaximalExactMatch
	ref := c.Text
	for qPos := 0; qPos+minLen <= len(query); qPos++ {
		seed := query[qPos : qPos+minLen]
		hits := c.SearchPattern(seed)
		for _, rPos := range hits {
			// Check left-maximality: either at start of ref/query or preceding bytes differ
			if rPos > 0 && qPos > 0 && ref[rPos-1] == query[qPos-1] {
				continue
			}
			// Extend right as far as bytes match
			length := minLen
			for rPos+length < len(ref) && qPos+length < len(query) && ref[rPos+length] == query[qPos+length] {
				length++
			}
			mems = append(mems, MaximalExactMatch{
				RefOffset:   rPos,
				QueryOffset: qPos,
				Length:      length,
				Substring:   string(query[qPos : qPos+length]),
			})
		}
	}
	return mems
}
