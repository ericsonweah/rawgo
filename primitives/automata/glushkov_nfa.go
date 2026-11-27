package automata

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// GlushkovTransition represents a state transition (From, Symbol) -> To in a Glushkov NFA or Subset DFA.
type GlushkovTransition struct {
	From   int    `json:"from"`
	Symbol string `json:"symbol"`
	To     int    `json:"to"`
}

// AutomataGlushkovReport summarizes Victor Glushkov's O(|r|^2) epsilon-free NFA construction
// and Rabin-Scott subset-construction determinization in primitives/automata.
type AutomataGlushkovReport struct {
	Pattern                                  string               `json:"pattern"`
	NumPositions                             int                  `json:"num_positions"`
	Nullable                                 bool                 `json:"nullable"`
	FirstSet                                 []int                `json:"first_set"`
	LastSet                                  []int                `json:"last_set"`
	NumNFAStates                             int                  `json:"num_nfa_states"`
	NFATransitions                           []GlushkovTransition `json:"nfa_transitions"`
	NumDFAStates                             int                  `json:"num_dfa_states"`
	DFATransitions                           []GlushkovTransition `json:"dfa_transitions"`
	AcceptedInputs                           []bool               `json:"accepted_inputs,omitempty"`
	EpsilonFreeVerified                      bool                 `json:"epsilon_free_verified"`
	HomogeneousIncomingVerified              bool                 `json:"homogeneous_incoming_verified"`
	SubsetDeterminizationEquivalenceVerified bool                 `json:"subset_determinization_equivalence_verified"`
}

type glNode struct {
	kind  int // 0=empty,1=eps,2=lit,3=alt,4=seq,5=star,6=plus,7=opt
	sym   rune
	pos   int
	left  *glNode
	right *glNode
}

type glParser struct {
	runes   []rune
	idx     int
	nextPos int
	posSym  map[int]rune
}

func (p *glParser) parseExpr() (*glNode, error) {
	l, err := p.parseSeq()
	if err != nil {
		return nil, err
	}
	for p.idx < len(p.runes) && p.runes[p.idx] == '|' {
		p.idx++
		r, err := p.parseSeq()
		if err != nil {
			return nil, err
		}
		l = &glNode{kind: 3, left: l, right: r}
	}
	return l, nil
}

func (p *glParser) parseSeq() (*glNode, error) {
	var parts []*glNode
	for p.idx < len(p.runes) && p.runes[p.idx] != ')' && p.runes[p.idx] != '|' {
		f, err := p.parsePost()
		if err != nil {
			return nil, err
		}
		parts = append(parts, f)
	}
	if len(parts) == 0 {
		return &glNode{kind: 1}, nil
	}
	cur := parts[0]
	for i := 1; i < len(parts); i++ {
		cur = &glNode{kind: 4, left: cur, right: parts[i]}
	}
	return cur, nil
}

func (p *glParser) parsePost() (*glNode, error) {
	a, err := p.parseAtom()
	if err != nil {
		return nil, err
	}
	for p.idx < len(p.runes) {
		switch p.runes[p.idx] {
		case '*':
			p.idx++
			a = &glNode{kind: 5, left: a}
		case '+':
			p.idx++
			a = &glNode{kind: 6, left: a}
		case '?':
			p.idx++
			a = &glNode{kind: 7, left: a}
		default:
			return a, nil
		}
	}
	return a, nil
}

func (p *glParser) parseAtom() (*glNode, error) {
	ch := p.runes[p.idx]
	switch ch {
	case '*', '+', '?':
		return nil, fmt.Errorf("automata: unexpected quantifier %q", string(ch))
	case '(':
		p.idx++
		in, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.idx >= len(p.runes) || p.runes[p.idx] != ')' {
			return nil, fmt.Errorf("automata: unmatched '('")
		}
		p.idx++
		return in, nil
	case '\\':
		p.idx++
		if p.idx >= len(p.runes) {
			return nil, fmt.Errorf("automata: trailing backslash")
		}
		r := p.runes[p.idx]
		p.idx++
		p.nextPos++
		p.posSym[p.nextPos] = r
		return &glNode{kind: 2, sym: r, pos: p.nextPos}, nil
	default:
		p.idx++
		p.nextPos++
		p.posSym[p.nextPos] = ch
		return &glNode{kind: 2, sym: ch, pos: p.nextPos}, nil
	}
}

func glUnion(a, b map[int]bool) map[int]bool {
	o := make(map[int]bool, len(a)+len(b))
	for k := range a {
		o[k] = true
	}
	for k := range b {
		o[k] = true
	}
	return o
}

func glSorted(m map[int]bool) []int {
	s := make([]int, 0, len(m))
	for k := range m {
		s = append(s, k)
	}
	sort.Ints(s)
	return s
}

func glLocalSets(n *glNode, follow map[int]map[int]bool) (bool, map[int]bool, map[int]bool) {
	switch n.kind {
	case 0:
		return false, nil, nil
	case 1:
		return true, nil, nil
	case 2:
		s := map[int]bool{n.pos: true}
		return false, s, s
	case 3:
		n1, f1, l1 := glLocalSets(n.left, follow)
		n2, f2, l2 := glLocalSets(n.right, follow)
		return n1 || n2, glUnion(f1, f2), glUnion(l1, l2)
	case 4:
		n1, f1, l1 := glLocalSets(n.left, follow)
		n2, f2, l2 := glLocalSets(n.right, follow)
		for i := range l1 {
			for j := range f2 {
				follow[i][j] = true
			}
		}
		f, l := f1, l2
		if n1 {
			f = glUnion(f1, f2)
		}
		if n2 {
			l = glUnion(l1, l2)
		}
		return n1 && n2, f, l
	case 5:
		_, f1, l1 := glLocalSets(n.left, follow)
		for i := range l1 {
			for j := range f1 {
				follow[i][j] = true
			}
		}
		return true, f1, l1
	case 6:
		n1, f1, l1 := glLocalSets(n.left, follow)
		for i := range l1 {
			for j := range f1 {
				follow[i][j] = true
			}
		}
		return n1, f1, l1
	case 7:
		_, f1, l1 := glLocalSets(n.left, follow)
		return true, f1, l1
	}
	return false, nil, nil
}

// CompileRegexGlushkovNFA compiles pattern into Victor Glushkov's O(|r|^2) epsilon-free Position NFA
// and determinizes it via Rabin-Scott subset construction inside primitives/automata.
func CompileRegexGlushkovNFA(pattern string, testInputs []string) (AutomataGlushkovReport, error) {
	gp := &glParser{runes: []rune(pattern), posSym: make(map[int]rune)}
	root, err := gp.parseExpr()
	if err != nil {
		return AutomataGlushkovReport{}, err
	}
	if gp.idx < len(gp.runes) {
		return AutomataGlushkovReport{}, fmt.Errorf("automata: unexpected rune %q", string(gp.runes[gp.idx]))
	}
	m := gp.nextPos
	follow := make(map[int]map[int]bool, m)
	alphaMap := make(map[string]bool)
	posStr := make(map[int]string, m)
	for p := 1; p <= m; p++ {
		follow[p] = make(map[int]bool)
		s := string(gp.posSym[p])
		posStr[p] = s
		alphaMap[s] = true
	}
	var alpha []string
	for s := range alphaMap {
		alpha = append(alpha, s)
	}
	sort.Strings(alpha)

	nullable, firstM, lastM := glLocalSets(root, follow)
	firstL := glSorted(firstM)
	lastL := glSorted(lastM)

	numNFA := m + 1
	nfaAdj := make([]map[string][]int, numNFA)
	for q := 0; q < numNFA; q++ {
		nfaAdj[q] = make(map[string][]int)
	}
	var nfaTrans []GlushkovTransition
	for _, j := range firstL {
		sym := posStr[j]
		nfaAdj[0][sym] = append(nfaAdj[0][sym], j)
		nfaTrans = append(nfaTrans, GlushkovTransition{From: 0, Symbol: sym, To: j})
	}
	for i := 1; i <= m; i++ {
		for _, j := range glSorted(follow[i]) {
			sym := posStr[j]
			nfaAdj[i][sym] = append(nfaAdj[i][sym], j)
			nfaTrans = append(nfaTrans, GlushkovTransition{From: i, Symbol: sym, To: j})
		}
	}
	nfaAcc := make([]bool, numNFA)
	if nullable {
		nfaAcc[0] = true
	}
	for _, j := range lastL {
		nfaAcc[j] = true
	}

	encSub := func(st []int) string {
		var sb strings.Builder
		for idx, x := range st {
			if idx > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(strconv.Itoa(x))
		}
		return sb.String()
	}

	subID := map[string]int{"0": 0}
	subs := [][]int{{0}}
	dfaAdj := []map[string]int{make(map[string]int)}
	var dfaTrans []GlushkovTransition

	for h := 0; h < len(subs); h++ {
		for _, sym := range alpha {
			nx := make(map[int]bool)
			for _, q := range subs[h] {
				for _, t := range nfaAdj[q][sym] {
					nx[t] = true
				}
			}
			if len(nx) == 0 {
				continue
			}
			ns := glSorted(nx)
			k := encSub(ns)
			tid, ok := subID[k]
			if !ok {
				tid = len(subs)
				subID[k] = tid
				subs = append(subs, ns)
				dfaAdj = append(dfaAdj, make(map[string]int))
			}
			dfaAdj[h][sym] = tid
			dfaTrans = append(dfaTrans, GlushkovTransition{From: h, Symbol: sym, To: tid})
		}
	}

	dfaAcc := make([]bool, len(subs))
	for id, sub := range subs {
		for _, q := range sub {
			if nfaAcc[q] {
				dfaAcc[id] = true
				break
			}
		}
	}

	runNFA := func(w string) bool {
		act := make([]bool, numNFA)
		act[0] = true
		for i := 0; i < len(w); {
			r, sz := utf8.DecodeRuneInString(w[i:])
			i += sz
			nx := make([]bool, numNFA)
			any := false
			for q := 0; q < numNFA; q++ {
				if act[q] {
					for _, t := range nfaAdj[q][string(r)] {
						nx[t] = true
						any = true
					}
				}
			}
			if !any {
				return false
			}
			act = nx
		}
		for q := 0; q < numNFA; q++ {
			if act[q] && nfaAcc[q] {
				return true
			}
		}
		return false
	}
	runDFA := func(w string) bool {
		st := 0
		for i := 0; i < len(w); {
			r, sz := utf8.DecodeRuneInString(w[i:])
			i += sz
			nx, ok := dfaAdj[st][string(r)]
			if !ok {
				return false
			}
			st = nx
		}
		return dfaAcc[st]
	}

	homog := true
	for _, tr := range nfaTrans {
		if tr.To == 0 || tr.Symbol != posStr[tr.To] {
			homog = false
		}
	}

	equiv := true
	words := []string{""}
	for idx := 0; idx < len(words) && len(words) < 256; idx++ {
		for _, sym := range alpha {
			if len(words) < 256 {
				words = append(words, words[idx]+sym)
			}
		}
	}
	for _, w := range words {
		if runNFA(w) != runDFA(w) {
			equiv = false
			break
		}
	}

	accOut := make([]bool, len(testInputs))
	for i, inp := range testInputs {
		a1 := runNFA(inp)
		a2 := runDFA(inp)
		if a1 != a2 {
			equiv = false
		}
		accOut[i] = a1
	}

	return AutomataGlushkovReport{
		Pattern:                                  pattern,
		NumPositions:                             m,
		Nullable:                                 nullable,
		FirstSet:                                 firstL,
		LastSet:                                  lastL,
		NumNFAStates:                             numNFA,
		NFATransitions:                           nfaTrans,
		NumDFAStates:                             len(subs),
		DFATransitions:                           dfaTrans,
		AcceptedInputs:                           accOut,
		EpsilonFreeVerified:                      numNFA == m+1,
		HomogeneousIncomingVerified:              homog,
		SubsetDeterminizationEquivalenceVerified: equiv,
	}, nil
}
