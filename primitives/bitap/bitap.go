package bitap

import (
	"errors"
	"fmt"
	"math/bits"
	"strings"
)

var (
	ErrEmptyPattern   = errors.New("bitap: pattern must be non-empty")
	ErrInvalidMaxDist = errors.New("bitap: max_distance must be >= 0")
	ErrInvalidMetric  = errors.New("bitap: metric must be levenshtein or hamming")
)

// MatchHit records an approximate match ending at rune index EndPos (inclusive) with minimum edit/mismatch Distance.
type MatchHit struct {
	StartPos       int    `json:"start_pos"`
	EndPos         int    `json:"end_pos"` // inclusive 0-based rune offset in Text
	MatchedSegment string `json:"matched_segment"`
	Distance       int    `json:"distance"`
}

// SearchRequest configures bit-parallel approximate string matching and Levenshtein analysis.
type SearchRequest struct {
	Text         string `json:"text"`
	Pattern      string `json:"pattern"`
	MaxDistance  int    `json:"max_distance"`
	Metric       string `json:"metric,omitempty"` // "levenshtein" (default) or "hamming"
	VerifyOracle bool   `json:"verify_oracle,omitempty"`
}

// SearchResult summarizes bit-parallel approximate matches, Myers scores, and cross-verification certificates.
type SearchResult struct {
	Metric                                string     `json:"metric"`
	TextRuneLength                        int        `json:"text_rune_length"`
	PatternRuneLength                     int        `json:"pattern_rune_length"`
	WordBlocks64                          int        `json:"word_blocks_64"`
	MaxDistance                           int        `json:"max_distance"`
	GlobalEditDistance                    int        `json:"global_edit_distance"`
	MinSemiGlobalDistance                 int        `json:"min_semi_global_distance"`
	Hits                                  []MatchHit `json:"hits"`
	BitapMatchesMyersVerified             bool       `json:"bitap_matches_myers_verified"`
	WagnerFischerExactVerified            bool       `json:"wagner_fischer_exact_verified"`
	OptimalAlignmentReconstructedVerified bool       `json:"optimal_alignment_reconstructed_verified"`
}

type patternMask struct {
	runes    []rune
	m        int
	words    int
	lastMask uint64
	masks    map[rune][]uint64
	zeroWord []uint64
}

func compilePatternMask(pattern string) (patternMask, error) {
	pr := []rune(pattern)
	m := len(pr)
	if m == 0 {
		return patternMask{}, ErrEmptyPattern
	}
	words := (m + 63) / 64
	var lastMask uint64 = ^uint64(0)
	if rem := m % 64; rem != 0 {
		lastMask = (uint64(1) << rem) - 1
	}
	masks := make(map[rune][]uint64)
	for i, ch := range pr {
		vec, ok := masks[ch]
		if !ok {
			vec = make([]uint64, words)
			masks[ch] = vec
		}
		vec[i/64] |= uint64(1) << (uint(i) % 64)
	}
	return patternMask{
		runes:    pr,
		m:        m,
		words:    words,
		lastMask: lastMask,
		masks:    masks,
		zeroWord: make([]uint64, words),
	}, nil
}

func (pm *patternMask) maskFor(ch rune) []uint64 {
	if v, ok := pm.masks[ch]; ok {
		return v
	}
	return pm.zeroWord
}

func shl1Bitset(dst, src []uint64, lowBit uint64, lastMask uint64) {
	carry := lowBit & 1
	for w := 0; w < len(src); w++ {
		nextCarry := src[w] >> 63
		dst[w] = (src[w] << 1) | carry
		carry = nextCarry
	}
	dst[len(dst)-1] &= lastMask
}

func testBit(v []uint64, bitIdx int) bool {
	return (v[bitIdx/64]>>(uint(bitIdx)%64))&1 != 0
}

func setPrefixOnes(v []uint64, count int) {
	for w := range v {
		v[w] = 0
	}
	for i := 0; i < count; i++ {
		v[i/64] |= uint64(1) << (uint(i) % 64)
	}
}

// MyersEditDistance computes the exact global Levenshtein distance ed(a, b) in O(ceil(|a|/64) * |b|) time
// using Gene Myers' (1999) multi-word bit-parallel column-difference algorithm.
func MyersEditDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	if len(ra) > len(rb) {
		ra, rb = rb, ra
	}
	pm, _ := compilePatternMask(string(ra))
	scores := runMyersBitVector(pm, rb, true)
	return scores[len(scores)-1]
}

// MyersSemiGlobalScores returns for each 0-based text position t in [0, |text|-1] the minimum
// Levenshtein edit distance min_{0 <= s <= t+1} ed(pattern, text[s..t+1]) in O(ceil(m/64)*N) time.
func MyersSemiGlobalScores(text, pattern string) ([]int, error) {
	pm, err := compilePatternMask(pattern)
	if err != nil {
		return nil, err
	}
	tr := []rune(text)
	if len(tr) == 0 {
		return nil, nil
	}
	return runMyersBitVector(pm, tr, false), nil
}

func runMyersBitVector(pm patternMask, text []rune, globalMode bool) []int {
	wCount := pm.words
	vp := make([]uint64, wCount)
	vn := make([]uint64, wCount)
	for w := 0; w < wCount; w++ {
		vp[w] = ^uint64(0)
	}
	vp[wCount-1] &= pm.lastMask

	x := make([]uint64, wCount)
	d0 := make([]uint64, wCount)
	hp := make([]uint64, wCount)
	hn := make([]uint64, wCount)
	xh := make([]uint64, wCount)
	nh := make([]uint64, wCount)

	score := pm.m
	topWord := (pm.m - 1) / 64
	topBit := uint(pm.m-1) % 64
	var initShiftBit uint64
	if globalMode {
		initShiftBit = 1
	}

	out := make([]int, len(text))
	for t, ch := range text {
		eq := pm.maskFor(ch)

		// Multi-word (X & VP) + VP with exact carry propagation across 64-bit word blocks.
		var carry uint64
		for w := 0; w < wCount; w++ {
			xw := eq[w] | vn[w]
			x[w] = xw
			andV := xw & vp[w]
			sum, c1 := bits.Add64(andV, vp[w], carry)
			carry = c1
			d0w := (sum ^ vp[w]) | xw
			if w == wCount-1 {
				d0w &= pm.lastMask
			}
			d0[w] = d0w
			hpw := vn[w] | (^(d0w | vp[w]))
			hnw := vp[w] & d0w
			if w == wCount-1 {
				hpw &= pm.lastMask
				hnw &= pm.lastMask
			}
			hp[w] = hpw
			hn[w] = hnw
		}

		if (hp[topWord]>>topBit)&1 != 0 {
			score++
		} else if (hn[topWord]>>topBit)&1 != 0 {
			score--
		}
		out[t] = score

		shl1Bitset(xh, hp, initShiftBit, pm.lastMask)
		shl1Bitset(nh, hn, 0, pm.lastMask)

		for w := 0; w < wCount; w++ {
			vpw := nh[w] | (^(d0[w] | xh[w]))
			vnw := xh[w] & d0[w]
			if w == wCount-1 {
				vpw &= pm.lastMask
				vnw &= pm.lastMask
			}
			vp[w] = vpw
			vn[w] = vnw
		}
	}
	return out
}

// Search executes Wu-Manber multi-word bit-parallel k-edit / k-mismatch search and cross-verifies
// against Gene Myers' bit-vector algorithm and (optionally) Wagner-Fischer dynamic programming.
func Search(req SearchRequest) (SearchResult, error) {
	pm, err := compilePatternMask(req.Pattern)
	if err != nil {
		return SearchResult{}, err
	}
	if req.MaxDistance < 0 {
		return SearchResult{}, ErrInvalidMaxDist
	}
	metric := strings.ToLower(strings.TrimSpace(req.Metric))
	if metric == "" {
		metric = "levenshtein"
	}
	if metric != "levenshtein" && metric != "hamming" {
		return SearchResult{}, fmt.Errorf("%w: %q", ErrInvalidMetric, req.Metric)
	}

	tr := []rune(req.Text)
	n := len(tr)
	m := pm.m
	k := req.MaxDistance
	if k > m {
		k = m
	}

	// Allocate Wu-Manber bitvectors R[0..k], R_old[0..k].
	rCur := make([][]uint64, k+1)
	rOld := make([][]uint64, k+1)
	for d := 0; d <= k; d++ {
		rCur[d] = make([]uint64, pm.words)
		rOld[d] = make([]uint64, pm.words)
		if metric == "levenshtein" && d > 0 {
			cnt := d
			if cnt > m {
				cnt = m
			}
			setPrefixOnes(rCur[d], cnt)
		}
	}

	tmpShift := make([]uint64, pm.words)
	tmpOr := make([]uint64, pm.words)
	tmpDelShift := make([]uint64, pm.words)

	// Record minimum d <= k matching ending at each t (-1 if > k).
	bitapEndDist := make([]int, n)
	for i := range bitapEndDist {
		bitapEndDist[i] = -1
	}

	// Note: if metric == "levenshtein" and k == m, empty substring matches with distance m everywhere,
	// and for each t >= 0 we take the minimum d in [0..k] with bit m-1 active.
	for t := 0; t < n; t++ {
		for d := 0; d <= k; d++ {
			copy(rOld[d], rCur[d])
		}
		eq := pm.maskFor(tr[t])

		// d = 0 exact match transition: R_0 = shl1(R_0_old, 1) & eq
		shl1Bitset(tmpShift, rOld[0], 1, pm.lastMask)
		for w := 0; w < pm.words; w++ {
			rCur[0][w] = tmpShift[w] & eq[w]
		}

		for d := 1; d <= k; d++ {
			shl1Bitset(tmpShift, rOld[d], 1, pm.lastMask)
			if metric == "hamming" {
				// Substitution only: (shl1(R_d_old) & eq) | shl1(R_{d-1}_old)
				shl1Bitset(tmpDelShift, rOld[d-1], 1, pm.lastMask)
				for w := 0; w < pm.words; w++ {
					rCur[d][w] = (tmpShift[w] & eq[w]) | tmpDelShift[w]
				}
			} else {
				// Levenshtein: (shl1(R_d_old) & eq) | shl1(R_{d-1}_old | R_{d-1}_new) | R_{d-1}_old
				for w := 0; w < pm.words; w++ {
					tmpOr[w] = rOld[d-1][w] | rCur[d-1][w]
				}
				shl1Bitset(tmpDelShift, tmpOr, 1, pm.lastMask)
				for w := 0; w < pm.words; w++ {
					rCur[d][w] = (tmpShift[w] & eq[w]) | tmpDelShift[w] | rOld[d-1][w]
				}
				rCur[d][pm.words-1] &= pm.lastMask
			}
		}

		for d := 0; d <= k; d++ {
			if testBit(rCur[d], m-1) {
				if metric == "hamming" && t+1 < m {
					// Require full m-character window for Hamming distance!
					continue
				}
				bitapEndDist[t] = d
				break
			}
		}
	}

	globalED := MyersEditDistance(req.Pattern, req.Text)
	minSemi := m
	myersOK := true

	var myersScores []int
	if metric == "levenshtein" && n > 0 {
		myersScores = runMyersBitVector(pm, tr, false)
		for t, sc := range myersScores {
			if sc < minSemi {
				minSemi = sc
			}
			if sc <= k {
				if bitapEndDist[t] != sc {
					myersOK = false
				}
			} else if bitapEndDist[t] != -1 {
				myersOK = false
			}
		}
	} else if metric == "hamming" {
		minSemi = m
		for t := m - 1; t < n; t++ {
			mm := 0
			for j := 0; j < m; j++ {
				if tr[t-m+1+j] != pm.runes[j] {
					mm++
				}
			}
			if mm < minSemi {
				minSemi = mm
			}
			if mm <= k {
				if bitapEndDist[t] != mm {
					myersOK = false
				}
			} else if bitapEndDist[t] != -1 {
				myersOK = false
			}
		}
	}

	// Reconstruct start offsets and verify standalone segment distances!
	var hits []MatchHit
	alignOK := true
	for t := 0; t < n; t++ {
		d := bitapEndDist[t]
		if d < 0 {
			continue
		}
		if metric == "hamming" {
			start := t - m + 1
			seg := string(tr[start : t+1])
			if hammingRunes(tr[start:t+1], pm.runes) != d {
				alignOK = false
			}
			hits = append(hits, MatchHit{
				StartPos:       start,
				EndPos:         t,
				MatchedSegment: seg,
				Distance:       d,
			})
		} else {
			start := bestStartForEnd(tr, pm.runes, t, d)
			seg := string(tr[start : t+1])
			if wagnerFischerGlobalRunes(tr[start:t+1], pm.runes) != d {
				alignOK = false
			}
			hits = append(hits, MatchHit{
				StartPos:       start,
				EndPos:         t,
				MatchedSegment: seg,
				Distance:       d,
			})
		}
	}

	wfOK := true
	if req.VerifyOracle {
		if wagnerFischerGlobalRunes(pm.runes, tr) != globalED {
			wfOK = false
		}
		if metric == "levenshtein" && n > 0 {
			wfScores := wagnerFischerSemiGlobalScores(pm.runes, tr)
			for t := 0; t < n; t++ {
				if wfScores[t] != myersScores[t] {
					wfOK = false
					break
				}
			}
		}
	}

	return SearchResult{
		Metric:                                metric,
		TextRuneLength:                        n,
		PatternRuneLength:                     m,
		WordBlocks64:                          pm.words,
		MaxDistance:                           req.MaxDistance,
		GlobalEditDistance:                    globalED,
		MinSemiGlobalDistance:                 minSemi,
		Hits:                                  hits,
		BitapMatchesMyersVerified:             myersOK,
		WagnerFischerExactVerified:            wfOK,
		OptimalAlignmentReconstructedVerified: alignOK,
	}, nil
}

func bestStartForEnd(text, pat []rune, endPos, targetDist int) int {
	m := len(pat)
	minLen := m - targetDist
	if minLen < 0 {
		minLen = 0
	}
	maxLen := m + targetDist
	bestStart := endPos + 1
	// Prefer shortest start offset (maximal non-trivial alignment) achieving targetDist; if targetDist == m, empty slice [endPos+1 : endPos+1] works too.
	for l := maxLen; l >= minLen; l-- {
		s := endPos + 1 - l
		if s < 0 {
			continue
		}
		if wagnerFischerGlobalRunes(text[s:endPos+1], pat) == targetDist {
			bestStart = s
			break
		}
	}
	return bestStart
}

func hammingRunes(a, b []rune) int {
	if len(a) != len(b) {
		return len(a) + len(b)
	}
	d := 0
	for i := range a {
		if a[i] != b[i] {
			d++
		}
	}
	return d
}

func wagnerFischerGlobalRunes(a, b []rune) int {
	m, n := len(a), len(b)
	prev := make([]int, m+1)
	cur := make([]int, m+1)
	for i := 0; i <= m; i++ {
		prev[i] = i
	}
	for j := 1; j <= n; j++ {
		cur[0] = j
		bj := b[j-1]
		for i := 1; i <= m; i++ {
			cost := 1
			if a[i-1] == bj {
				cost = 0
			}
			v := prev[i-1] + cost
			if prev[i]+1 < v {
				v = prev[i] + 1
			}
			if cur[i-1]+1 < v {
				v = cur[i-1] + 1
			}
			cur[i] = v
		}
		prev, cur = cur, prev
	}
	return prev[m]
}

func wagnerFischerSemiGlobalScores(pat, text []rune) []int {
	m, n := len(pat), len(text)
	prev := make([]int, m+1)
	cur := make([]int, m+1)
	for i := 0; i <= m; i++ {
		prev[i] = i
	}
	scores := make([]int, n)
	for t := 0; t < n; t++ {
		cur[0] = 0 // free start anywhere in text!
		ch := text[t]
		for i := 1; i <= m; i++ {
			cost := 1
			if pat[i-1] == ch {
				cost = 0
			}
			v := prev[i-1] + cost
			if prev[i]+1 < v {
				v = prev[i] + 1
			}
			if cur[i-1]+1 < v {
				v = cur[i-1] + 1
			}
			cur[i] = v
		}
		scores[t] = cur[m]
		prev, cur = cur, prev
	}
	return scores
}

// BuildCRISPROffTargetGuideBitapBenchmark constructs a 23-nt SpCas9 CRISPR guide + PAM approximate
// off-target genomic locus scan allowing up to k = 3 insertions/deletions/substitutions (DNA bulges + mismatches).
func BuildCRISPROffTargetGuideBitapBenchmark() SearchRequest {
	return SearchRequest{
		Text:         "ATGCGATCGAGTCCGAGCAGAAGAAGAAGGGCTAGCTGATCGTCCGAGCAGAAAGAAGAGGCTAGCTAGAGTCCGAGCAGAonTAGG",
		Pattern:      "GAGTCCGAGCAGAAGAAGAAGGG",
		MaxDistance:  3,
		Metric:       "levenshtein",
		VerifyOracle: true,
	}
}

// BuildMultiWordLongReadSeedBitapBenchmark constructs an 84-bp (> 64 bits, 2 uint64 word blocks)
// noisy Nanopore/PacBio long-read adapter-seed scan with insertions, deletions, and substitutions.
func BuildMultiWordLongReadSeedBitapBenchmark() SearchRequest {
	pat := "ACGTACGTACGTACGTAGCTAGCTAGCTAGCTGGCCTTAAGGCCTTAAGGCCTTAACCGGTTAAACCGGTTAAACCGGTTAAGG"
	// Embed mutated copy with 1 deletion, 1 insertion, and 2 substitutions (distance = 4).
	mut := "ACGTACGTACGTACGTAGCTAGCTAGTAGCTGGCCTTAAGGCCTTTAAGGCCTTAACCGGTTTAACCGGTTAAACCGGTTAAGG"
	return SearchRequest{
		Text:         "TTTTGGGGCCCCAAAA" + mut + "CCCCGGGGAAAATTTT",
		Pattern:      pat,
		MaxDistance:  5,
		Metric:       "levenshtein",
		VerifyOracle: true,
	}
}
