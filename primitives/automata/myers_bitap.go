package automata

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/bitap
// (Wu-Manber Shift-And k-Edit Automaton & Gene Myers 1999 Bit-Vector Levenshtein Search).

import "math/bits"

// BitapMyersReport summarizes bit-parallel approximate pattern search in package automata.
type BitapMyersReport struct {
	TextRuneLength            int   `json:"text_rune_length"`
	PatternRuneLength         int   `json:"pattern_rune_length"`
	MaxDistance               int   `json:"max_distance"`
	GlobalEditDistance        int   `json:"global_edit_distance"`
	EndOffsets                []int `json:"end_offsets"`
	Distances                 []int `json:"distances"`
	BitapMatchesMyersVerified bool  `json:"bitap_matches_myers_verified"`
}

// SearchApproximateBitapAndMyers executes both Wu-Manber multi-word Shift-And k-edit search
// and Gene Myers' O(ceil(m/64)*N) bit-vector semi-global edit-distance scan, verifying exact agreement.
func SearchApproximateBitapAndMyers(text, pattern string, maxDistance int) BitapMyersReport {
	pr := []rune(pattern)
	tr := []rune(text)
	m := len(pr)
	n := len(tr)
	if m == 0 {
		return BitapMyersReport{TextRuneLength: n, GlobalEditDistance: n, BitapMatchesMyersVerified: true}
	}
	if maxDistance < 0 {
		maxDistance = 0
	}
	k := maxDistance
	if k > m {
		k = m
	}

	words := (m + 63) / 64
	var lastMask uint64 = ^uint64(0)
	if rem := m % 64; rem != 0 {
		lastMask = (uint64(1) << rem) - 1
	}
	masks := make(map[rune][]uint64)
	zero := make([]uint64, words)
	for i, ch := range pr {
		v, ok := masks[ch]
		if !ok {
			v = make([]uint64, words)
			masks[ch] = v
		}
		v[i/64] |= uint64(1) << (uint(i) % 64)
	}
	maskOf := func(ch rune) []uint64 {
		if v, ok := masks[ch]; ok {
			return v
		}
		return zero
	}
	shl1 := func(dst, src []uint64, low uint64) {
		c := low & 1
		for w := 0; w < words; w++ {
			nc := src[w] >> 63
			dst[w] = (src[w] << 1) | c
			c = nc
		}
		dst[words-1] &= lastMask
	}

	// 1. Wu-Manber Shift-And k-edit bitvectors
	rCur := make([][]uint64, k+1)
	rOld := make([][]uint64, k+1)
	for d := 0; d <= k; d++ {
		rCur[d] = make([]uint64, words)
		rOld[d] = make([]uint64, words)
		for i := 0; i < d && i < m; i++ {
			rCur[d][i/64] |= uint64(1) << (uint(i) % 64)
		}
	}
	tShift := make([]uint64, words)
	tOr := make([]uint64, words)
	tDel := make([]uint64, words)

	bitapDist := make([]int, n)
	for i := range bitapDist {
		bitapDist[i] = -1
	}
	topW, topB := (m-1)/64, uint(m-1)%64

	for t := 0; t < n; t++ {
		for d := 0; d <= k; d++ {
			copy(rOld[d], rCur[d])
		}
		eq := maskOf(tr[t])
		shl1(tShift, rOld[0], 1)
		for w := 0; w < words; w++ {
			rCur[0][w] = tShift[w] & eq[w]
		}
		for d := 1; d <= k; d++ {
			shl1(tShift, rOld[d], 1)
			for w := 0; w < words; w++ {
				tOr[w] = rOld[d-1][w] | rCur[d-1][w]
			}
			shl1(tDel, tOr, 1)
			for w := 0; w < words; w++ {
				rCur[d][w] = (tShift[w] & eq[w]) | tDel[w] | rOld[d-1][w]
			}
			rCur[d][words-1] &= lastMask
		}
		for d := 0; d <= k; d++ {
			if (rCur[d][topW]>>topB)&1 != 0 {
				bitapDist[t] = d
				break
			}
		}
	}

	// 2. Myers bit-vector scan (both semi-global and global)
	runMyers := func(global bool) []int {
		vp := make([]uint64, words)
		vn := make([]uint64, words)
		for w := 0; w < words; w++ {
			vp[w] = ^uint64(0)
		}
		vp[words-1] &= lastMask
		d0 := make([]uint64, words)
		hp := make([]uint64, words)
		hn := make([]uint64, words)
		xh := make([]uint64, words)
		nh := make([]uint64, words)
		score := m
		var initBit uint64
		if global {
			initBit = 1
		}
		scores := make([]int, n)
		for t := 0; t < n; t++ {
			eq := maskOf(tr[t])
			var carry uint64
			for w := 0; w < words; w++ {
				xw := eq[w] | vn[w]
				sum, c1 := bits.Add64(xw&vp[w], vp[w], carry)
				carry = c1
				d0w := (sum ^ vp[w]) | xw
				if w == words-1 {
					d0w &= lastMask
				}
				d0[w] = d0w
				hpw := vn[w] | (^(d0w | vp[w]))
				hnw := vp[w] & d0w
				if w == words-1 {
					hpw &= lastMask
					hnw &= lastMask
				}
				hp[w] = hpw
				hn[w] = hnw
			}
			if (hp[topW]>>topB)&1 != 0 {
				score++
			} else if (hn[topW]>>topB)&1 != 0 {
				score--
			}
			scores[t] = score
			shl1(xh, hp, initBit)
			shl1(nh, hn, 0)
			for w := 0; w < words; w++ {
				vpw := nh[w] | (^(d0[w] | xh[w]))
				vnw := xh[w] & d0[w]
				if w == words-1 {
					vpw &= lastMask
					vnw &= lastMask
				}
				vp[w] = vpw
				vn[w] = vnw
			}
		}
		return scores
	}

	globalED := m
	if n > 0 {
		gScores := runMyers(true)
		globalED = gScores[n-1]
	}

	var endOffs, dists []int
	agree := true
	if n > 0 {
		semi := runMyers(false)
		for t, sc := range semi {
			if sc <= k {
				if bitapDist[t] != sc {
					agree = false
				}
				endOffs = append(endOffs, t)
				dists = append(dists, sc)
			} else if bitapDist[t] != -1 {
				agree = false
			}
		}
	}

	return BitapMyersReport{
		TextRuneLength:            n,
		PatternRuneLength:         m,
		MaxDistance:               maxDistance,
		GlobalEditDistance:        globalED,
		EndOffsets:                endOffs,
		Distances:                 dists,
		BitapMatchesMyersVerified: agree,
	}
}
