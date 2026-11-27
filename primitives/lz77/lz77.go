package lz77

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

const (
	lzssMaxWindow = 4096 // 12-bit (offset - 1)
	lzssMinMatch  = 3
	lzssMaxMatch  = 66 // 6-bit (length - 3) => 3..66
	lzssLitBits   = 9  // 1 flag bit (0) + 8 literal bits
	lzssMatchBits = 19 // 1 flag bit (1) + 12 offset bits + 6 length bits

	lzwClearCode = 256
	lzwEOICode   = 257
	lzwFirstCode = 258
	lzwMinBits   = 9
	lzwMaxBits   = 12
	lzwMaxTable  = 1 << lzwMaxBits // 4096
)

// TokenLZSS represents either a literal byte (IsMatch == false) or a backward reference (Offset, Length).
type TokenLZSS struct {
	IsMatch bool `json:"is_match"`
	Literal byte `json:"literal,omitempty"`
	Offset  int  `json:"offset,omitempty"`
	Length  int  `json:"length,omitempty"`
}

// CompressRequest configures LZSS (greedy & DP bit-optimal), variable-width LZW, and LZ78 complexity analysis.
type CompressRequest struct {
	Input      string `json:"input,omitempty"`
	Data       []byte `json:"data,omitempty"`
	WindowSize int    `json:"window_size,omitempty"` // 1..4096 (default 4096)
	Strategy   string `json:"strategy,omitempty"`    // "optimal" (default) or "greedy"
}

// CompressResult summarizes LZSS greedy vs DP-optimal bit-packed streams, LZW variable-width compression,
// LZ78 phrase complexity, and exact byte-level lossless roundtrip certificates.
type CompressResult struct {
	InputLengthBytes           int         `json:"input_length_bytes"`
	Strategy                   string      `json:"strategy"`
	WindowSize                 int         `json:"window_size"`
	GreedyBitCost              int         `json:"greedy_bit_cost"`
	OptimalBitCost             int         `json:"optimal_bit_cost"`
	BitSavingsOptimalVsGreedy  int         `json:"bit_savings_optimal_vs_greedy"`
	LZSSTokenCount             int         `json:"lzss_token_count"`
	LZSSMatchTokenCount        int         `json:"lzss_match_token_count"`
	OverlappingMatchCount      int         `json:"overlapping_match_count"`
	LZSSCompressedBytes        []byte      `json:"lzss_compressed_bytes"`
	LZSSCompressedLength       int         `json:"lzss_compressed_length"`
	LZSSCompressionRatio       float64     `json:"lzss_compression_ratio"`
	LZWCompressedBytes         []byte      `json:"lzw_compressed_bytes"`
	LZWCompressedLength        int         `json:"lzw_compressed_length"`
	LZWCompressionRatio        float64     `json:"lzw_compression_ratio"`
	LZWMaxBitWidthReached      int         `json:"lzw_max_bit_width_reached"`
	LZ78PhraseCount            int         `json:"lz78_phrase_count"`
	NormalizedLZ78Complexity   float64     `json:"normalized_lz78_complexity"`
	ShannonEntropyBitsPerByte  float64     `json:"shannon_entropy_bits_per_byte"`
	SampleTokens               []TokenLZSS `json:"sample_tokens,omitempty"`
	WindowBoundsVerified       bool        `json:"window_bounds_verified"`
	OptimalBeatsGreedyVerified bool        `json:"optimal_beats_greedy_verified"`
	LZSSLosslessVerified       bool        `json:"lzss_lossless_verified"`
	LZWLosslessVerified        bool        `json:"lzw_lossless_verified"`
}

type bitWriter struct {
	buf      []byte
	curByte  byte
	bitCount uint
}

func (bw *bitWriter) writeBits(val uint32, nBits uint) {
	for i := int(nBits) - 1; i >= 0; i-- {
		bit := byte((val >> uint(i)) & 1)
		bw.curByte = (bw.curByte << 1) | bit
		bw.bitCount++
		if bw.bitCount == 8 {
			bw.buf = append(bw.buf, bw.curByte)
			bw.curByte = 0
			bw.bitCount = 0
		}
	}
}

func (bw *bitWriter) finish() []byte {
	if bw.bitCount > 0 {
		bw.curByte <<= (8 - bw.bitCount)
		bw.buf = append(bw.buf, bw.curByte)
		bw.curByte = 0
		bw.bitCount = 0
	}
	return bw.buf
}

type bitReader struct {
	data   []byte
	byteIx int
	bitIx  uint
}

func (br *bitReader) readBits(nBits uint) (uint32, bool) {
	var out uint32
	for i := uint(0); i < nBits; i++ {
		if br.byteIx >= len(br.data) {
			return 0, false
		}
		bit := (br.data[br.byteIx] >> (7 - br.bitIx)) & 1
		out = (out << 1) | uint32(bit)
		br.bitIx++
		if br.bitIx == 8 {
			br.bitIx = 0
			br.byteIx++
		}
	}
	return out, true
}

// buildBestMatchesByLen computes for each position i in [0, n) all best (closest) offsets for match lengths 3..maxLen.
func buildMatchCandidates(data []byte, windowSize int) [][]int {
	n := len(data)
	const hashBuckets = 1 << 13
	head := make([]int, hashBuckets)
	for i := range head {
		head[i] = -1
	}
	prev := make([]int, n)
	for i := range prev {
		prev[i] = -1
	}
	hash3 := func(i int) int {
		v := uint32(data[i]) | (uint32(data[i+1]) << 8) | (uint32(data[i+2]) << 16)
		return int((v * 0x1E35A7BD) >> (32 - 13))
	}

	// bestMatch[i] stores packed (length << 16) | offset for increasing lengths found along the hash chain
	candidates := make([][]int, n)
	for i := 0; i < n; i++ {
		if i+lzssMinMatch > n {
			continue
		}
		h := hash3(i)
		p := head[h]
		prev[i] = p
		head[h] = i

		bestSeen := 0
		steps := 0
		for p >= 0 && i-p <= windowSize && steps < 128 {
			steps++
			ml := 0
			limit := lzssMaxMatch
			if i+limit > n {
				limit = n - i
			}
			for ml < limit && data[p+ml] == data[i+ml] {
				ml++
			}
			if ml >= lzssMinMatch && ml > bestSeen {
				off := i - p
				for l := maxInt(lzssMinMatch, bestSeen+1); l <= ml; l++ {
					candidates[i] = append(candidates[i], (l<<16)|off)
				}
				bestSeen = ml
				if bestSeen == limit {
					break
				}
			}
			p = prev[p]
		}
	}
	return candidates
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// FactorizeLZSSGreedy parses data into greedy longest-match LZSS tokens.
func FactorizeLZSSGreedy(data []byte, windowSize int) ([]TokenLZSS, int) {
	if windowSize <= 0 || windowSize > lzssMaxWindow {
		windowSize = lzssMaxWindow
	}
	cands := buildMatchCandidates(data, windowSize)
	var tokens []TokenLZSS
	bitCost := 0
	for i := 0; i < len(data); {
		list := cands[i]
		if len(list) > 0 {
			packed := list[len(list)-1]
			ml := packed >> 16
			off := packed & 0xFFFF
			tokens = append(tokens, TokenLZSS{IsMatch: true, Offset: off, Length: ml})
			bitCost += lzssMatchBits
			i += ml
		} else {
			tokens = append(tokens, TokenLZSS{IsMatch: false, Literal: data[i]})
			bitCost += lzssLitBits
			i++
		}
	}
	return tokens, bitCost
}

// FactorizeLZSSOptimal computes the exact minimum-bit-cost LZSS parsing via backward shortest-path
// dynamic programming over the position DAG [0..N].
func FactorizeLZSSOptimal(data []byte, windowSize int) ([]TokenLZSS, int) {
	if windowSize <= 0 || windowSize > lzssMaxWindow {
		windowSize = lzssMaxWindow
	}
	n := len(data)
	if n == 0 {
		return nil, 0
	}
	cands := buildMatchCandidates(data, windowSize)

	dp := make([]int, n+1)
	choiceLen := make([]int, n)
	choiceOff := make([]int, n)

	for i := n - 1; i >= 0; i-- {
		// Literal transition: 9 bits
		bestCost := lzssLitBits + dp[i+1]
		bestLen := 1
		bestOff := 0

		for _, packed := range cands[i] {
			ml := packed >> 16
			off := packed & 0xFFFF
			cost := lzssMatchBits + dp[i+ml]
			if cost < bestCost {
				bestCost = cost
				bestLen = ml
				bestOff = off
			}
		}
		dp[i] = bestCost
		choiceLen[i] = bestLen
		choiceOff[i] = bestOff
	}

	var tokens []TokenLZSS
	for i := 0; i < n; {
		if choiceLen[i] >= lzssMinMatch {
			tokens = append(tokens, TokenLZSS{
				IsMatch: true,
				Offset:  choiceOff[i],
				Length:  choiceLen[i],
			})
			i += choiceLen[i]
		} else {
			tokens = append(tokens, TokenLZSS{
				IsMatch: false,
				Literal: data[i],
			})
			i++
		}
	}
	return tokens, dp[0]
}

// EncodeLZSS compresses data into a bit-packed LZSS binary stream using "optimal" (default) or "greedy" parsing.
func EncodeLZSS(data []byte, windowSize int, strategy string) ([]byte, []TokenLZSS, int) {
	var tokens []TokenLZSS
	var bits int
	if strategy == "greedy" {
		tokens, bits = FactorizeLZSSGreedy(data, windowSize)
	} else {
		tokens, bits = FactorizeLZSSOptimal(data, windowSize)
	}

	var bw bitWriter
	for _, tok := range tokens {
		if !tok.IsMatch {
			bw.writeBits(0, 1)
			bw.writeBits(uint32(tok.Literal), 8)
		} else {
			bw.writeBits(1, 1)
			bw.writeBits(uint32(tok.Offset-1), 12)
			bw.writeBits(uint32(tok.Length-lzssMinMatch), 6)
		}
	}
	payload := bw.finish()
	out := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(data)))
	copy(out[4:], payload)
	return out, tokens, bits
}

// DecodeLZSS reconstructs the exact byte slice from an EncodeLZSS stream, supporting overlapping run copies.
func DecodeLZSS(encoded []byte) ([]byte, error) {
	if len(encoded) < 4 {
		return nil, fmt.Errorf("lz77: truncated LZSS header")
	}
	origLen := int(binary.BigEndian.Uint32(encoded[0:4]))
	if origLen == 0 {
		return []byte{}, nil
	}
	br := &bitReader{data: encoded[4:]}
	out := make([]byte, 0, origLen)

	for len(out) < origLen {
		flag, ok := br.readBits(1)
		if !ok {
			return nil, fmt.Errorf("lz77: unexpected EOF in LZSS bitstream")
		}
		if flag == 0 {
			lit, ok := br.readBits(8)
			if !ok {
				return nil, fmt.Errorf("lz77: truncated literal in LZSS bitstream")
			}
			out = append(out, byte(lit))
		} else {
			offMinus1, ok1 := br.readBits(12)
			lenMinus3, ok2 := br.readBits(6)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("lz77: truncated match token in LZSS bitstream")
			}
			offset := int(offMinus1) + 1
			length := int(lenMinus3) + lzssMinMatch
			if offset <= 0 || offset > len(out) {
				return nil, fmt.Errorf("lz77: invalid backward offset %d at output pos %d", offset, len(out))
			}
			start := len(out) - offset
			for k := 0; k < length && len(out) < origLen; k++ {
				out = append(out, out[start+k])
			}
		}
	}
	return out, nil
}

// EncodeLZW compresses data using Terry Welch's variable-width (9 -> 12 bit) adaptive dictionary codec.
func EncodeLZW(data []byte) ([]byte, int) {
	var bw bitWriter
	if len(data) == 0 {
		bw.writeBits(lzwEOICode, lzwMinBits)
		return bw.finish(), lzwMinBits
	}

	type trieKey struct {
		prefix int
		ch     byte
	}
	dict := make(map[trieKey]int, lzwMaxTable)
	nextCode := lzwFirstCode
	width := uint(lzwMinBits)
	maxWidthReached := lzwMinBits

	bw.writeBits(lzwClearCode, width)

	wCode := int(data[0])
	for i := 1; i < len(data); i++ {
		k := data[i]
		key := trieKey{prefix: wCode, ch: k}
		if existing, ok := dict[key]; ok {
			wCode = existing
			continue
		}

		bw.writeBits(uint32(wCode), width)

		if nextCode < lzwMaxTable {
			dict[key] = nextCode
			nextCode++
			if nextCode > (1<<width) && width < lzwMaxBits {
				width++
				if int(width) > maxWidthReached {
					maxWidthReached = int(width)
				}
			}
		} else {
			// Emit CLEAR at current width and reset dictionary to 9-bit roots
			bw.writeBits(lzwClearCode, width)
			dict = make(map[trieKey]int, lzwMaxTable)
			nextCode = lzwFirstCode
			width = lzwMinBits
		}
		wCode = int(k)
	}

	bw.writeBits(uint32(wCode), width)
	bw.writeBits(lzwEOICode, width)
	return bw.finish(), maxWidthReached
}

// DecodeLZW decompresses a variable-width (9 -> 12 bit) LZW stream, handling the classic KwKwK special case.
func DecodeLZW(encoded []byte) ([]byte, error) {
	br := &bitReader{data: encoded}
	width := uint(lzwMinBits)

	initTable := func() ([][]byte, int) {
		tbl := make([][]byte, lzwMaxTable)
		for i := 0; i < 256; i++ {
			tbl[i] = []byte{byte(i)}
		}
		return tbl, lzwFirstCode
	}

	table, nextCode := initTable()
	var out []byte
	var prev []byte

	for {
		code, ok := br.readBits(width)
		if !ok {
			return nil, fmt.Errorf("lz77: unexpected EOF in LZW stream before EOI")
		}
		c := int(code)
		if c == lzwEOICode {
			break
		}
		if c == lzwClearCode {
			table, nextCode = initTable()
			width = lzwMinBits
			prev = nil
			continue
		}

		var entry []byte
		if c < nextCode && len(table[c]) > 0 {
			entry = table[c]
		} else if c == nextCode && len(prev) > 0 {
			// KwKwK special case: new phrase was immediately referenced!
			kwkwk := make([]byte, len(prev)+1)
			copy(kwkwk, prev)
			kwkwk[len(prev)] = prev[0]
			entry = kwkwk
		} else {
			return nil, fmt.Errorf("lz77: invalid LZW codeword %d (nextCode=%d, width=%d)", c, nextCode, width)
		}

		out = append(out, entry...)

		if len(prev) > 0 && nextCode < lzwMaxTable {
			newPhrase := make([]byte, len(prev)+1)
			copy(newPhrase, prev)
			newPhrase[len(prev)] = entry[0]
			table[nextCode] = newPhrase
			nextCode++
			if nextCode == (1<<width) && width < lzwMaxBits {
				width++
			}
		}

		prev = entry
	}
	return out, nil
}

// ComputeLZ78Complexity computes the exact LZ78 incremental trie phrase count c(n) and
// normalized Ziv-Lempel complexity c(n)*log2(n)/n.
func ComputeLZ78Complexity(data []byte) (phrases int, normalized float64) {
	n := len(data)
	if n == 0 {
		return 0, 0
	}
	type edge struct {
		node int
		ch   byte
	}
	trie := make(map[edge]int, n/2+1)
	nextNode := 1
	cur := 0
	for _, b := range data {
		if child, ok := trie[edge{node: cur, ch: b}]; ok {
			cur = child
		} else {
			phrases++
			trie[edge{node: cur, ch: b}] = nextNode
			nextNode++
			cur = 0
		}
	}
	if cur != 0 {
		phrases++
	}
	if n <= 1 {
		return phrases, 1.0
	}
	return phrases, float64(phrases) * math.Log2(float64(n)) / float64(n)
}

func shannonEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}
	var freq [256]int
	for _, b := range data {
		freq[b]++
	}
	invN := 1.0 / float64(len(data))
	var h float64
	for _, c := range freq {
		if c > 0 {
			p := float64(c) * invN
			h -= p * math.Log2(p)
		}
	}
	return h
}

// Compress executes both greedy and DP bit-optimal LZSS parsing, variable-width LZW encoding,
// LZ78 complexity analysis, and byte-exact roundtrip verification.
func Compress(req CompressRequest) (CompressResult, error) {
	raw := req.Data
	if len(raw) == 0 && len(req.Input) > 0 {
		raw = []byte(req.Input)
	}
	if len(raw) == 0 {
		return CompressResult{}, fmt.Errorf("lz77: non-empty input or data is required")
	}

	win := req.WindowSize
	if win <= 0 || win > lzssMaxWindow {
		win = lzssMaxWindow
	}
	strat := req.Strategy
	if strat == "" {
		strat = "optimal"
	}
	if strat != "optimal" && strat != "greedy" {
		return CompressResult{}, fmt.Errorf("lz77: strategy must be \"optimal\" or \"greedy\" (got %q)", strat)
	}

	_, greedyBits := FactorizeLZSSGreedy(raw, win)
	lzssStream, tokens, activeBits := EncodeLZSS(raw, win, strat)
	optBits := activeBits
	if strat != "optimal" {
		_, optBits = FactorizeLZSSOptimal(raw, win)
	}

	pos := 0
	winBoundsOK := true
	matchCount := 0
	overlapCount := 0
	for _, tok := range tokens {
		if !tok.IsMatch {
			pos++
			continue
		}
		matchCount++
		if tok.Offset < tok.Length {
			overlapCount++
		}
		if tok.Offset < 1 || tok.Offset > pos || tok.Offset > win || tok.Length < lzssMinMatch || tok.Length > lzssMaxMatch {
			winBoundsOK = false
		}
		pos += tok.Length
	}
	if pos != len(raw) {
		winBoundsOK = false
	}

	decLZSS, errLZSS := DecodeLZSS(lzssStream)
	lzssOK := errLZSS == nil && bytes.Equal(decLZSS, raw)

	lzwStream, maxBits := EncodeLZW(raw)
	decLZW, errLZW := DecodeLZW(lzwStream)
	lzwOK := errLZW == nil && bytes.Equal(decLZW, raw)

	phrases, normLZ78 := ComputeLZ78Complexity(raw)
	sample := tokens
	if len(sample) > 16 {
		sample = sample[:16]
	}

	return CompressResult{
		InputLengthBytes:           len(raw),
		Strategy:                   strat,
		WindowSize:                 win,
		GreedyBitCost:              greedyBits,
		OptimalBitCost:             optBits,
		BitSavingsOptimalVsGreedy:  greedyBits - optBits,
		LZSSTokenCount:             len(tokens),
		LZSSMatchTokenCount:        matchCount,
		OverlappingMatchCount:      overlapCount,
		LZSSCompressedBytes:        lzssStream,
		LZSSCompressedLength:       len(lzssStream),
		LZSSCompressionRatio:       float64(len(lzssStream)) / float64(len(raw)),
		LZWCompressedBytes:         lzwStream,
		LZWCompressedLength:        len(lzwStream),
		LZWCompressionRatio:        float64(len(lzwStream)) / float64(len(raw)),
		LZWMaxBitWidthReached:      maxBits,
		LZ78PhraseCount:            phrases,
		NormalizedLZ78Complexity:   normLZ78,
		ShannonEntropyBitsPerByte:  shannonEntropy(raw),
		SampleTokens:               sample,
		WindowBoundsVerified:       winBoundsOK,
		OptimalBeatsGreedyVerified: optBits <= greedyBits,
		LZSSLosslessVerified:       lzssOK,
		LZWLosslessVerified:        lzwOK,
	}, nil
}

// BuildStructuredLogCorpusBenchmark constructs a structured telemetry & repetitive run corpus
// exercising overlapping self-referential matches (offset < length), KwKwK LZW sequences,
// and DP bit-optimal parsing savings over greedy LZ77.
func BuildStructuredLogCorpusBenchmark() string {
	lineA := `{"ts":"2026-11-10T12:00:00Z","svc":"gateway","status":200,"path":"/api/v1/orders","lat_ms":1.42}` + "\n"
	lineB := `{"ts":"2026-11-10T12:00:01Z","svc":"gateway","status":200,"path":"/api/v1/orders","lat_ms":1.38}` + "\n"
	kwkwk := "abababababababababababab_aaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"
	return lineA + lineB + kwkwk + lineA + lineB + kwkwk + lineA + lineB
}
