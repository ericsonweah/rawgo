package bwt

import (
	"bytes"
	"fmt"
	"math"
)

// TransformRequest configures SA-IS Burrows-Wheeler Transform, Move-To-Front, Zero-RLE compression,
// and LF-mapping lossless decompression + backward-search pattern counting.
type TransformRequest struct {
	Input         string   `json:"input,omitempty"`
	Data          []byte   `json:"data,omitempty"`
	QueryPatterns []string `json:"query_patterns,omitempty"`
}

// PatternCount records exact O(|P|) backward-search occurrence counts over the SA-IS BWT.
type PatternCount struct {
	Pattern string `json:"pattern"`
	Count   int    `json:"count"`
}

// TransformResult summarizes the SA-IS suffix array, Kasai LCP statistics, BWT+MTF+RLE0 pipeline,
// and formal suffix-sort, LF-bijection, and exact lossless inversion certificates.
type TransformResult struct {
	InputLengthBytes               int            `json:"input_length_bytes"`
	SentinelIndex                  int            `json:"sentinel_index"`
	SAISRecursionDepth             int            `json:"sais_recursion_depth"`
	LMSSubstringCount              int            `json:"lms_substring_count"`
	MaxLCP                         int            `json:"max_lcp"`
	SuffixArray                    []int          `json:"suffix_array,omitempty"`
	LCPArray                       []int          `json:"lcp_array,omitempty"`
	BWTBytes                       []byte         `json:"bwt_bytes"`
	MTFBytes                       []byte         `json:"mtf_bytes"`
	RLECompressedBytes             []byte         `json:"rle_compressed_bytes"`
	CompressedLengthBytes          int            `json:"compressed_length_bytes"`
	CompressionRatio               float64        `json:"compression_ratio"`
	InputEntropyBitsPerByte        float64        `json:"input_entropy_bits_per_byte"`
	MTFZeroFraction                float64        `json:"mtf_zero_fraction"`
	PatternCounts                  []PatternCount `json:"pattern_counts,omitempty"`
	ReconstructedString            string         `json:"reconstructed_string,omitempty"`
	SAISOrderVerified              bool           `json:"sais_order_verified"`
	LFBijectionVerified            bool           `json:"lf_bijection_verified"`
	MTFRoundtripVerified           bool           `json:"mtf_roundtrip_verified"`
	ExactLosslessInversionVerified bool           `json:"exact_lossless_inversion_verified"`
}

// BuildSuffixArraySAIS computes the sentinel-augmented suffix array (length N+1, where SA[0] = N is
// the unique sentinel $) in O(N) time using Nong, Zhang & Chan's Induced Suffix Sorting (SA-IS).
func BuildSuffixArraySAIS(data []byte) (sa []int, lmsCount int, recursionDepth int) {
	n := len(data)
	s := make([]int, n+1)
	for i, b := range data {
		s[i] = int(b) + 1
	}
	s[n] = 0
	sa, lmsCount, recursionDepth = saisRecursive(s, 257, 1)
	return sa, lmsCount, recursionDepth
}

func saisRecursive(s []int, alphaSize int, depth int) ([]int, int, int) {
	n := len(s)
	if n == 1 {
		return []int{0}, 0, depth
	}
	if n == 2 {
		// s[1] == 0 < s[0]
		return []int{1, 0}, 1, depth
	}

	// 1. S-type (true) and L-type (false) suffix classification right-to-left
	isS := make([]bool, n)
	isS[n-1] = true
	for i := n - 2; i >= 0; i-- {
		if s[i] < s[i+1] {
			isS[i] = true
		} else if s[i] > s[i+1] {
			isS[i] = false
		} else {
			isS[i] = isS[i+1]
		}
	}
	isLMS := func(i int) bool {
		return i > 0 && isS[i] && !isS[i-1]
	}

	// 2. Character bucket counts and head/tail bucket helper
	counts := make([]int, alphaSize)
	for _, ch := range s {
		counts[ch]++
	}
	bkt := make([]int, alphaSize)
	fillBuckets := func(tail bool) {
		sum := 0
		for c := 0; c < alphaSize; c++ {
			if tail {
				sum += counts[c]
				bkt[c] = sum - 1
			} else {
				bkt[c] = sum
				sum += counts[c]
			}
		}
	}

	induceSort := func(sa []int) {
		// Pass A: left-to-right L-type induction
		fillBuckets(false)
		for i := 0; i < n; i++ {
			j := sa[i] - 1
			if sa[i] > 0 && !isS[j] {
				c := s[j]
				sa[bkt[c]] = j
				bkt[c]++
			}
		}
		// Pass B: right-to-left S-type induction
		fillBuckets(true)
		for i := n - 1; i >= 0; i-- {
			j := sa[i] - 1
			if sa[i] > 0 && isS[j] {
				c := s[j]
				sa[bkt[c]] = j
				bkt[c]--
			}
		}
	}

	// 3. Collect LMS positions in text order and scatter into bucket tails
	sa := make([]int, n)
	for i := range sa {
		sa[i] = -1
	}
	fillBuckets(true)
	var lmsPositions []int
	for i := 1; i < n; i++ {
		if isLMS(i) {
			lmsPositions = append(lmsPositions, i)
			c := s[i]
			sa[bkt[c]] = i
			bkt[c]--
		}
	}
	mLMS := len(lmsPositions)
	induceSort(sa)

	// 4. Compact sorted LMS suffixes and assign lexical names to LMS-substrings
	sortedLMS := make([]int, 0, mLMS)
	for _, p := range sa {
		if p >= 0 && isLMS(p) {
			sortedLMS = append(sortedLMS, p)
		}
	}

	lmsSubstrEqual := func(a, b int) bool {
		if a == b {
			return true
		}
		for d := 0; ; d++ {
			if s[a+d] != s[b+d] || isS[a+d] != isS[b+d] {
				return false
			}
			if d > 0 && (isLMS(a+d) || isLMS(b+d)) {
				return isLMS(a+d) && isLMS(b+d)
			}
		}
	}

	namesAt := make([]int, n)
	for i := range namesAt {
		namesAt[i] = -1
	}
	curName := 0
	namesAt[sortedLMS[0]] = 0
	for i := 1; i < len(sortedLMS); i++ {
		prev := sortedLMS[i-1]
		curr := sortedLMS[i]
		if !lmsSubstrEqual(prev, curr) {
			curName++
		}
		namesAt[curr] = curName
	}
	nameCount := curName + 1

	s1 := make([]int, mLMS)
	for idx, pos := range lmsPositions {
		s1[idx] = namesAt[pos]
	}

	// 5. Recursively sort reduced LMS string if duplicate LMS-substring names exist
	var sa1 []int
	maxDepth := depth
	if nameCount < mLMS {
		var subDepth int
		sa1, _, subDepth = saisRecursive(s1, nameCount, depth+1)
		if subDepth > maxDepth {
			maxDepth = subDepth
		}
	} else {
		sa1 = make([]int, mLMS)
		for idx, nm := range s1 {
			sa1[nm] = idx
		}
	}

	// 6. Final induced sort from exact sorted LMS suffixes
	for i := range sa {
		sa[i] = -1
	}
	fillBuckets(true)
	for i := mLMS - 1; i >= 0; i-- {
		pos := lmsPositions[sa1[i]]
		c := s[pos]
		sa[bkt[c]] = pos
		bkt[c]--
	}
	induceSort(sa)

	return sa, mLMS, maxDepth
}

// BuildKasaiLCP computes the O(N) Kasai Longest Common Prefix array over plain suffix array plainSA.
func BuildKasaiLCP(data []byte, plainSA []int) ([]int, int) {
	n := len(data)
	if n == 0 {
		return nil, 0
	}
	rank := make([]int, n)
	for i, pos := range plainSA {
		rank[pos] = i
	}
	lcp := make([]int, n)
	h := 0
	maxLCP := 0
	for i := 0; i < n; i++ {
		r := rank[i]
		if r == 0 {
			h = 0
			continue
		}
		j := plainSA[r-1]
		for i+h < n && j+h < n && data[i+h] == data[j+h] {
			h++
		}
		lcp[r] = h
		if h > maxLCP {
			maxLCP = h
		}
		if h > 0 {
			h--
		}
	}
	return lcp, maxLCP
}

// EncodeMTF applies the Move-To-Front transform over a 256-byte dynamic alphabet.
func EncodeMTF(data []byte) []byte {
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

// DecodeMTF inverts the Move-To-Front transform.
func DecodeMTF(mtf []byte) []byte {
	var dict [256]byte
	for i := 0; i < 256; i++ {
		dict[i] = byte(i)
	}
	out := make([]byte, len(mtf))
	for i, idx := range mtf {
		b := dict[idx]
		out[i] = b
		copy(dict[1:int(idx)+1], dict[0:idx])
		dict[0] = b
	}
	return out
}

// EncodeZeroRLE compresses runs of 3..256 zeros into [0xFF, byte(runLen-2)] while escaping literal 0xFF as [0xFF, 0x00].
func EncodeZeroRLE(mtf []byte) []byte {
	out := make([]byte, 0, len(mtf))
	n := len(mtf)
	for i := 0; i < n; {
		if mtf[i] == 0 {
			j := i
			for j < n && mtf[j] == 0 && (j-i) < 256 {
				j++
			}
			run := j - i
			if run >= 3 {
				out = append(out, 0xFF, byte(run-2))
			} else {
				for k := 0; k < run; k++ {
					out = append(out, 0x00)
				}
			}
			i = j
			continue
		}
		if mtf[i] == 0xFF {
			out = append(out, 0xFF, 0x00)
		} else {
			out = append(out, mtf[i])
		}
		i++
	}
	return out
}

// DecodeZeroRLE losslessly decodes streams produced by EncodeZeroRLE.
func DecodeZeroRLE(enc []byte) ([]byte, error) {
	out := make([]byte, 0, len(enc)*2)
	for i := 0; i < len(enc); i++ {
		if enc[i] != 0xFF {
			out = append(out, enc[i])
			continue
		}
		if i+1 >= len(enc) {
			return nil, fmt.Errorf("bwt: truncated 0xFF escape at end of RLE0 stream")
		}
		code := enc[i+1]
		i++
		if code == 0x00 {
			out = append(out, 0xFF)
		} else {
			run := int(code) + 2
			for k := 0; k < run; k++ {
				out = append(out, 0x00)
			}
		}
	}
	return out, nil
}

// InvertBWT reconstructs the exact original byte slice in O(N) time from the sentinel-augmented
// BWT column (length N+1) and sentinelIndex (row k where L[k] is the virtual sentinel $).
func InvertBWT(bwtCol []byte, sentinelIndex int) (decoded []byte, lfBijectionOK bool, err error) {
	m := len(bwtCol)
	if m == 0 {
		return nil, false, fmt.Errorf("bwt: empty BWT column")
	}
	if sentinelIndex < 0 || sentinelIndex >= m {
		return nil, false, fmt.Errorf("bwt: sentinel_index %d out of range [0, %d)", sentinelIndex, m)
	}
	n := m - 1
	if n == 0 {
		return []byte{}, true, nil
	}

	// Symbols in L: row == sentinelIndex has symbol 0 ($); other rows r have symbol int(bwtCol[r]) + 1
	var counts [257]int
	ranks := make([]int, m)
	for r := 0; r < m; r++ {
		sym := 0
		if r != sentinelIndex {
			sym = int(bwtCol[r]) + 1
		}
		ranks[r] = counts[sym]
		counts[sym]++
	}
	var cTable [257]int
	cum := 0
	for s := 0; s < 257; s++ {
		cTable[s] = cum
		cum += counts[s]
	}

	lf := make([]int, m)
	seenLF := make([]bool, m)
	bijection := true
	for r := 0; r < m; r++ {
		sym := 0
		if r != sentinelIndex {
			sym = int(bwtCol[r]) + 1
		}
		nxt := cTable[sym] + ranks[r]
		if nxt < 0 || nxt >= m || seenLF[nxt] {
			bijection = false
		} else {
			seenLF[nxt] = true
		}
		lf[r] = nxt
	}

	// Reconstruct backwards starting at row 0 (which corresponds to suffix $ at index N, so L[0] = data[N-1])
	decoded = make([]byte, n)
	row := 0
	steps := 0
	for idx := n - 1; idx >= 0; idx-- {
		if row == sentinelIndex {
			return nil, false, fmt.Errorf("bwt: premature sentinel encountered during LF walk at step %d", steps)
		}
		decoded[idx] = bwtCol[row]
		row = lf[row]
		steps++
	}
	// After n steps from row 0, LF must land on sentinelIndex (whose LF[sentinelIndex] == 0 closes the m-cycle!)
	singleCycle := bijection && row == sentinelIndex && lf[sentinelIndex] == 0
	return decoded, singleCycle, nil
}

// Transform executes SA-IS suffix sorting, sentinel BWT, MTF, Zero-RLE compression, O(|P|) backward
// pattern counting, and O(N) LF-mapping exact lossless inversion verification.
func Transform(req TransformRequest) (TransformResult, error) {
	data := req.Data
	fromString := false
	if len(data) == 0 && len(req.Input) > 0 {
		data = []byte(req.Input)
		fromString = true
	} else if len(req.Input) > 0 && len(req.Data) == 0 {
		fromString = true
	}
	if len(data) == 0 {
		return TransformResult{}, fmt.Errorf("bwt: provide non-empty input or data")
	}

	n := len(data)
	sa, lmsCount, recDepth := BuildSuffixArraySAIS(data)
	plainSA := sa[1:] // sa[0] == n is the unique $ sentinel

	// Verify SA-IS suffix array is a valid strictly sorted permutation of 0..n
	saisOK := len(sa) == n+1 && sa[0] == n
	seenPos := make([]bool, n+1)
	if saisOK {
		seenPos[sa[0]] = true
		for i := 1; i <= n; i++ {
			p := sa[i]
			if p < 0 || p >= n || seenPos[p] {
				saisOK = false
				break
			}
			seenPos[p] = true
			if i >= 2 {
				prev := sa[i-1]
				if bytes.Compare(data[prev:], data[p:]) >= 0 {
					saisOK = false
					break
				}
			}
		}
	}

	lcp, maxLCP := BuildKasaiLCP(data, plainSA)

	// Construct sentinel-augmented BWT column L of length n+1
	bwtCol := make([]byte, n+1)
	sentinelIdx := -1
	for r, pos := range sa {
		if pos == 0 {
			sentinelIdx = r
			bwtCol[r] = 0
		} else {
			bwtCol[r] = data[pos-1]
		}
	}

	mtfBytes := EncodeMTF(bwtCol)
	mtfDecoded := DecodeMTF(mtfBytes)
	mtfOK := bytes.Equal(mtfDecoded, bwtCol)

	rleBytes := EncodeZeroRLE(mtfBytes)
	rleDecoded, err := DecodeZeroRLE(rleBytes)
	if err != nil {
		return TransformResult{}, err
	}
	recoveredMTF := DecodeMTF(rleDecoded)
	reconstructed, lfCycleOK, err := InvertBWT(recoveredMTF, sentinelIdx)
	if err != nil {
		return TransformResult{}, err
	}
	losslessOK := bytes.Equal(reconstructed, data)

	// Backward search over sentinel-augmented BWT for query patterns
	var counts [257]int
	occ := make([][257]int, n+2)
	for r := 0; r <= n; r++ {
		sym := 0
		if r != sentinelIdx {
			sym = int(bwtCol[r]) + 1
		}
		occ[r+1] = occ[r]
		occ[r+1][sym]++
		counts[sym]++
	}
	var cTable [257]int
	cum := 0
	for s := 0; s < 257; s++ {
		cTable[s] = cum
		cum += counts[s]
	}

	var patCounts []PatternCount
	for _, pat := range req.QueryPatterns {
		pb := []byte(pat)
		if len(pb) == 0 {
			patCounts = append(patCounts, PatternCount{Pattern: pat, Count: 0})
			continue
		}
		sp, ep := 0, n+1
		for i := len(pb) - 1; i >= 0 && sp < ep; i-- {
			sym := int(pb[i]) + 1
			sp = cTable[sym] + occ[sp][sym]
			ep = cTable[sym] + occ[ep][sym]
		}
		cnt := 0
		if sp < ep {
			cnt = ep - sp
		}
		patCounts = append(patCounts, PatternCount{Pattern: pat, Count: cnt})
	}

	// Compute 0th-order Shannon entropy of input & MTF zero-run density
	var byteFreq [256]int
	for _, b := range data {
		byteFreq[b]++
	}
	var entropy float64
	invN := 1.0 / float64(n)
	for _, f := range byteFreq {
		if f > 0 {
			p := float64(f) * invN
			entropy -= p * math.Log2(p)
		}
	}
	zeroCount := 0
	for _, b := range mtfBytes {
		if b == 0 {
			zeroCount++
		}
	}
	zeroFrac := float64(zeroCount) / float64(len(mtfBytes))
	compRatio := float64(len(rleBytes)) / float64(n)

	out := TransformResult{
		InputLengthBytes:               n,
		SentinelIndex:                  sentinelIdx,
		SAISRecursionDepth:             recDepth,
		LMSSubstringCount:              lmsCount,
		MaxLCP:                         maxLCP,
		BWTBytes:                       bwtCol,
		MTFBytes:                       mtfBytes,
		RLECompressedBytes:             rleBytes,
		CompressedLengthBytes:          len(rleBytes),
		CompressionRatio:               compRatio,
		InputEntropyBitsPerByte:        entropy,
		MTFZeroFraction:                zeroFrac,
		PatternCounts:                  patCounts,
		SAISOrderVerified:              saisOK,
		LFBijectionVerified:            lfCycleOK,
		MTFRoundtripVerified:           mtfOK,
		ExactLosslessInversionVerified: losslessOK,
	}
	if n <= 256 {
		out.SuffixArray = plainSA
		out.LCPArray = lcp
	}
	if fromString || len(req.Input) > 0 {
		out.ReconstructedString = string(reconstructed)
	}
	return out, nil
}

// BuildRepetitiveCorpusBenchmark returns a repetitive text corpus that triggers multi-level
// recursive SA-IS LMS naming and achieves sub-0.50 compression ratio under BWT -> MTF -> RLE0.
func BuildRepetitiveCorpusBenchmark() (string, []string) {
	unit := "mississippi_bananabanana_abracadabra_"
	corpus := unit + unit + unit + unit + unit + "mississippi_bananabanana_abracadabra"
	queries := []string{"mississippi", "banana", "abra", "xyz"}
	return corpus, queries
}
