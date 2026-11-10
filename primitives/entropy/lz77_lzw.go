package entropy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

var ErrCorruptLZWStream = errors.New("entropy: corrupt or truncated variable-width LZW stream")

// LempelZivOptimalAndLZWReport summarizes exact DP bit-optimal LZSS parsing, variable-width LZW
// dictionary compression, and LZ78 Ziv-Lempel phrase complexity inside primitives/entropy.
type LempelZivOptimalAndLZWReport struct {
	InputLengthBytes           int     `json:"input_length_bytes"`
	GreedyLZSSBitCost          int     `json:"greedy_lzss_bit_cost"`
	OptimalLZSSBitCost         int     `json:"optimal_lzss_bit_cost"`
	LZSSCompressedBytes        []byte  `json:"lzss_compressed_bytes"`
	LZSSCompressionRatio       float64 `json:"lzss_compression_ratio"`
	LZWCompressedBytes         []byte  `json:"lzw_compressed_bytes"`
	LZWCompressionRatio        float64 `json:"lzw_compression_ratio"`
	LZWMaxBitWidthReached      int     `json:"lzw_max_bit_width_reached"`
	LZ78PhraseCount            int     `json:"lz78_phrase_count"`
	NormalizedLZ78Complexity   float64 `json:"normalized_lz78_complexity"`
	OptimalBeatsGreedyVerified bool    `json:"optimal_beats_greedy_verified"`
	LZSSLosslessVerified       bool    `json:"lzss_lossless_verified"`
	LZWLosslessVerified        bool    `json:"lzw_lossless_verified"`
}

type lzBitWriter struct {
	buf []byte
	cur byte
	cnt uint
}

func (w *lzBitWriter) put(val uint32, nBits uint) {
	for i := int(nBits) - 1; i >= 0; i-- {
		w.cur = (w.cur << 1) | byte((val>>uint(i))&1)
		w.cnt++
		if w.cnt == 8 {
			w.buf = append(w.buf, w.cur)
			w.cur, w.cnt = 0, 0
		}
	}
}

func (w *lzBitWriter) flush() []byte {
	if w.cnt > 0 {
		w.cur <<= (8 - w.cnt)
		w.buf = append(w.buf, w.cur)
		w.cur, w.cnt = 0, 0
	}
	return w.buf
}

type lzBitReader struct {
	data []byte
	bIdx int
	bit  uint
}

func (r *lzBitReader) get(nBits uint) (uint32, bool) {
	var v uint32
	for i := uint(0); i < nBits; i++ {
		if r.bIdx >= len(r.data) {
			return 0, false
		}
		b := (r.data[r.bIdx] >> (7 - r.bit)) & 1
		v = (v << 1) | uint32(b)
		r.bit++
		if r.bit == 8 {
			r.bit = 0
			r.bIdx++
		}
	}
	return v, true
}

// EncodeLZWVariableWidth compresses data using Terry Welch's variable-width (9..12 bit) LZW codec.
func EncodeLZWVariableWidth(data []byte) ([]byte, int) {
	const (
		clearCode = 256
		eoiCode   = 257
		firstCode = 258
		minBits   = 9
		maxBits   = 12
		maxTable  = 1 << maxBits
	)
	var bw lzBitWriter
	if len(data) == 0 {
		bw.put(eoiCode, minBits)
		return bw.flush(), minBits
	}
	type key struct {
		p int
		c byte
	}
	dict := make(map[key]int, maxTable)
	nextCode := firstCode
	width := uint(minBits)
	maxWidth := minBits

	bw.put(clearCode, width)
	w := int(data[0])
	for i := 1; i < len(data); i++ {
		k := data[i]
		if existing, ok := dict[key{p: w, c: k}]; ok {
			w = existing
			continue
		}
		bw.put(uint32(w), width)
		if nextCode < maxTable {
			dict[key{p: w, c: k}] = nextCode
			nextCode++
			if nextCode > (1<<width) && width < maxBits {
				width++
				if int(width) > maxWidth {
					maxWidth = int(width)
				}
			}
		} else {
			bw.put(clearCode, width)
			dict = make(map[key]int, maxTable)
			nextCode = firstCode
			width = minBits
		}
		w = int(k)
	}
	bw.put(uint32(w), width)
	bw.put(eoiCode, width)
	return bw.flush(), maxWidth
}

// DecodeLZWVariableWidth decompresses a variable-width (9..12 bit) LZW stream, handling KwKwK sequences.
func DecodeLZWVariableWidth(encoded []byte) ([]byte, error) {
	const (
		clearCode = 256
		eoiCode   = 257
		firstCode = 258
		minBits   = 9
		maxBits   = 12
		maxTable  = 1 << maxBits
	)
	br := &lzBitReader{data: encoded}
	width := uint(minBits)
	reset := func() ([][]byte, int) {
		tbl := make([][]byte, maxTable)
		for i := 0; i < 256; i++ {
			tbl[i] = []byte{byte(i)}
		}
		return tbl, firstCode
	}
	tbl, nextCode := reset()
	var out, prev []byte
	for {
		code, ok := br.get(width)
		if !ok {
			return nil, ErrCorruptLZWStream
		}
		c := int(code)
		if c == eoiCode {
			break
		}
		if c == clearCode {
			tbl, nextCode = reset()
			width = minBits
			prev = nil
			continue
		}
		var entry []byte
		if c < nextCode && len(tbl[c]) > 0 {
			entry = tbl[c]
		} else if c == nextCode && len(prev) > 0 {
			kw := make([]byte, len(prev)+1)
			copy(kw, prev)
			kw[len(prev)] = prev[0]
			entry = kw
		} else {
			return nil, ErrCorruptLZWStream
		}
		out = append(out, entry...)
		if len(prev) > 0 && nextCode < maxTable {
			np := make([]byte, len(prev)+1)
			copy(np, prev)
			np[len(prev)] = entry[0]
			tbl[nextCode] = np
			nextCode++
			if nextCode == (1<<width) && width < maxBits {
				width++
			}
		}
		prev = entry
	}
	return out, nil
}

// CompressLempelZivOptimalAndLZW executes backward DP bit-optimal LZSS parsing alongside variable-width LZW
// and LZ78 phrase complexity inside primitives/entropy with zero sibling imports.
func CompressLempelZivOptimalAndLZW(data []byte) (LempelZivOptimalAndLZWReport, error) {
	n := len(data)
	if n == 0 {
		return LempelZivOptimalAndLZWReport{}, nil
	}
	const (
		winSize   = 4096
		minMatch  = 3
		maxMatch  = 66
		litBits   = 9
		matchBits = 19
		hSize     = 1 << 13
	)
	head := make([]int, hSize)
	for i := range head {
		head[i] = -1
	}
	prev := make([]int, n)
	for i := range prev {
		prev[i] = -1
	}
	cands := make([][]int, n)
	for i := 0; i+minMatch <= n; i++ {
		v := uint32(data[i]) | (uint32(data[i+1]) << 8) | (uint32(data[i+2]) << 16)
		h := int((v * 0x1E35A7BD) >> (32 - 13))
		p := head[h]
		prev[i] = p
		head[h] = i
		bestSeen, steps := 0, 0
		for p >= 0 && i-p <= winSize && steps < 128 {
			steps++
			ml, lim := 0, maxMatch
			if i+lim > n {
				lim = n - i
			}
			for ml < lim && data[p+ml] == data[i+ml] {
				ml++
			}
			if ml >= minMatch && ml > bestSeen {
				off := i - p
				startL := minMatch
				if bestSeen+1 > startL {
					startL = bestSeen + 1
				}
				for l := startL; l <= ml; l++ {
					cands[i] = append(cands[i], (l<<16)|off)
				}
				bestSeen = ml
				if bestSeen == lim {
					break
				}
			}
			p = prev[p]
		}
	}

	greedyBits := 0
	for i := 0; i < n; {
		if len(cands[i]) > 0 {
			ml := cands[i][len(cands[i])-1] >> 16
			greedyBits += matchBits
			i += ml
		} else {
			greedyBits += litBits
			i++
		}
	}

	dp := make([]int, n+1)
	cLen := make([]int, n)
	cOff := make([]int, n)
	for i := n - 1; i >= 0; i-- {
		best := litBits + dp[i+1]
		bl, bo := 1, 0
		for _, pk := range cands[i] {
			ml, off := pk>>16, pk&0xFFFF
			if cost := matchBits + dp[i+ml]; cost < best {
				best, bl, bo = cost, ml, off
			}
		}
		dp[i], cLen[i], cOff[i] = best, bl, bo
	}

	var bw lzBitWriter
	for i := 0; i < n; {
		if cLen[i] >= minMatch {
			bw.put(1, 1)
			bw.put(uint32(cOff[i]-1), 12)
			bw.put(uint32(cLen[i]-minMatch), 6)
			i += cLen[i]
		} else {
			bw.put(0, 1)
			bw.put(uint32(data[i]), 8)
			i++
		}
	}
	pay := bw.flush()
	lzssOut := make([]byte, 4+len(pay))
	binary.BigEndian.PutUint32(lzssOut[0:4], uint32(n))
	copy(lzssOut[4:], pay)

	// Decode LZSS to verify lossless roundtrip
	br := &lzBitReader{data: lzssOut[4:]}
	decLZSS := make([]byte, 0, n)
	lzssOK := true
	for len(decLZSS) < n {
		fl, ok := br.get(1)
		if !ok {
			lzssOK = false
			break
		}
		if fl == 0 {
			lit, ok := br.get(8)
			if !ok {
				lzssOK = false
				break
			}
			decLZSS = append(decLZSS, byte(lit))
		} else {
			om1, ok1 := br.get(12)
			lm3, ok2 := br.get(6)
			if !ok1 || !ok2 {
				lzssOK = false
				break
			}
			off := int(om1) + 1
			ln := int(lm3) + minMatch
			if off <= 0 || off > len(decLZSS) {
				lzssOK = false
				break
			}
			st := len(decLZSS) - off
			for k := 0; k < ln && len(decLZSS) < n; k++ {
				decLZSS = append(decLZSS, decLZSS[st+k])
			}
		}
	}
	lzssOK = lzssOK && bytes.Equal(decLZSS, data)

	lzwOut, maxW := EncodeLZWVariableWidth(data)
	decLZW, errLZW := DecodeLZWVariableWidth(lzwOut)
	lzwOK := errLZW == nil && bytes.Equal(decLZW, data)

	type tEdge struct {
		node int
		ch   byte
	}
	trie := make(map[tEdge]int, n/2+1)
	nextN, cur, phrases := 1, 0, 0
	for _, b := range data {
		if ch, ok := trie[tEdge{node: cur, ch: b}]; ok {
			cur = ch
		} else {
			phrases++
			trie[tEdge{node: cur, ch: b}] = nextN
			nextN++
			cur = 0
		}
	}
	if cur != 0 {
		phrases++
	}
	normLZ := 1.0
	if n > 1 {
		normLZ = float64(phrases) * math.Log2(float64(n)) / float64(n)
	}

	return LempelZivOptimalAndLZWReport{
		InputLengthBytes:           n,
		GreedyLZSSBitCost:          greedyBits,
		OptimalLZSSBitCost:         dp[0],
		LZSSCompressedBytes:        lzssOut,
		LZSSCompressionRatio:       float64(len(lzssOut)) / float64(n),
		LZWCompressedBytes:         lzwOut,
		LZWCompressionRatio:        float64(len(lzwOut)) / float64(n),
		LZWMaxBitWidthReached:      maxW,
		LZ78PhraseCount:            phrases,
		NormalizedLZ78Complexity:   normLZ,
		OptimalBeatsGreedyVerified: dp[0] <= greedyBits,
		LZSSLosslessVerified:       lzssOK,
		LZWLosslessVerified:        lzwOK,
	}, nil
}
