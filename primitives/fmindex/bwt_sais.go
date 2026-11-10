package fmindex

import (
	"bytes"
	"fmt"
)

// SAISBWTCompressionReport summarizes O(N) SA-IS suffix sorting, sentinel BWT, MTF + Zero-RLE
// compression, and LF-mapping exact lossless inversion inside primitives/fmindex.
type SAISBWTCompressionReport struct {
	InputLengthBytes               int     `json:"input_length_bytes"`
	SentinelIndex                  int     `json:"sentinel_index"`
	SAISRecursionDepth             int     `json:"sais_recursion_depth"`
	LMSSubstringCount              int     `json:"lms_substring_count"`
	CompressedLengthBytes          int     `json:"compressed_length_bytes"`
	CompressionRatio               float64 `json:"compression_ratio"`
	BWTBytes                       []byte  `json:"bwt_bytes"`
	RLECompressedBytes             []byte  `json:"rle_compressed_bytes"`
	SAISOrderVerified              bool    `json:"sais_order_verified"`
	LFBijectionVerified            bool    `json:"lf_bijection_verified"`
	ExactLosslessInversionVerified bool    `json:"exact_lossless_inversion_verified"`
}

// SuffixArraySAIS computes the sentinel-augmented suffix array (length N+1) of data in O(N) time
// via Nong, Zhang & Chan's Induced Suffix Sorting (SA-IS) inside primitives/fmindex.
func SuffixArraySAIS(data []byte) (sa []int, lmsCount int, recursionDepth int) {
	n := len(data)
	s := make([]int, n+1)
	for i, b := range data {
		s[i] = int(b) + 1
	}
	s[n] = 0
	return fmSAISRec(s, 257, 1)
}

func fmSAISRec(s []int, alphaSize int, depth int) ([]int, int, int) {
	n := len(s)
	if n == 1 {
		return []int{0}, 0, depth
	}
	if n == 2 {
		return []int{1, 0}, 1, depth
	}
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
	isLMS := func(i int) bool { return i > 0 && isS[i] && !isS[i-1] }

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
	induce := func(sa []int) {
		fillBuckets(false)
		for i := 0; i < n; i++ {
			if j := sa[i] - 1; sa[i] > 0 && !isS[j] {
				c := s[j]
				sa[bkt[c]] = j
				bkt[c]++
			}
		}
		fillBuckets(true)
		for i := n - 1; i >= 0; i-- {
			if j := sa[i] - 1; sa[i] > 0 && isS[j] {
				c := s[j]
				sa[bkt[c]] = j
				bkt[c]--
			}
		}
	}

	sa := make([]int, n)
	for i := range sa {
		sa[i] = -1
	}
	fillBuckets(true)
	var lmsPos []int
	for i := 1; i < n; i++ {
		if isLMS(i) {
			lmsPos = append(lmsPos, i)
			c := s[i]
			sa[bkt[c]] = i
			bkt[c]--
		}
	}
	mLMS := len(lmsPos)
	induce(sa)

	sortedLMS := make([]int, 0, mLMS)
	for _, p := range sa {
		if p >= 0 && isLMS(p) {
			sortedLMS = append(sortedLMS, p)
		}
	}
	lmsEq := func(a, b int) bool {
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
	names := make([]int, n)
	for i := range names {
		names[i] = -1
	}
	cur := 0
	names[sortedLMS[0]] = 0
	for i := 1; i < len(sortedLMS); i++ {
		if !lmsEq(sortedLMS[i-1], sortedLMS[i]) {
			cur++
		}
		names[sortedLMS[i]] = cur
	}
	nameCnt := cur + 1
	s1 := make([]int, mLMS)
	for idx, p := range lmsPos {
		s1[idx] = names[p]
	}

	var sa1 []int
	maxDepth := depth
	if nameCnt < mLMS {
		var sd int
		sa1, _, sd = fmSAISRec(s1, nameCnt, depth+1)
		if sd > maxDepth {
			maxDepth = sd
		}
	} else {
		sa1 = make([]int, mLMS)
		for idx, nm := range s1 {
			sa1[nm] = idx
		}
	}

	for i := range sa {
		sa[i] = -1
	}
	fillBuckets(true)
	for i := mLMS - 1; i >= 0; i-- {
		p := lmsPos[sa1[i]]
		c := s[p]
		sa[bkt[c]] = p
		bkt[c]--
	}
	induce(sa)
	return sa, mLMS, maxDepth
}

// BuildSAISBWTAndCompress runs O(N) SA-IS BWT, MTF, Zero-RLE compression, and LF-mapping lossless
// inversion verification over arbitrary binary/text data inside primitives/fmindex.
func BuildSAISBWTAndCompress(data []byte) (SAISBWTCompressionReport, error) {
	if len(data) == 0 {
		return SAISBWTCompressionReport{}, fmt.Errorf("fmindex: non-empty data required")
	}
	n := len(data)
	sa, lmsCnt, recDepth := SuffixArraySAIS(data)

	saisOK := len(sa) == n+1 && sa[0] == n
	for i := 2; i <= n && saisOK; i++ {
		if bytes.Compare(data[sa[i-1]:], data[sa[i]:]) >= 0 {
			saisOK = false
		}
	}

	bwtCol := make([]byte, n+1)
	sentinelIdx := -1
	for r, p := range sa {
		if p == 0 {
			sentinelIdx = r
			bwtCol[r] = 0
		} else {
			bwtCol[r] = data[p-1]
		}
	}

	mtf := MoveToFrontEncode(bwtCol)
	rle := make([]byte, 0, len(mtf))
	for i := 0; i < len(mtf); {
		if mtf[i] == 0 {
			j := i
			for j < len(mtf) && mtf[j] == 0 && (j-i) < 256 {
				j++
			}
			if j-i >= 3 {
				rle = append(rle, 0xFF, byte((j-i)-2))
			} else {
				for k := i; k < j; k++ {
					rle = append(rle, 0)
				}
			}
			i = j
			continue
		}
		if mtf[i] == 0xFF {
			rle = append(rle, 0xFF, 0)
		} else {
			rle = append(rle, mtf[i])
		}
		i++
	}

	// Decode RLE -> MTF -> LF BWT inversion
	decMTF := make([]byte, 0, len(mtf))
	for i := 0; i < len(rle); i++ {
		if rle[i] != 0xFF {
			decMTF = append(decMTF, rle[i])
			continue
		}
		code := rle[i+1]
		i++
		if code == 0 {
			decMTF = append(decMTF, 0xFF)
		} else {
			for k := 0; k < int(code)+2; k++ {
				decMTF = append(decMTF, 0)
			}
		}
	}
	recBWT := MoveToFrontDecode(decMTF)

	m := len(recBWT)
	var counts [257]int
	ranks := make([]int, m)
	for r := 0; r < m; r++ {
		sym := 0
		if r != sentinelIdx {
			sym = int(recBWT[r]) + 1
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
	seen := make([]bool, m)
	bij := true
	for r := 0; r < m; r++ {
		sym := 0
		if r != sentinelIdx {
			sym = int(recBWT[r]) + 1
		}
		nxt := cTable[sym] + ranks[r]
		if nxt < 0 || nxt >= m || seen[nxt] {
			bij = false
		} else {
			seen[nxt] = true
		}
		lf[r] = nxt
	}
	reconstructed := make([]byte, n)
	row := 0
	for idx := n - 1; idx >= 0; idx-- {
		reconstructed[idx] = recBWT[row]
		row = lf[row]
	}
	lfOK := bij && row == sentinelIdx && lf[sentinelIdx] == 0

	return SAISBWTCompressionReport{
		InputLengthBytes:               n,
		SentinelIndex:                  sentinelIdx,
		SAISRecursionDepth:             recDepth,
		LMSSubstringCount:              lmsCnt,
		CompressedLengthBytes:          len(rle),
		CompressionRatio:               float64(len(rle)) / float64(n),
		BWTBytes:                       bwtCol,
		RLECompressedBytes:             rle,
		SAISOrderVerified:              saisOK,
		LFBijectionVerified:            lfOK,
		ExactLosslessInversionVerified: bytes.Equal(reconstructed, data),
	}, nil
}
