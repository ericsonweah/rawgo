// Package fmindex provides a zero-dependency Burrows-Wheeler Transform (BWT),
// Move-to-Front (MTF) codec, Ferragina-Manzini (FM-Index) O(|P|) backward-search
// substring index, and Myers 64-bit bit-parallel Levenshtein edit-distance engine.
package fmindex

import (
	"bytes"
	"sort"
)

// Version is the semantic version of RawGo's standalone FM-Index & BWT primitive.
const Version = "v0.2.0"

// BWTTransform computes the reversible cyclic Burrows-Wheeler Transform of data,
// returning the BWT byte slice and the primary index of the original rotation.
func BWTTransform(data []byte) ([]byte, int) {
	n := len(data)
	if n == 0 {
		return nil, 0
	}
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool {
		ia, ib := idx[a], idx[b]
		for k := 0; k < n; k++ {
			ca := data[(ia+k)%n]
			cb := data[(ib+k)%n]
			if ca != cb {
				return ca < cb
			}
		}
		return ia < ib
	})

	bwt := make([]byte, n)
	primary := 0
	for r, start := range idx {
		if start == 0 {
			primary = r
		}
		bwt[r] = data[(start+n-1)%n]
	}
	return bwt, primary
}

// BWTInverse reconstructs the exact original byte slice from its BWT and primaryIndex
// in O(N) time using the Last-to-First (LF) mapping.
func BWTInverse(bwt []byte, primaryIndex int) []byte {
	n := len(bwt)
	if n == 0 {
		return nil
	}
	var counts [256]int
	ranks := make([]int, n)
	for i, c := range bwt {
		ranks[i] = counts[c]
		counts[c]++
	}
	var cTable [256]int
	cum := 0
	for c := 0; c < 256; c++ {
		cTable[c] = cum
		cum += counts[c]
	}

	out := make([]byte, n)
	row := primaryIndex
	for i := n - 1; i >= 0; i-- {
		c := bwt[row]
		out[i] = c
		row = cTable[c] + ranks[row]
	}
	return out
}

// MoveToFrontEncode applies the Move-to-Front (MTF) transform to data.
func MoveToFrontEncode(data []byte) []byte {
	var dict [256]byte
	for i := 0; i < 256; i++ {
		dict[i] = byte(i)
	}
	out := make([]byte, len(data))
	for i, b := range data {
		pos := 0
		for dict[pos] != b {
			pos++
		}
		out[i] = byte(pos)
		copy(dict[1:pos+1], dict[0:pos])
		dict[0] = b
	}
	return out
}

// MoveToFrontDecode inverts the Move-to-Front (MTF) transform.
func MoveToFrontDecode(encoded []byte) []byte {
	var dict [256]byte
	for i := 0; i < 256; i++ {
		dict[i] = byte(i)
	}
	out := make([]byte, len(encoded))
	for i, idx := range encoded {
		b := dict[idx]
		out[i] = b
		copy(dict[1:int(idx)+1], dict[0:idx])
		dict[0] = b
	}
	return out
}

// FMIndex is a Ferragina-Manzini compressed full-text index supporting O(|P|) backward
// substring counting and locating.
type FMIndex struct {
	textLen int
	sa      []int
	bwt     []byte
	cTable  [256]int
	occ     [][256]int // occ[k][c] = number of occurrences of byte c in bwt[0:k]
}

// BuildFMIndex constructs a Ferragina-Manzini full-text index over text.
func BuildFMIndex(text []byte) *FMIndex {
	// Append 0x00 sentinel (replacing any interior 0x00 with 0x01 so sentinel is strictly smallest)
	n := len(text) + 1
	padded := make([]byte, n)
	for i, b := range text {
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

	return &FMIndex{
		textLen: len(text),
		sa:      sa,
		bwt:     bwt,
		cTable:  cTable,
		occ:     occ,
	}
}

func (fm *FMIndex) backwardSearchInterval(pattern []byte) (int, int) {
	if len(pattern) == 0 {
		return 0, 0
	}
	sp := 0
	ep := len(fm.bwt)
	for i := len(pattern) - 1; i >= 0; i-- {
		c := pattern[i]
		if c == 0 {
			c = 1
		}
		sp = fm.cTable[c] + fm.occ[sp][c]
		ep = fm.cTable[c] + fm.occ[ep][c]
		if sp >= ep {
			return 0, 0
		}
	}
	return sp, ep
}

// Count returns the exact number of occurrences of pattern in the indexed text in O(|P|) steps.
func (fm *FMIndex) Count(pattern []byte) int {
	sp, ep := fm.backwardSearchInterval(pattern)
	return ep - sp
}

// Locate returns all 0-based starting byte offsets of pattern in the indexed text in sorted order.
func (fm *FMIndex) Locate(pattern []byte) []int {
	sp, ep := fm.backwardSearchInterval(pattern)
	if sp >= ep {
		return nil
	}
	offsets := make([]int, ep-sp)
	for i := sp; i < ep; i++ {
		offsets[i-sp] = fm.sa[i]
	}
	sort.Ints(offsets)
	return offsets
}

// MyersEditDistance computes the exact Levenshtein edit distance between pattern and text
// using Myers' (1999) 64-bit bit-parallel word-vector algorithm for patterns up to 64 bytes
// (with exact dynamic programming fallback for longer patterns).
func MyersEditDistance(pattern, text []byte) int {
	m := len(pattern)
	n := len(text)
	if m == 0 {
		return n
	}
	if n == 0 {
		return m
	}
	if m > 64 {
		return dpEditDistance(pattern, text)
	}

	var peq [256]uint64
	for i := 0; i < m; i++ {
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

		// For global alignment (matching from index 0 of text rather than semi-global substring),
		// shifting ph left sets bit 0 to 1 (representing vertical insertion cost at row 0).
		ph = (ph << 1) | 1
		mh = mh << 1

		pv = mh | ^(xv | ph)
		mv = ph & xv
	}
	return score
}

func dpEditDistance(a, b []byte) int {
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			ins := curr[j-1] + 1
			del := prev[j] + 1
			sub := prev[j-1] + cost
			best := ins
			if del < best {
				best = del
			}
			if sub < best {
				best = sub
			}
			curr[j] = best
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

// FuzzyMatch records an approximate substring match discovered by Myers bit-parallel search.
type FuzzyMatch struct {
	EndOffset int `json:"end_offset"`
	Distance  int `json:"distance"`
}

// FuzzySearchMyers scans text using Myers' semi-global bit-parallel algorithm (where pattern
// can start at any position in text with 0 leading penalty) and returns all end offsets where
// pattern matches within edit distance <= maxDist.
func FuzzySearchMyers(text, pattern []byte, maxDist int) []FuzzyMatch {
	m := len(pattern)
	if m == 0 || m > 64 || len(text) == 0 {
		return nil
	}
	var peq [256]uint64
	for i := 0; i < m; i++ {
		peq[pattern[i]] |= uint64(1) << uint(i)
	}

	pv := ^uint64(0)
	mv := uint64(0)
	score := m
	highBit := uint64(1) << uint(m-1)
	var matches []FuzzyMatch

	for j := 0; j < len(text); j++ {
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

		// Semi-global search: shifting ph left leaves bit 0 as 0 (free start at any text offset)
		ph <<= 1
		mh <<= 1

		pv = mh | ^(xv | ph)
		mv = ph & xv

		if score <= maxDist {
			matches = append(matches, FuzzyMatch{
				EndOffset: j,
				Distance:  score,
			})
		}
	}
	return matches
}
