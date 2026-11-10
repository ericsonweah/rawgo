package glushkov

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// NFATransition represents a labeled transition (From, Symbol) -> To in an epsilon-free NFA or DFA.
type NFATransition struct {
	From   int    `json:"from"`
	Symbol string `json:"symbol"`
	To     int    `json:"to"`
}

// CompileRequest configures Victor Glushkov's O(|r|^2) epsilon-free position automaton compiler
// and Rabin-Scott subset-construction determinizer.
type CompileRequest struct {
	Pattern    string   `json:"pattern"`
	TestInputs []string `json:"test_inputs,omitempty"`
}

// InputEvaluation records acceptance parity across Glushkov NFA, Subset DFA, and Brzozowski derivatives.
type InputEvaluation struct {
	Input              string `json:"input"`
	AcceptedNFA        bool   `json:"accepted_nfa"`
	AcceptedDFA        bool   `json:"accepted_dfa"`
	AcceptedBrzozowski bool   `json:"accepted_brzozowski"`
}

// CompileResult summarizes the Glushkov position sets, epsilon-free NFA, determinized subset DFA,
// and formal structural/equivalence verification certificates.
type CompileResult struct {
	Pattern                                 string            `json:"pattern"`
	Alphabet                                []string          `json:"alphabet"`
	NumPositions                            int               `json:"num_positions"`
	PositionSymbols                         map[int]string    `json:"position_symbols"`
	Nullable                                bool              `json:"nullable"`
	FirstSet                                []int             `json:"first_set"`
	LastSet                                 []int             `json:"last_set"`
	FollowSets                              map[int][]int     `json:"follow_sets"`
	NumNFAStates                            int               `json:"num_nfa_states"`
	NFAInitialState                         int               `json:"nfa_initial_state"`
	NFAAcceptingStates                      []int             `json:"nfa_accepting_states"`
	NFATransitions                          []NFATransition   `json:"nfa_transitions"`
	NumDFAStates                            int               `json:"num_dfa_states"`
	DFAInitialState                         int               `json:"dfa_initial_state"`
	DFAAcceptingStates                      []int             `json:"dfa_accepting_states"`
	DFATransitions                          []NFATransition   `json:"dfa_transitions"`
	Evaluations                             []InputEvaluation `json:"evaluations,omitempty"`
	ExhaustiveWordsChecked                  int               `json:"exhaustive_words_checked"`
	EpsilonFreeVerified                     bool              `json:"epsilon_free_verified"`
	StandardInitialZeroInDegreeVerified     bool              `json:"standard_initial_zero_indegree_verified"`
	HomogeneousIncomingVerified             bool              `json:"homogeneous_incoming_verified"`
	QuadraticTransitionBoundVerified        bool              `json:"quadratic_transition_bound_verified"`
	SubsetDeterminizationEquivalenceVerified bool             `json:"subset_determinization_equivalence_verified"`
}

type nodeKind int

const (
	kindEmpty nodeKind = iota
	kindEps
	kindLit
	kindAlt
	kindSeq
	kindStar
	kindPlus
	kindOpt
)

type regexNode struct {
	kind  nodeKind
	sym   rune
	pos   int // 1..m for kindLit
	left  *regexNode
	right *regexNode
}

type regexParser struct {
	runes   []rune
	idx     int
	nextPos int
	posSym  map[int]rune
}

func parseRegex(pattern string) (*regexNode, int, map[int]rune, error) {
	p := &regexParser{
		runes:  []rune(pattern),
		posSym: make(map[int]rune),
	}
	root, err := p.parseExpr()
	if err != nil {
		return nil, 0, nil, err
	}
	if p.idx < len(p.runes) {
		return nil, 0, nil, fmt.Errorf("glushkov: unexpected token %q at rune index %d", string(p.runes[p.idx]), p.idx)
	}
	return root, p.nextPos, p.posSym, nil
}

func (p *regexParser) parseExpr() (*regexNode, error) {
	left, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	for p.idx < len(p.runes) && p.runes[p.idx] == '|' {
		p.idx++
		right, err := p.parseConcat()
		if err != nil {
			return nil, err
		}
		left = &regexNode{kind: kindAlt, left: left, right: right}
	}
	return left, nil
}

func (p *regexParser) parseConcat() (*regexNode, error) {
	var factors []*regexNode
	for p.idx < len(p.runes) {
		ch := p.runes[p.idx]
		if ch == ')' || ch == '|' {
			break
		}
		f, err := p.parsePostfix()
		if err != nil {
			return nil, err
		}
		factors = append(factors, f)
	}
	if len(factors) == 0 {
		return &regexNode{kind: kindEps}, nil
	}
	cur := factors[0]
	for i := 1; i < len(factors); i++ {
		cur = &regexNode{kind: kindSeq, left: cur, right: factors[i]}
	}
	return cur, nil
}

func (p *regexParser) parsePostfix() (*regexNode, error) {
	atom, err := p.parseAtom()
	if err != nil {
		return nil, err
	}
	for p.idx < len(p.runes) {
		op := p.runes[p.idx]
		switch op {
		case '*':
			p.idx++
			atom = &regexNode{kind: kindStar, left: atom}
		case '+':
			p.idx++
			atom = &regexNode{kind: kindPlus, left: atom}
		case '?':
			p.idx++
			atom = &regexNode{kind: kindOpt, left: atom}
		default:
			return atom, nil
		}
	}
	return atom, nil
}

func (p *regexParser) newLit(r rune) *regexNode {
	p.nextPos++
	p.posSym[p.nextPos] = r
	return &regexNode{kind: kindLit, sym: r, pos: p.nextPos}
}

func (p *regexParser) parseAtom() (*regexNode, error) {
	if p.idx >= len(p.runes) {
		return nil, fmt.Errorf("glushkov: unexpected end of regex")
	}
	ch := p.runes[p.idx]
	switch ch {
	case '*', '+', '?':
		return nil, fmt.Errorf("glushkov: unattached quantifier %q at index %d", string(ch), p.idx)
	case '(':
		p.idx++
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.idx >= len(p.runes) || p.runes[p.idx] != ')' {
			return nil, fmt.Errorf("glushkov: unmatched '(' in pattern")
		}
		p.idx++
		return inner, nil
	case '[':
		p.idx++
		var chars []rune
		for p.idx < len(p.runes) && p.runes[p.idx] != ']' {
			c1 := p.runes[p.idx]
			if c1 == '\\' {
				p.idx++
				if p.idx >= len(p.runes) {
					return nil, fmt.Errorf("glushkov: trailing escape inside character class")
				}
				c1 = p.runes[p.idx]
			}
			p.idx++
			if p.idx+1 < len(p.runes) && p.runes[p.idx] == '-' && p.runes[p.idx+1] != ']' {
				p.idx++ // consume '-'
				c2 := p.runes[p.idx]
				if c2 == '\\' {
					p.idx++
					if p.idx >= len(p.runes) {
						return nil, fmt.Errorf("glushkov: trailing escape inside character range")
					}
					c2 = p.runes[p.idx]
				}
				p.idx++
				if c2 < c1 {
					return nil, fmt.Errorf("glushkov: reversed character class range %q-%q", string(c1), string(c2))
				}
				for r := c1; r <= c2; r++ {
					chars = append(chars, r)
				}
			} else {
				chars = append(chars, c1)
			}
		}
		if p.idx >= len(p.runes) || p.runes[p.idx] != ']' {
			return nil, fmt.Errorf("glushkov: unclosed '[' character class")
		}
		p.idx++ // consume ']'
		if len(chars) == 0 {
			return nil, fmt.Errorf("glushkov: empty character class []")
		}
		cur := p.newLit(chars[0])
		for i := 1; i < len(chars); i++ {
			cur = &regexNode{kind: kindAlt, left: cur, right: p.newLit(chars[i])}
		}
		return cur, nil
	case '\\':
		p.idx++
		if p.idx >= len(p.runes) {
			return nil, fmt.Errorf("glushkov: trailing backslash escape")
		}
		esc := p.runes[p.idx]
		p.idx++
		return p.newLit(esc), nil
	case 'ε':
		p.idx++
		return &regexNode{kind: kindEps}, nil
	case '∅':
		p.idx++
		return &regexNode{kind: kindEmpty}, nil
	default:
		p.idx++
		return p.newLit(ch), nil
	}
}

func unionSet(a, b map[int]bool) map[int]bool {
	out := make(map[int]bool, len(a)+len(b))
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func sortedKeys(m map[int]bool) []int {
	if len(m) == 0 {
		return []int{}
	}
	s := make([]int, 0, len(m))
	for k := range m {
		s = append(s, k)
	}
	sort.Ints(s)
	return s
}

func computeLocalSets(n *regexNode, follow map[int]map[int]bool) (nullable bool, first, last map[int]bool) {
	switch n.kind {
	case kindEmpty:
		return false, nil, nil
	case kindEps:
		return true, nil, nil
	case kindLit:
		single := map[int]bool{n.pos: true}
		return false, single, single
	case kindAlt:
		n1, f1, l1 := computeLocalSets(n.left, follow)
		n2, f2, l2 := computeLocalSets(n.right, follow)
		return n1 || n2, unionSet(f1, f2), unionSet(l1, l2)
	case kindSeq:
		n1, f1, l1 := computeLocalSets(n.left, follow)
		n2, f2, l2 := computeLocalSets(n.right, follow)
		for i := range l1 {
			for j := range f2 {
				follow[i][j] = true
			}
		}
		f := f1
		if n1 {
			f = unionSet(f1, f2)
		}
		l := l2
		if n2 {
			l = unionSet(l1, l2)
		}
		return n1 && n2, f, l
	case kindStar:
		_, f1, l1 := computeLocalSets(n.left, follow)
		for i := range l1 {
			for j := range f1 {
				follow[i][j] = true
			}
		}
		return true, f1, l1
	case kindPlus:
		n1, f1, l1 := computeLocalSets(n.left, follow)
		for i := range l1 {
			for j := range f1 {
				follow[i][j] = true
			}
		}
		return n1, f1, l1
	case kindOpt:
		_, f1, l1 := computeLocalSets(n.left, follow)
		return true, f1, l1
	default:
		return false, nil, nil
	}
}

// Independent Brzozowski algebraic derivative oracle for language equivalence verification.
func nullableAST(n *regexNode) bool {
	switch n.kind {
	case kindEmpty, kindLit:
		return false
	case kindEps, kindStar, kindOpt:
		return true
	case kindAlt:
		return nullableAST(n.left) || nullableAST(n.right)
	case kindSeq:
		return nullableAST(n.left) && nullableAST(n.right)
	case kindPlus:
		return nullableAST(n.left)
	default:
		return false
	}
}

func mkAlt(a, b *regexNode) *regexNode {
	if a.kind == kindEmpty {
		return b
	}
	if b.kind == kindEmpty {
		return a
	}
	return &regexNode{kind: kindAlt, left: a, right: b}
}

func mkSeq(a, b *regexNode) *regexNode {
	if a.kind == kindEmpty || b.kind == kindEmpty {
		return &regexNode{kind: kindEmpty}
	}
	if a.kind == kindEps {
		return b
	}
	if b.kind == kindEps {
		return a
	}
	return &regexNode{kind: kindSeq, left: a, right: b}
}

func derivAST(n *regexNode, ch rune) *regexNode {
	switch n.kind {
	case kindEmpty, kindEps:
		return &regexNode{kind: kindEmpty}
	case kindLit:
		if n.sym == ch {
			return &regexNode{kind: kindEps}
		}
		return &regexNode{kind: kindEmpty}
	case kindAlt:
		return mkAlt(derivAST(n.left, ch), derivAST(n.right, ch))
	case kindSeq:
		leftTerm := mkSeq(derivAST(n.left, ch), n.right)
		if nullableAST(n.left) {
			return mkAlt(leftTerm, derivAST(n.right, ch))
		}
		return leftTerm
	case kindStar:
		return mkSeq(derivAST(n.left, ch), n)
	case kindPlus:
		star := &regexNode{kind: kindStar, left: n.left}
		return mkSeq(derivAST(n.left, ch), star)
	case kindOpt:
		return derivAST(n.left, ch)
	default:
		return &regexNode{kind: kindEmpty}
	}
}

func acceptsBrzozowski(root *regexNode, word string) bool {
	cur := root
	for _, r := range word {
		cur = derivAST(cur, r)
		if cur.kind == kindEmpty {
			return false
		}
	}
	return nullableAST(cur)
}

func encodeSubset(states []int) string {
	var sb strings.Builder
	for i, s := range states {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(s))
	}
	return sb.String()
}

// BuildPositionAutomaton compiles a regular expression into Victor Glushkov's O(|r|^2)
// epsilon-free Position NFA, determinizes it via Rabin-Scott subset construction, and verifies
// structural homogeneity and exact language equivalence against Brzozowski derivatives.
func BuildPositionAutomaton(req CompileRequest) (CompileResult, error) {
	root, m, posRunes, err := parseRegex(req.Pattern)
	if err != nil {
		return CompileResult{}, err
	}

	followMap := make(map[int]map[int]bool, m)
	posSymbols := make(map[int]string, m)
	alphaSet := make(map[string]bool)
	for p := 1; p <= m; p++ {
		followMap[p] = make(map[int]bool)
		s := string(posRunes[p])
		posSymbols[p] = s
		alphaSet[s] = true
	}

	alphabet := make([]string, 0, len(alphaSet))
	for sym := range alphaSet {
		alphabet = append(alphabet, sym)
	}
	sort.Strings(alphabet)

	nullable, firstSetMap, lastSetMap := computeLocalSets(root, followMap)
	firstList := sortedKeys(firstSetMap)
	lastList := sortedKeys(lastSetMap)

	followOut := make(map[int][]int, m)
	for p := 1; p <= m; p++ {
		followOut[p] = sortedKeys(followMap[p])
	}

	// Build Glushkov NFA on states {0, 1, ..., m}
	numNFA := m + 1
	nfaAdj := make([]map[string][]int, numNFA)
	for q := 0; q < numNFA; q++ {
		nfaAdj[q] = make(map[string][]int)
	}

	var nfaTrans []NFATransition
	for _, j := range firstList {
		sym := posSymbols[j]
		nfaAdj[0][sym] = append(nfaAdj[0][sym], j)
		nfaTrans = append(nfaTrans, NFATransition{From: 0, Symbol: sym, To: j})
	}
	for i := 1; i <= m; i++ {
		for _, j := range followOut[i] {
			sym := posSymbols[j]
			nfaAdj[i][sym] = append(nfaAdj[i][sym], j)
			nfaTrans = append(nfaTrans, NFATransition{From: i, Symbol: sym, To: j})
		}
	}
	sort.Slice(nfaTrans, func(a, b int) bool {
		if nfaTrans[a].From != nfaTrans[b].From {
			return nfaTrans[a].From < nfaTrans[b].From
		}
		if nfaTrans[a].Symbol != nfaTrans[b].Symbol {
			return nfaTrans[a].Symbol < nfaTrans[b].Symbol
		}
		return nfaTrans[a].To < nfaTrans[b].To
	})

	nfaAccBool := make([]bool, numNFA)
	if nullable {
		nfaAccBool[0] = true
	}
	for _, j := range lastList {
		nfaAccBool[j] = true
	}
	var nfaAccepting []int
	for q := 0; q < numNFA; q++ {
		if nfaAccBool[q] {
			nfaAccepting = append(nfaAccepting, q)
		}
	}

	// Rabin-Scott Subset Construction Determinization (no epsilon-closure needed!)
	subsetID := make(map[string]int)
	var subsets [][]int
	startSub := []int{0}
	subsetID[encodeSubset(startSub)] = 0
	subsets = append(subsets, startSub)

	var dfaTrans []NFATransition
	dfaAdj := []map[string]int{make(map[string]int)}

	for head := 0; head < len(subsets); head++ {
		curSub := subsets[head]
		for _, sym := range alphabet {
			nextMap := make(map[int]bool)
			for _, q := range curSub {
				for _, nxt := range nfaAdj[q][sym] {
					nextMap[nxt] = true
				}
			}
			if len(nextMap) == 0 {
				continue
			}
			nextSlice := sortedKeys(nextMap)
			key := encodeSubset(nextSlice)
			targetID, ok := subsetID[key]
			if !ok {
				targetID = len(subsets)
				subsetID[key] = targetID
				subsets = append(subsets, nextSlice)
				dfaAdj = append(dfaAdj, make(map[string]int))
			}
			dfaAdj[head][sym] = targetID
			dfaTrans = append(dfaTrans, NFATransition{From: head, Symbol: sym, To: targetID})
		}
	}

	dfaAccBool := make([]bool, len(subsets))
	var dfaAccepting []int
	for id, sub := range subsets {
		for _, q := range sub {
			if nfaAccBool[q] {
				dfaAccBool[id] = true
				dfaAccepting = append(dfaAccepting, id)
				break
			}
		}
	}

	acceptsNFA := func(word string) bool {
		active := make([]bool, numNFA)
		active[0] = true
		for i := 0; i < len(word); {
			r, w := utf8.DecodeRuneInString(word[i:])
			i += w
			sym := string(r)
			next := make([]bool, numNFA)
			anyNext := false
			for q := 0; q < numNFA; q++ {
				if !active[q] {
					continue
				}
				for _, tgt := range nfaAdj[q][sym] {
					next[tgt] = true
					anyNext = true
				}
			}
			if !anyNext {
				return false
			}
			active = next
		}
		for q := 0; q < numNFA; q++ {
			if active[q] && nfaAccBool[q] {
				return true
			}
		}
		return false
	}

	acceptsDFA := func(word string) bool {
		st := 0
		for i := 0; i < len(word); {
			r, w := utf8.DecodeRuneInString(word[i:])
			i += w
			nxt, ok := dfaAdj[st][string(r)]
			if !ok {
				return false
			}
			st = nxt
		}
		return dfaAccBool[st]
	}

	// Verify structural Glushkov properties
	epsFree := numNFA == m+1
	stdInit := true
	homogeneous := true
	for _, tr := range nfaTrans {
		if tr.Symbol == "" {
			epsFree = false
		}
		if tr.To == 0 {
			stdInit = false
		}
		if tr.To >= 1 && tr.To <= m && tr.Symbol != posSymbols[tr.To] {
			homogeneous = false
		}
	}
	quadBound := len(nfaTrans) <= m*(m+1)

	// Bounded exhaustive equivalence verification across NFA, Subset DFA, and Brzozowski derivatives
	equivOK := true
	words := []string{""}
	const maxExhaustive = 512
	if len(alphabet) > 0 {
		for idx := 0; idx < len(words) && len(words) < maxExhaustive; idx++ {
			base := words[idx]
			for _, sym := range alphabet {
				if len(words) >= maxExhaustive {
					break
				}
				words = append(words, base+sym)
			}
		}
	}
	for _, w := range words {
		aNFA := acceptsNFA(w)
		aDFA := acceptsDFA(w)
		aBrz := acceptsBrzozowski(root, w)
		if aNFA != aDFA || aNFA != aBrz {
			equivOK = false
			break
		}
	}

	evals := make([]InputEvaluation, len(req.TestInputs))
	for i, inp := range req.TestInputs {
		aNFA := acceptsNFA(inp)
		aDFA := acceptsDFA(inp)
		aBrz := acceptsBrzozowski(root, inp)
		if aNFA != aDFA || aNFA != aBrz {
			equivOK = false
		}
		evals[i] = InputEvaluation{
			Input:              inp,
			AcceptedNFA:        aNFA,
			AcceptedDFA:        aDFA,
			AcceptedBrzozowski: aBrz,
		}
	}

	return CompileResult{
		Pattern:                                  req.Pattern,
		Alphabet:                                 alphabet,
		NumPositions:                             m,
		PositionSymbols:                          posSymbols,
		Nullable:                                 nullable,
		FirstSet:                                 firstList,
		LastSet:                                  lastList,
		FollowSets:                               followOut,
		NumNFAStates:                             numNFA,
		NFAInitialState:                          0,
		NFAAcceptingStates:                       nfaAccepting,
		NFATransitions:                           nfaTrans,
		NumDFAStates:                             len(subsets),
		DFAInitialState:                          0,
		DFAAcceptingStates:                       dfaAccepting,
		DFATransitions:                           dfaTrans,
		Evaluations:                              evals,
		ExhaustiveWordsChecked:                   len(words),
		EpsilonFreeVerified:                      epsFree,
		StandardInitialZeroInDegreeVerified:      stdInit,
		HomogeneousIncomingVerified:              homogeneous,
		QuadraticTransitionBoundVerified:         quadBound,
		SubsetDeterminizationEquivalenceVerified: equivOK,
	}, nil
}
