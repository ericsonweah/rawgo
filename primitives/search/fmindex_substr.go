package search

import (
	"bytes"
	"sort"
)

// Origin: RawGo Ferragina-Manzini Substring & Myers Bit-Parallel Accelerator (synchronized with primitives/fmindex).
// Maintains standalone independence of primitives/search while providing O(|P|) backward
// BWT substring search and 64-bit Myers bit-parallel Levenshtein distance.

// SearchFMSubstringIndex indexes a document corpus for O(|P|) arbitrary substring counting and locating.
type SearchFMSubstringIndex struct {
	sa     []int
	bwt    []byte
	cTable [256]int
	occ    [][256]int
}

// NewSearchFMSubstringIndex builds an FM-Index over corpus.
func NewSearchFMSubstringIndex(corpus []byte) *SearchFMSubstringIndex {
	n := len(corpus) + 1
	padded := make([]byte, n)
	for i, b := range corpus {
		if b == 0 {
			padded[i] = 1
		} else {
			padded[i] = b
		}
	}
	padded[n-1] = 0

	sa := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(padded[sa[i]:], padded[sa[j]:]) < 0
	})

	bwt := make([]byte, n)
	var counts [256]int
	occ := make([][256]int, n+1)
	for i := 0; i < n; i++ {
		prev := sa[i] - 1
		if prev < 0 {
			prev = n - 1
		}
		ch := padded[prev]
		bwt[i] = ch
		occ[i+1] = occ[i]
		occ[i+1][ch]++
		counts[ch]++
	}

	var cTable [256]int
	cum := 0
	for c := 0; c < 256; c++ {
		cTable[c] = cum
		cum += counts[c]
	}
	return &SearchFMSubstringIndex{
		sa:     sa,
		bwt:    bwt,
		cTable: cTable,
		occ:    occ,
	}
}

// LocateSubstring returns all 0-based byte offsets where pattern occurs in the indexed corpus.
func (idx *SearchFMSubstringIndex) LocateSubstring(pattern []byte) []int {
	if len(pattern) == 0 {
		return nil
	}
	sp := 0
	ep := len(idx.bwt)
	for i := len(pattern) - 1; i >= 0; i-- {
		c := pattern[i]
		if c == 0 {
			c = 1
		}
		sp = idx.cTable[c] + idx.occ[sp][c]
		ep = idx.cTable[c] + idx.occ[ep][c]
		if sp >= ep {
			return nil
		}
	}
	out := make([]int, ep-sp)
	for i := sp; i < ep; i++ {
		out[i-sp] = idx.sa[i]
	}
	sort.Ints(out)
	return out
}

// MyersBitParallelDistance computes the exact Levenshtein distance between pattern (len <= 64) and text.
func MyersBitParallelDistance(pattern, text string) int {
	m := len(pattern)
	n := len(text)
	if m == 0 {
		return n
	}
	if n == 0 {
		return m
	}
	var peq [256]uint64
	for i := 0; i < m && i < 64; i++ {
		peq[pattern[i]] |= uint64(1) << uint(i)
	}
	pv := ^uint64(0)
	mv := uint64(0)
	score := m
	highBit := uint64(1) << uint(m-1)

	for j := 0; j < n; j++ {
		eq := peq[text[j]]
		xv := eq | mv
		xh := (((eq & pv) + pv) ^ pv) | eq
		ph := mv | ^(xh | pv)
		mh := pv & xh
		if (ph & highBit) != 0 {
			score++
		} else if (mh & highBit) != 0 {
			score--
		}
		ph = (ph << 1) | 1
		mh <<= 1
		pv = mh | ^(xv | ph)
		mv = ph & xv
	}
	return score
}
