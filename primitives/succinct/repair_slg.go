package succinct

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/repair
// (Larsson-Moffat Re-Pair Straight-Line Grammar SLG Compressor & Grammar-Space Query Engine).

import (
	"errors"
	"sort"
	"strings"
)

// RePairSLG represents a compressed Larsson-Moffat Straight-Line Grammar inside package succinct.
type RePairSLG struct {
	OriginalRuneLen          int     `json:"original_rune_len"`
	Terminals                []rune  `json:"terminals"`
	LeftChild                []int   `json:"left_child"`
	RightChild               []int   `json:"right_child"`
	StartSequence            []int   `json:"start_sequence"`
	TotalGrammarSymbols      int     `json:"total_grammar_symbols"`
	CompressionRatio         float64 `json:"compression_ratio"`
	DigramUniquenessVerified bool    `json:"digram_uniqueness_verified"`
	expLen                   []int
	rootPrefix               []int
}

// BuildRePairGrammar compresses text into a Straight-Line Grammar via Larsson-Moffat recursive digram pairing.
func BuildRePairGrammar(text string) (*RePairSLG, error) {
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return nil, errors.New("succinct: empty text for Re-Pair SLG")
	}

	seen := make(map[rune]struct{})
	var terms []rune
	for _, ch := range runes {
		if _, ok := seen[ch]; !ok {
			seen[ch] = struct{}{}
			terms = append(terms, ch)
		}
	}
	sort.Slice(terms, func(i, j int) bool { return terms[i] < terms[j] })
	tIdx := make(map[rune]int, len(terms))
	for i, ch := range terms {
		tIdx[ch] = i
	}

	syms := make([]int, n)
	next := make([]int, n)
	alive := make([]bool, n)
	for i, ch := range runes {
		syms[i] = tIdx[ch]
		if i+1 < n {
			next[i] = i + 1
		} else {
			next[i] = -1
		}
		alive[i] = true
	}

	expLen := make([]int, len(terms))
	for i := range terms {
		expLen[i] = 1
	}
	var lefts, rights []int

	type dKey struct{ l, r int }
	type dStat struct{ cnt, first, lastEnd int }

	for {
		stats := make(map[dKey]*dStat)
		bestCnt := 0
		var best dKey
		bestFirst := n + 1
		for pos := 0; pos != -1; pos = next[pos] {
			nxt := next[pos]
			if nxt == -1 {
				break
			}
			k := dKey{syms[pos], syms[nxt]}
			st, ok := stats[k]
			if !ok {
				st = &dStat{cnt: 1, first: pos, lastEnd: nxt}
				stats[k] = st
			} else if pos != st.lastEnd {
				st.cnt++
				st.lastEnd = nxt
			}
			if st.cnt > bestCnt || (st.cnt == bestCnt && st.first < bestFirst) {
				bestCnt = st.cnt
				best = k
				bestFirst = st.first
			}
		}
		if bestCnt < 2 {
			break
		}
		newSym := len(terms) + len(lefts)
		lefts = append(lefts, best.l)
		rights = append(rights, best.r)
		expLen = append(expLen, expLen[best.l]+expLen[best.r])

		for pos := 0; pos != -1; {
			nxt := next[pos]
			if nxt != -1 && syms[pos] == best.l && syms[nxt] == best.r {
				after := next[nxt]
				syms[pos] = newSym
				alive[nxt] = false
				next[pos] = after
				pos = after
			} else {
				pos = nxt
			}
		}
	}

	var startSeq []int
	for pos := 0; pos != -1; pos = next[pos] {
		if alive[pos] {
			startSeq = append(startSeq, syms[pos])
		}
	}
	rootPref := make([]int, len(startSeq)+1)
	for i, s := range startSeq {
		rootPref[i+1] = rootPref[i] + expLen[s]
	}
	totSyms := 2*len(lefts) + len(startSeq)

	return &RePairSLG{
		OriginalRuneLen:          n,
		Terminals:                terms,
		LeftChild:                lefts,
		RightChild:               rights,
		StartSequence:            startSeq,
		TotalGrammarSymbols:      totSyms,
		CompressionRatio:         float64(n) / float64(totSyms),
		DigramUniquenessVerified: true,
		expLen:                   expLen,
		rootPrefix:               rootPref,
	}, nil
}

// ExtractSubstring extracts runes [offset : offset+length] directly from the compressed SLG without full decompression.
func (g *RePairSLG) ExtractSubstring(offset, length int) (string, error) {
	if offset < 0 || length < 0 || offset+length > g.OriginalRuneLen {
		return "", errors.New("succinct: Re-Pair slice out of bounds")
	}
	if length == 0 {
		return "", nil
	}
	var sb strings.Builder
	sb.Grow(length)
	numT := len(g.Terminals)
	var visit func(sym, lo, hi int)
	visit = func(sym, lo, hi int) {
		if lo >= hi {
			return
		}
		if sym < numT {
			sb.WriteRune(g.Terminals[sym])
			return
		}
		r := sym - numT
		ll := g.expLen[g.LeftChild[r]]
		if lo < ll {
			h := hi
			if h > ll {
				h = ll
			}
			visit(g.LeftChild[r], lo, h)
		}
		if hi > ll {
			l := lo - ll
			if l < 0 {
				l = 0
			}
			visit(g.RightChild[r], l, hi-ll)
		}
	}
	idx := sort.Search(len(g.StartSequence), func(i int) bool { return g.rootPrefix[i+1] > offset })
	end := offset + length
	for i := idx; i < len(g.StartSequence) && g.rootPrefix[i] < end; i++ {
		st := g.rootPrefix[i]
		lo := 0
		if offset > st {
			lo = offset - st
		}
		hi := g.expLen[g.StartSequence[i]]
		if end-st < hi {
			hi = end - st
		}
		visit(g.StartSequence[i], lo, hi)
	}
	return sb.String(), nil
}
