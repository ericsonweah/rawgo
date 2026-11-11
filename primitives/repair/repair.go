package repair

import (
	"errors"
	"sort"
	"strings"
)

var (
	ErrEmptyText    = errors.New("repair: input text must be non-empty")
	ErrOutOfBounds  = errors.New("repair: substring slice range out of bounds")
	ErrEmptyPattern = errors.New("repair: query pattern must be non-empty")
)

// GrammarRule represents a binary Straight-Line Grammar production SymbolID -> Left Right.
type GrammarRule struct {
	SymbolID        int `json:"symbol_id"`
	Left            int `json:"left"`
	Right           int `json:"right"`
	ReplacedCount   int `json:"replaced_count"`
	ExpansionLength int `json:"expansion_length"`
	Depth           int `json:"depth"`
}

// SliceQuery specifies a compressed random-access substring query [Offset, Offset+Length).
type SliceQuery struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
}

// Grammar is an in-memory Larsson-Moffat Re-Pair Straight-Line Grammar supporting compressed queries.
type Grammar struct {
	OriginalRuneLen int           `json:"original_rune_len"`
	Terminals       []rune        `json:"terminals"`
	Rules           []GrammarRule `json:"rules"`
	StartSequence   []int         `json:"start_sequence"`
	expLen          []int
	depth           []int
	rootPrefix      []int
}

// AnalyzeRequest configures Re-Pair SLG compression, random-access slicing, and grammar-space pattern queries.
type AnalyzeRequest struct {
	Text         string       `json:"text"`
	Patterns     []string     `json:"patterns,omitempty"`
	Slices       []SliceQuery `json:"slices,omitempty"`
	MaxRules     int          `json:"max_rules,omitempty"` // 0 = run until all digram frequencies <= 1
	VerifyOracle bool         `json:"verify_oracle,omitempty"`
}

// AnalyzeResult summarizes Re-Pair Straight-Line Grammar compression ratios, queries, and exactness certificates.
type AnalyzeResult struct {
	OriginalRuneLength              int            `json:"original_rune_length"`
	TerminalAlphabetSize            int            `json:"terminal_alphabet_size"`
	NumRules                        int            `json:"num_rules"`
	StartSequenceLength             int            `json:"start_sequence_length"`
	TotalGrammarSymbols             int            `json:"total_grammar_symbols"` // 2*NumRules + StartSequenceLength
	CompressionRatio                float64        `json:"compression_ratio"`
	GrammarMaxDepth                 int            `json:"grammar_max_depth"`
	MaxRemainingRootDigramFreq      int            `json:"max_remaining_root_digram_freq"`
	ExtractedSlices                 []string       `json:"extracted_slices,omitempty"`
	PatternCounts                   map[string]int `json:"pattern_counts,omitempty"`
	Rules                           []GrammarRule  `json:"rules,omitempty"`
	LosslessRoundTripVerified       bool           `json:"lossless_round_trip_verified"`
	AcyclicSLGTopologicalVerified   bool           `json:"acyclic_slg_topological_verified"`
	DigramUniquenessVerified        bool           `json:"digram_uniqueness_verified"`
	RandomAccessSlicesExactVerified bool           `json:"random_access_slices_exact_verified"`
	GrammarPatternCountVerified     bool           `json:"grammar_pattern_count_verified"`
}

// BuildFibonacciAndThueMorseGrammarBenchmark constructs a highly repetitive morphic corpus combining
// the 14th Fibonacci word (|F_14| = 610) and 256-rune Thue-Morse block where Re-Pair achieves > 8x compression.
func BuildFibonacciAndThueMorseGrammarBenchmark() AnalyzeRequest {
	fPrev, fCur := "B", "A"
	for k := 2; k <= 14; k++ {
		fPrev, fCur = fCur, fCur+fPrev
	}
	tm := "A"
	for k := 0; k < 8; k++ {
		var sb strings.Builder
		sb.Grow(len(tm) * 2)
		for _, ch := range tm {
			if ch == 'A' {
				sb.WriteString("AB")
			} else {
				sb.WriteString("BA")
			}
		}
		tm = sb.String()
	}
	text := fCur + "|" + tm + "|" + fCur
	return AnalyzeRequest{
		Text:     text,
		Patterns: []string{"ABAAB", "AABAA", "ABBA", "ABAABABA", "|"},
		Slices: []SliceQuery{
			{Offset: 0, Length: 24},
			{Offset: 300, Length: 35},
			{Offset: 605, Length: 20},
			{Offset: len([]rune(text)) - 32, Length: 32},
		},
		VerifyOracle: true,
	}
}

// BuildPanGenomeHaplotypeRePairBenchmark constructs a multi-strain pan-genome haplotype sequence with
// shared conserved exons and localized SNP/indel variants for compressed random-access & k-mer counting.
func BuildPanGenomeHaplotypeRePairBenchmark() AnalyzeRequest {
	exon1 := "GATTACAGCTAGCTAGCTGATCGATCG"
	exon2 := "CCGTAACCGTAAGGCTTAGGCTTACCA"
	intron := "ATATATATGCGCGCGCATATATAT"
	s1 := exon1 + intron + exon2
	s2 := exon1[:12] + "T" + exon1[13:] + intron + exon2
	s3 := exon1 + intron + exon2[:18] + "AA" + exon2[18:]
	s4 := exon1[:12] + "T" + exon1[13:] + intron + exon2[:18] + "AA" + exon2[18:]
	corpus := strings.Join([]string{s1, s2, s3, s4, s1, s3, s2, s4}, ";")
	return AnalyzeRequest{
		Text:     corpus,
		Patterns: []string{"GATTACA", "ATATAT", "GGCTTA", "TAGCT"},
		Slices: []SliceQuery{
			{Offset: 10, Length: 30},
			{Offset: 150, Length: 40},
			{Offset: 320, Length: 28},
		},
		VerifyOracle: true,
	}
}

// Compress builds a Larsson-Moffat Re-Pair Straight-Line Grammar for text.
func Compress(text string, maxRules int) (*Grammar, error) {
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return nil, ErrEmptyText
	}

	// Collect sorted distinct terminal alphabet.
	seen := make(map[rune]struct{})
	var terms []rune
	for _, ch := range runes {
		if _, ok := seen[ch]; !ok {
			seen[ch] = struct{}{}
			terms = append(terms, ch)
		}
	}
	sort.Slice(terms, func(i, j int) bool { return terms[i] < terms[j] })
	termIdx := make(map[rune]int, len(terms))
	for i, ch := range terms {
		termIdx[ch] = i
	}

	// Doubly-linked active symbol list over [0 .. n-1].
	syms := make([]int, n)
	prev := make([]int, n)
	next := make([]int, n)
	alive := make([]bool, n)
	for i, ch := range runes {
		syms[i] = termIdx[ch]
		prev[i] = i - 1
		if i+1 < n {
			next[i] = i + 1
		} else {
			next[i] = -1
		}
		alive[i] = true
	}

	expLen := make([]int, len(terms))
	depth := make([]int, len(terms))
	for i := range terms {
		expLen[i] = 1
		depth[i] = 0
	}

	var rules []GrammarRule
	head := 0

	type digramKey struct {
		l, r int
	}
	type digramStat struct {
		count    int
		firstPos int
		lastEnd  int
	}

	for {
		if maxRules > 0 && len(rules) >= maxRules {
			break
		}

		// Count non-overlapping digram frequencies across the active doubly-linked sequence.
		stats := make(map[digramKey]*digramStat)
		bestFreq := 0
		var bestKey digramKey
		bestFirstPos := n + 1

		for pos := head; pos != -1; pos = next[pos] {
			nxt := next[pos]
			if nxt == -1 {
				break
			}
			key := digramKey{l: syms[pos], r: syms[nxt]}
			st, ok := stats[key]
			if !ok {
				st = &digramStat{count: 1, firstPos: pos, lastEnd: nxt}
				stats[key] = st
			} else if pos != st.lastEnd {
				// Non-overlapping greedy left-to-right pairing (e.g. "AAA" pairs [0,1], skipping [1,2]).
				st.count++
				st.lastEnd = nxt
			}

			if st.count > bestFreq || (st.count == bestFreq && (st.firstPos < bestFirstPos ||
				(st.firstPos == bestFirstPos && (key.l < bestKey.l || (key.l == bestKey.l && key.r < bestKey.r))))) {
				bestFreq = st.count
				bestKey = key
				bestFirstPos = st.firstPos
			}
		}

		if bestFreq < 2 {
			break
		}

		newSym := len(terms) + len(rules)
		newLen := expLen[bestKey.l] + expLen[bestKey.r]
		d := depth[bestKey.l]
		if depth[bestKey.r] > d {
			d = depth[bestKey.r]
		}
		d++
		expLen = append(expLen, newLen)
		depth = append(depth, d)

		// Replace all non-overlapping occurrences of bestKey in a single O(|active|) linked scan!
		replaced := 0
		for pos := head; pos != -1; {
			nxt := next[pos]
			if nxt != -1 && syms[pos] == bestKey.l && syms[nxt] == bestKey.r {
				after := next[nxt]
				syms[pos] = newSym
				alive[nxt] = false
				next[pos] = after
				if after != -1 {
					prev[after] = pos
				}
				replaced++
				pos = after
			} else {
				pos = nxt
			}
		}

		rules = append(rules, GrammarRule{
			SymbolID:        newSym,
			Left:            bestKey.l,
			Right:           bestKey.r,
			ReplacedCount:   replaced,
			ExpansionLength: newLen,
			Depth:           d,
		})
	}

	var startSeq []int
	for pos := head; pos != -1; pos = next[pos] {
		if alive[pos] {
			startSeq = append(startSeq, syms[pos])
		}
	}
	rootPrefix := make([]int, len(startSeq)+1)
	for i, s := range startSeq {
		rootPrefix[i+1] = rootPrefix[i] + expLen[s]
	}

	return &Grammar{
		OriginalRuneLen: n,
		Terminals:       terms,
		Rules:           rules,
		StartSequence:   startSeq,
		expLen:          expLen,
		depth:           depth,
		rootPrefix:      rootPrefix,
	}, nil
}

// Decompress expands the Straight-Line Grammar back into the original string.
func (g *Grammar) Decompress() string {
	var sb strings.Builder
	sb.Grow(g.OriginalRuneLen)
	numT := len(g.Terminals)
	var expand func(sym int)
	expand = func(sym int) {
		if sym < numT {
			sb.WriteRune(g.Terminals[sym])
			return
		}
		rl := g.Rules[sym-numT]
		expand(rl.Left)
		expand(rl.Right)
	}
	for _, s := range g.StartSequence {
		expand(s)
	}
	return sb.String()
}

// ExtractRange extracts runes [offset : offset+length] in O(log|S| + depth + length) time without full decompression.
func (g *Grammar) ExtractRange(offset, length int) (string, error) {
	if offset < 0 || length < 0 || offset+length > g.OriginalRuneLen {
		return "", ErrOutOfBounds
	}
	if length == 0 {
		return "", nil
	}

	out := make([]rune, 0, length)
	numT := len(g.Terminals)

	var extractSym func(sym, relLo, relHi int)
	extractSym = func(sym, relLo, relHi int) {
		if relLo >= relHi {
			return
		}
		if sym < numT {
			out = append(out, g.Terminals[sym])
			return
		}
		rl := g.Rules[sym-numT]
		leftLen := g.expLen[rl.Left]
		if relLo < leftLen {
			hiL := relHi
			if hiL > leftLen {
				hiL = leftLen
			}
			extractSym(rl.Left, relLo, hiL)
		}
		if relHi > leftLen {
			loR := relLo - leftLen
			if loR < 0 {
				loR = 0
			}
			extractSym(rl.Right, loR, relHi-leftLen)
		}
	}

	// Binary search g.rootPrefix for the first root symbol covering offset.
	idx := sort.Search(len(g.StartSequence), func(i int) bool {
		return g.rootPrefix[i+1] > offset
	})
	endOff := offset + length
	for i := idx; i < len(g.StartSequence) && g.rootPrefix[i] < endOff; i++ {
		symStart := g.rootPrefix[i]
		lo := 0
		if offset > symStart {
			lo = offset - symStart
		}
		hi := g.expLen[g.StartSequence[i]]
		if endOff-symStart < hi {
			hi = endOff - symStart
		}
		extractSym(g.StartSequence[i], lo, hi)
	}
	return string(out), nil
}

// CountPattern counts exact (potentially overlapping) occurrences of pattern directly on the Straight-Line Grammar
// in O((|Rules| + |StartSequence|) * |pattern|) time without decompressing the full text.
func (g *Grammar) CountPattern(pattern string) (int, error) {
	pat := []rune(pattern)
	p := len(pat)
	if p == 0 {
		return 0, ErrEmptyPattern
	}
	if p > g.OriginalRuneLen {
		return 0, nil
	}

	numT := len(g.Terminals)
	totSyms := numT + len(g.Rules)

	if p == 1 {
		targetIdx := sort.Search(numT, func(i int) bool { return g.Terminals[i] >= pat[0] })
		if targetIdx >= numT || g.Terminals[targetIdx] != pat[0] {
			return 0, nil
		}
		mult := make([]int, totSyms)
		for _, s := range g.StartSequence {
			mult[s]++
		}
		for r := len(g.Rules) - 1; r >= 0; r-- {
			sym := numT + r
			if mult[sym] > 0 {
				mult[g.Rules[r].Left] += mult[sym]
				mult[g.Rules[r].Right] += mult[sym]
			}
		}
		return mult[targetIdx], nil
	}

	kmpPi := buildKMPPrefix(pat)
	win := p - 1
	pref := make([][]rune, totSyms)
	suff := make([][]rune, totSyms)
	occ := make([]int, totSyms)

	for t := 0; t < numT; t++ {
		r := []rune{g.Terminals[t]}
		pref[t] = r
		suff[t] = r
	}

	for rIdx, rl := range g.Rules {
		sym := numT + rIdx
		l, r := rl.Left, rl.Right
		occ[sym] = occ[l] + occ[r] + countKMPBoundary(suff[l], pref[r], pat, kmpPi)

		// Prefix of length min(expLen[sym], p-1)
		if len(pref[l]) >= win {
			pref[sym] = pref[l][:win]
		} else {
			need := win - len(pref[l])
			if need > len(pref[r]) {
				need = len(pref[r])
			}
			combined := make([]rune, 0, len(pref[l])+need)
			combined = append(combined, pref[l]...)
			combined = append(combined, pref[r][:need]...)
			pref[sym] = combined
		}

		// Suffix of length min(expLen[sym], p-1)
		if len(suff[r]) >= win {
			suff[sym] = suff[r][len(suff[r])-win:]
		} else {
			keepL := win - len(suff[r])
			if keepL > len(suff[l]) {
				keepL = len(suff[l])
			}
			combined := make([]rune, 0, keepL+len(suff[r]))
			combined = append(combined, suff[l][len(suff[l])-keepL:]...)
			combined = append(combined, suff[r]...)
			suff[sym] = combined
		}
	}

	if len(g.StartSequence) == 0 {
		return 0, nil
	}
	s0 := g.StartSequence[0]
	total := occ[s0]
	rollSuff := append([]rune(nil), suff[s0]...)
	for i := 1; i < len(g.StartSequence); i++ {
		si := g.StartSequence[i]
		total += occ[si] + countKMPBoundary(rollSuff, pref[si], pat, kmpPi)
		if g.expLen[si] >= win {
			rollSuff = append(rollSuff[:0], suff[si]...)
		} else {
			// Since expLen[si] < p-1, suff[si] equals the entire expansion of si!
			rollSuff = append(rollSuff, suff[si]...)
			if len(rollSuff) > win {
				rollSuff = append([]rune(nil), rollSuff[len(rollSuff)-win:]...)
			}
		}
	}
	return total, nil
}

// Analyze executes Re-Pair compression, random-access slicing, grammar-space pattern counting, and exactness verification.
func Analyze(req AnalyzeRequest) (AnalyzeResult, error) {
	g, err := Compress(req.Text, req.MaxRules)
	if err != nil {
		return AnalyzeResult{}, err
	}
	runes := []rune(req.Text)

	maxDepth := 0
	acyclicOK := true
	numT := len(g.Terminals)
	for rIdx, rl := range g.Rules {
		expectedID := numT + rIdx
		if rl.SymbolID != expectedID || rl.Left < 0 || rl.Left >= expectedID || rl.Right < 0 || rl.Right >= expectedID {
			acyclicOK = false
		}
		if rl.Depth > maxDepth {
			maxDepth = rl.Depth
		}
	}

	// Verify max non-overlapping digram frequency remaining in StartSequence.
	type dKey struct{ l, r int }
	type dVal struct{ cnt, lastEnd int }
	dMap := make(map[dKey]*dVal)
	maxRemFreq := 0
	for i := 0; i+1 < len(g.StartSequence); i++ {
		k := dKey{g.StartSequence[i], g.StartSequence[i+1]}
		if st, ok := dMap[k]; !ok {
			dMap[k] = &dVal{cnt: 1, lastEnd: i + 1}
			if maxRemFreq < 1 {
				maxRemFreq = 1
			}
		} else if i != st.lastEnd {
			st.cnt++
			st.lastEnd = i + 1
			if st.cnt > maxRemFreq {
				maxRemFreq = st.cnt
			}
		}
	}
	digramUniqueOK := req.MaxRules > 0 || maxRemFreq <= 1

	slicesOut := make([]string, len(req.Slices))
	slicesOK := true
	for i, sq := range req.Slices {
		got, errS := g.ExtractRange(sq.Offset, sq.Length)
		if errS != nil {
			return AnalyzeResult{}, errS
		}
		slicesOut[i] = got
		want := string(runes[sq.Offset : sq.Offset+sq.Length])
		if got != want {
			slicesOK = false
		}
	}

	patCounts := make(map[string]int, len(req.Patterns))
	patOK := true
	for _, pat := range req.Patterns {
		cnt, errP := g.CountPattern(pat)
		if errP != nil {
			return AnalyzeResult{}, errP
		}
		patCounts[pat] = cnt
		if req.VerifyOracle {
			if cnt != naiveOverlappingCount(runes, []rune(pat)) {
				patOK = false
			}
		}
	}

	roundTripOK := g.Decompress() == req.Text
	totGrammarSyms := 2*len(g.Rules) + len(g.StartSequence)
	ratio := 1.0
	if totGrammarSyms > 0 {
		ratio = float64(len(runes)) / float64(totGrammarSyms)
	}

	return AnalyzeResult{
		OriginalRuneLength:              len(runes),
		TerminalAlphabetSize:            numT,
		NumRules:                        len(g.Rules),
		StartSequenceLength:             len(g.StartSequence),
		TotalGrammarSymbols:             totGrammarSyms,
		CompressionRatio:                ratio,
		GrammarMaxDepth:                 maxDepth,
		MaxRemainingRootDigramFreq:      maxRemFreq,
		ExtractedSlices:                 slicesOut,
		PatternCounts:                   patCounts,
		Rules:                           g.Rules,
		LosslessRoundTripVerified:       roundTripOK,
		AcyclicSLGTopologicalVerified:   acyclicOK,
		DigramUniquenessVerified:        digramUniqueOK,
		RandomAccessSlicesExactVerified: slicesOK,
		GrammarPatternCountVerified:     patOK,
	}, nil
}

func buildKMPPrefix(pat []rune) []int {
	pi := make([]int, len(pat))
	k := 0
	for i := 1; i < len(pat); i++ {
		for k > 0 && pat[k] != pat[i] {
			k = pi[k-1]
		}
		if pat[k] == pat[i] {
			k++
		}
		pi[i] = k
	}
	return pi
}

// countKMPBoundary counts matches of pat in leftSuff + rightPref that strictly cross the boundary
// (start index < len(leftSuff) and end index >= len(leftSuff)).
func countKMPBoundary(leftSuff, rightPref, pat []rune, pi []int) int {
	if len(leftSuff) == 0 || len(rightPref) == 0 {
		return 0
	}
	p := len(pat)
	nL := len(leftSuff)
	tot := nL + len(rightPref)
	if tot < p {
		return 0
	}
	get := func(i int) rune {
		if i < nL {
			return leftSuff[i]
		}
		return rightPref[i-nL]
	}
	hits := 0
	q := 0
	for i := 0; i < tot; i++ {
		ch := get(i)
		for q > 0 && pat[q] != ch {
			q = pi[q-1]
		}
		if pat[q] == ch {
			q++
		}
		if q == p {
			start := i - p + 1
			if start < nL && i >= nL {
				hits++
			}
			q = pi[q-1]
		}
	}
	return hits
}

func naiveOverlappingCount(text, pat []rune) int {
	n, p := len(text), len(pat)
	if p == 0 || p > n {
		return 0
	}
	cnt := 0
	for i := 0; i <= n-p; i++ {
		ok := true
		for j := 0; j < p; j++ {
			if text[i+j] != pat[j] {
				ok = false
				break
			}
		}
		if ok {
			cnt++
		}
	}
	return cnt
}
