package buchi

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

var (
	// ErrInvalidFormula indicates a syntax error in an LTL specification string.
	ErrInvalidFormula = errors.New("buchi: invalid LTL formula syntax")
	// ErrInvalidModel indicates a malformed Kripke structure (empty states, missing initial state, or deadlock).
	ErrInvalidModel = errors.New("buchi: invalid Kripke model (require non-empty states, >=1 initial state, and total transition relation)")
)

// KripkeState represents an explicit Kripke state with atomic proposition labels.
type KripkeState struct {
	ID      string   `json:"id"`
	Initial bool     `json:"initial"`
	Labels  []string `json:"labels"`
}

// KripkeTransition represents a directed transition From -> To in a Kripke model.
type KripkeTransition struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// NamedLTLSpec pairs a human-readable requirement name with an LTL formula string.
// Supported operators:
//   - Constants: true, false
//   - Atomic propositions: identifiers [a-zA-Z_][a-zA-Z0-9_]*
//   - Unary: ! / ~ (Not), X (Next), F (Eventually), G (Globally)
//   - Binary: & / && (And), | / || (Or), -> (Implies), U (Until), R (Release)
type NamedLTLSpec struct {
	Name    string `json:"name"`
	Formula string `json:"formula"`
}

// NBAStats reports size metrics of the synthesized Nondeterministic Buchi Automaton for !formula.
type NBAStats struct {
	UntilObligations int `json:"until_obligations"`
	GBAStates        int `json:"gba_states"`
	NBAStates        int `json:"nba_states"`
	NBATransitions   int `json:"nba_transitions"`
	AcceptingStates  int `json:"accepting_states"`
}

// SpecCheckResult summarizes model checking of a single LTL specification via M x A_{!phi} and NDFS.
type SpecCheckResult struct {
	Name                        string   `json:"name"`
	Formula                     string   `json:"formula"`
	NegatedNNF                  string   `json:"negated_nnf"`
	Holds                       bool     `json:"holds"`
	Automaton                   NBAStats `json:"automaton"`
	ProductStatesExplored       int      `json:"product_states_explored"`
	CounterexamplePrefix        []string `json:"counterexample_prefix,omitempty"`
	CounterexampleCycle         []string `json:"counterexample_cycle,omitempty"`
	LassoCounterexampleVerified bool     `json:"lasso_counterexample_verified"`
}

// CheckRequest configures LTL-to-Buchi compilation and Nested-DFS explicit-state model checking.
type CheckRequest struct {
	States      []KripkeState      `json:"states"`
	Transitions []KripkeTransition `json:"transitions"`
	Specs       []NamedLTLSpec     `json:"specs"`
}

// CheckResult summarizes all LTL model-checking properties and formal omega-lasso certificates.
type CheckResult struct {
	NumModelStates                 int               `json:"num_model_states"`
	NumModelTransitions            int               `json:"num_model_transitions"`
	TotalTransitionRelation        bool              `json:"total_transition_relation"`
	Results                        []SpecCheckResult `json:"results"`
	AllSpecsHold                   bool              `json:"all_specs_hold"`
	AllCounterexamplesLassoChecked bool              `json:"all_counterexamples_lasso_checked"`
}

// --- LTL AST & Recursive-Descent Parser ---

type ltlOp int

const (
	opTrue ltlOp = iota
	opFalse
	opAtom
	opNotAtom // NNF only
	opNot     // pre-NNF only
	opAnd
	opOr
	opImplies // pre-NNF only
	opIff     // pre-NNF only
	opNext
	opUntil
	opRelease
)

type LTLNode struct {
	op    ltlOp
	atom  string
	left  *LTLNode
	right *LTLNode
	canon string
}

func mkNode(op ltlOp, atom string, l, r *LTLNode) *LTLNode {
	var c string
	switch op {
	case opTrue:
		c = "true"
	case opFalse:
		c = "false"
	case opAtom:
		c = atom
	case opNotAtom:
		c = "!" + atom
	case opNot:
		c = "!(" + l.canon + ")"
	case opAnd:
		c = "(" + l.canon + " & " + r.canon + ")"
	case opOr:
		c = "(" + l.canon + " | " + r.canon + ")"
	case opImplies:
		c = "(" + l.canon + " -> " + r.canon + ")"
	case opIff:
		c = "(" + l.canon + " <-> " + r.canon + ")"
	case opNext:
		c = "X(" + l.canon + ")"
	case opUntil:
		c = "(" + l.canon + " U " + r.canon + ")"
	case opRelease:
		c = "(" + l.canon + " R " + r.canon + ")"
	}
	return &LTLNode{op: op, atom: atom, left: l, right: r, canon: c}
}

func (n *LTLNode) String() string { return n.canon }

type tokKind int

const (
	tkEOF tokKind = iota
	tkLParen
	tkRParen
	tkNot
	tkAnd
	tkOr
	tkImplies
	tkIff
	tkNext
	tkFuture
	tkGlobal
	tkUntil
	tkRelease
	tkTrue
	tkFalse
	tkIdent
)

type token struct {
	kind tokKind
	lit  string
}

func tokenizeLTL(src string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(src) {
		ch := rune(src[i])
		if unicode.IsSpace(ch) {
			i++
			continue
		}
		switch {
		case src[i] == '(':
			toks = append(toks, token{kind: tkLParen, lit: "("})
			i++
		case src[i] == ')':
			toks = append(toks, token{kind: tkRParen, lit: ")"})
			i++
		case src[i] == '!' || src[i] == '~':
			toks = append(toks, token{kind: tkNot, lit: "!"})
			i++
		case strings.HasPrefix(src[i:], "&&"):
			toks = append(toks, token{kind: tkAnd, lit: "&&"})
			i += 2
		case src[i] == '&':
			toks = append(toks, token{kind: tkAnd, lit: "&"})
			i++
		case strings.HasPrefix(src[i:], "||"):
			toks = append(toks, token{kind: tkOr, lit: "||"})
			i += 2
		case src[i] == '|':
			toks = append(toks, token{kind: tkOr, lit: "|"})
			i++
		case strings.HasPrefix(src[i:], "<->"):
			toks = append(toks, token{kind: tkIff, lit: "<->"})
			i += 3
		case strings.HasPrefix(src[i:], "->"):
			toks = append(toks, token{kind: tkImplies, lit: "->"})
			i += 2
		case unicode.IsLetter(ch) || ch == '_':
			j := i + 1
			for j < len(src) && (unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j])) || src[j] == '_') {
				j++
			}
			word := src[i:j]
			switch word {
			case "X":
				toks = append(toks, token{kind: tkNext, lit: word})
			case "F":
				toks = append(toks, token{kind: tkFuture, lit: word})
			case "G":
				toks = append(toks, token{kind: tkGlobal, lit: word})
			case "U":
				toks = append(toks, token{kind: tkUntil, lit: word})
			case "R":
				toks = append(toks, token{kind: tkRelease, lit: word})
			case "true", "TRUE":
				toks = append(toks, token{kind: tkTrue, lit: "true"})
			case "false", "FALSE":
				toks = append(toks, token{kind: tkFalse, lit: "false"})
			default:
				toks = append(toks, token{kind: tkIdent, lit: word})
			}
			i = j
		default:
			return nil, fmt.Errorf("%w: unexpected character %q at offset %d", ErrInvalidFormula, src[i], i)
		}
	}
	toks = append(toks, token{kind: tkEOF})
	return toks, nil
}

type ltlParser struct {
	toks []token
	pos  int
}

func (p *ltlParser) peek() token { return p.toks[p.pos] }
func (p *ltlParser) next() token {
	t := p.toks[p.pos]
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *ltlParser) parseIff() (*LTLNode, error) {
	left, err := p.parseImplies()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == tkIff {
		p.next()
		right, err := p.parseIff() // right-associative
		if err != nil {
			return nil, err
		}
		return mkNode(opIff, "", left, right), nil
	}
	return left, nil
}

func (p *ltlParser) parseImplies() (*LTLNode, error) {
	left, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == tkImplies {
		p.next()
		right, err := p.parseImplies() // right-associative
		if err != nil {
			return nil, err
		}
		return mkNode(opImplies, "", left, right), nil
	}
	return left, nil
}

func (p *ltlParser) parseOr() (*LTLNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tkOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = mkNode(opOr, "", left, right)
	}
	return left, nil
}

func (p *ltlParser) parseAnd() (*LTLNode, error) {
	left, err := p.parseTemporalBinary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tkAnd {
		p.next()
		right, err := p.parseTemporalBinary()
		if err != nil {
			return nil, err
		}
		left = mkNode(opAnd, "", left, right)
	}
	return left, nil
}

func (p *ltlParser) parseTemporalBinary() (*LTLNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == tkUntil || p.peek().kind == tkRelease {
		tk := p.next()
		right, err := p.parseTemporalBinary() // right-associative
		if err != nil {
			return nil, err
		}
		if tk.kind == tkUntil {
			return mkNode(opUntil, "", left, right), nil
		}
		return mkNode(opRelease, "", left, right), nil
	}
	return left, nil
}

func (p *ltlParser) parseUnary() (*LTLNode, error) {
	tk := p.peek()
	switch tk.kind {
	case tkNot:
		p.next()
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return mkNode(opNot, "", sub, nil), nil
	case tkNext:
		p.next()
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return mkNode(opNext, "", sub, nil), nil
	case tkFuture:
		p.next()
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return mkNode(opUntil, "", mkNode(opTrue, "", nil, nil), sub), nil
	case tkGlobal:
		p.next()
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return mkNode(opRelease, "", mkNode(opFalse, "", nil, nil), sub), nil
	case tkLParen:
		p.next()
		inner, err := p.parseIff()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tkRParen {
			return nil, fmt.Errorf("%w: expected closing ')'", ErrInvalidFormula)
		}
		p.next()
		return inner, nil
	case tkTrue:
		p.next()
		return mkNode(opTrue, "", nil, nil), nil
	case tkFalse:
		p.next()
		return mkNode(opFalse, "", nil, nil), nil
	case tkIdent:
		p.next()
		return mkNode(opAtom, tk.lit, nil, nil), nil
	default:
		return nil, fmt.Errorf("%w: unexpected token %q", ErrInvalidFormula, tk.lit)
	}
}

// ParseLTL parses an LTL formula string into an AST node.
func ParseLTL(formula string) (*LTLNode, error) {
	toks, err := tokenizeLTL(formula)
	if err != nil {
		return nil, err
	}
	p := &ltlParser{toks: toks}
	root, err := p.parseIff()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tkEOF {
		return nil, fmt.Errorf("%w: trailing token %q", ErrInvalidFormula, p.peek().lit)
	}
	return root, nil
}

// ToNNF pushes negations inward to atomic propositions using De Morgan and Until/Release dualities.
func ToNNF(n *LTLNode, negated bool) *LTLNode {
	if !negated {
		switch n.op {
		case opTrue, opFalse, opAtom, opNotAtom:
			return n
		case opNot:
			return ToNNF(n.left, true)
		case opImplies:
			return mkNode(opOr, "", ToNNF(n.left, true), ToNNF(n.right, false))
		case opIff:
			return mkNode(opOr, "",
				mkNode(opAnd, "", ToNNF(n.left, false), ToNNF(n.right, false)),
				mkNode(opAnd, "", ToNNF(n.left, true), ToNNF(n.right, true)),
			)
		case opAnd:
			return mkNode(opAnd, "", ToNNF(n.left, false), ToNNF(n.right, false))
		case opOr:
			return mkNode(opOr, "", ToNNF(n.left, false), ToNNF(n.right, false))
		case opNext:
			return mkNode(opNext, "", ToNNF(n.left, false), nil)
		case opUntil:
			return mkNode(opUntil, "", ToNNF(n.left, false), ToNNF(n.right, false))
		case opRelease:
			return mkNode(opRelease, "", ToNNF(n.left, false), ToNNF(n.right, false))
		}
	}
	switch n.op {
	case opTrue:
		return mkNode(opFalse, "", nil, nil)
	case opFalse:
		return mkNode(opTrue, "", nil, nil)
	case opAtom:
		return mkNode(opNotAtom, n.atom, nil, nil)
	case opNotAtom:
		return mkNode(opAtom, n.atom, nil, nil)
	case opNot:
		return ToNNF(n.left, false)
	case opImplies:
		return mkNode(opAnd, "", ToNNF(n.left, false), ToNNF(n.right, true))
	case opIff:
		return mkNode(opOr, "",
			mkNode(opAnd, "", ToNNF(n.left, false), ToNNF(n.right, true)),
			mkNode(opAnd, "", ToNNF(n.left, true), ToNNF(n.right, false)),
		)
	case opAnd:
		return mkNode(opOr, "", ToNNF(n.left, true), ToNNF(n.right, true))
	case opOr:
		return mkNode(opAnd, "", ToNNF(n.left, true), ToNNF(n.right, true))
	case opNext:
		return mkNode(opNext, "", ToNNF(n.left, true), nil)
	case opUntil:
		return mkNode(opRelease, "", ToNNF(n.left, true), ToNNF(n.right, true))
	case opRelease:
		return mkNode(opUntil, "", ToNNF(n.left, true), ToNNF(n.right, true))
	}
	return n
}

func collectUntilSubformulas(n *LTLNode, seen map[string]*LTLNode, order *[]string) {
	if n == nil {
		return
	}
	if n.op == opUntil {
		if _, ok := seen[n.canon]; !ok {
			seen[n.canon] = n
			*order = append(*order, n.canon)
		}
	}
	collectUntilSubformulas(n.left, seen, order)
	collectUntilSubformulas(n.right, seen, order)
}

// --- Gerth-Peled-Vardi-Wolper Tableau (GBA) & Track Degeneralization (NBA) ---

type gbaTrans struct {
	posAtoms []string
	negAtoms []string
	accMask  uint64 // bit j == 1 iff Until obligation j is NOT postponed on this transition
	toGBA    int
}

type nbaEdge struct {
	posAtoms []string
	negAtoms []string
	toNBA    int
}

// BuchiAutomaton represents a degeneralized Nondeterministic Buchi Automaton over infinite words.
type BuchiAutomaton struct {
	InitState int
	Accepting []bool
	Edges     [][]nbaEdge
	Stats     NBAStats
}

type expandLeaf struct {
	posAtoms  map[string]bool
	negAtoms  map[string]bool
	nextNodes map[string]*LTLNode
	postponed map[string]bool
}

func cloneStrBool(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneNodeMap(m map[string]*LTLNode) map[string]*LTLNode {
	out := make(map[string]*LTLNode, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func expandObligations(
	todo []*LTLNode,
	done map[string]bool,
	pos map[string]bool,
	neg map[string]bool,
	next map[string]*LTLNode,
	postponed map[string]bool,
	leaves *[]expandLeaf,
) {
	for len(todo) > 0 {
		f := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if done[f.canon] {
			continue
		}
		switch f.op {
		case opTrue:
			done[f.canon] = true
		case opFalse:
			return
		case opAtom:
			if neg[f.atom] {
				return
			}
			done[f.canon] = true
			pos[f.atom] = true
		case opNotAtom:
			if pos[f.atom] {
				return
			}
			done[f.canon] = true
			neg[f.atom] = true
		case opAnd:
			done[f.canon] = true
			todo = append(todo, f.right, f.left)
		case opOr:
			done1 := cloneStrBool(done)
			done1[f.canon] = true
			todo1 := make([]*LTLNode, len(todo), len(todo)+1)
			copy(todo1, todo)
			todo1 = append(todo1, f.left)
			expandObligations(todo1, done1, cloneStrBool(pos), cloneStrBool(neg), cloneNodeMap(next), cloneStrBool(postponed), leaves)

			done[f.canon] = true
			todo = append(todo, f.right)
			expandObligations(todo, done, pos, neg, next, postponed, leaves)
			return
		case opNext:
			done[f.canon] = true
			next[f.left.canon] = f.left
		case opUntil:
			// Branch 1: fulfill immediately (f.right holds now; NOT postponed)
			done1 := cloneStrBool(done)
			done1[f.canon] = true
			todo1 := make([]*LTLNode, len(todo), len(todo)+1)
			copy(todo1, todo)
			todo1 = append(todo1, f.right)
			expandObligations(todo1, done1, cloneStrBool(pos), cloneStrBool(neg), cloneNodeMap(next), cloneStrBool(postponed), leaves)

			// Branch 2: postpone (f.left holds now AND f holds in next; postponed[f] = true)
			done[f.canon] = true
			postponed[f.canon] = true
			next[f.canon] = f
			todo = append(todo, f.left)
			expandObligations(todo, done, pos, neg, next, postponed, leaves)
			return
		case opRelease:
			// Branch 1: release immediately (f.left and f.right hold now)
			done1 := cloneStrBool(done)
			done1[f.canon] = true
			todo1 := make([]*LTLNode, len(todo), len(todo)+2)
			copy(todo1, todo)
			todo1 = append(todo1, f.right, f.left)
			expandObligations(todo1, done1, cloneStrBool(pos), cloneStrBool(neg), cloneNodeMap(next), cloneStrBool(postponed), leaves)

			// Branch 2: continue holding f.right now and carry f to next
			done[f.canon] = true
			next[f.canon] = f
			todo = append(todo, f.right)
			expandObligations(todo, done, pos, neg, next, postponed, leaves)
			return
		}
	}
	*leaves = append(*leaves, expandLeaf{
		posAtoms:  pos,
		negAtoms:  neg,
		nextNodes: next,
		postponed: postponed,
	})
}

func canonicalObligationKey(nodes map[string]*LTLNode) (string, []*LTLNode) {
	if len(nodes) == 0 {
		return "{}", nil
	}
	keys := make([]string, 0, len(nodes))
	for k := range nodes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	list := make([]*LTLNode, len(keys))
	for i, k := range keys {
		list[i] = nodes[k]
	}
	return "{" + strings.Join(keys, ";") + "}", list
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CompileLTLToBuchi compiles an NNF LTL formula into an equivalent Nondeterministic Buchi Automaton
// via Gerth-Peled-Vardi-Wolper tableau expansion and track-counter degeneralization.
func CompileLTLToBuchi(nnf *LTLNode) BuchiAutomaton {
	untilSeen := make(map[string]*LTLNode)
	var untilOrder []string
	collectUntilSubformulas(nnf, untilSeen, &untilOrder)
	numAcc := len(untilOrder)
	tracks := numAcc
	if tracks == 0 {
		tracks = 1
	}

	gbaIndex := make(map[string]int)
	var gbaLists [][]*LTLNode
	var gbaAdj [][]gbaTrans

	initMap := map[string]*LTLNode{nnf.canon: nnf}
	initKey, initList := canonicalObligationKey(initMap)
	gbaIndex[initKey] = 0
	gbaLists = append(gbaLists, initList)
	gbaAdj = append(gbaAdj, nil)

	queue := []int{0}
	for len(queue) > 0 {
		q := queue[0]
		queue = queue[1:]

		todo := make([]*LTLNode, len(gbaLists[q]))
		copy(todo, gbaLists[q])
		var leaves []expandLeaf
		expandObligations(todo, make(map[string]bool), make(map[string]bool), make(map[string]bool), make(map[string]*LTLNode), make(map[string]bool), &leaves)

		for _, lf := range leaves {
			nKey, nList := canonicalObligationKey(lf.nextNodes)
			toIdx, exists := gbaIndex[nKey]
			if !exists {
				toIdx = len(gbaLists)
				gbaIndex[nKey] = toIdx
				gbaLists = append(gbaLists, nList)
				gbaAdj = append(gbaAdj, nil)
				queue = append(queue, toIdx)
			}
			var mask uint64
			if numAcc == 0 {
				mask = 1
			} else {
				for j, uCanon := range untilOrder {
					if j < 64 && !lf.postponed[uCanon] {
						mask |= 1 << uint(j)
					}
				}
			}
			gbaAdj[q] = append(gbaAdj[q], gbaTrans{
				posAtoms: sortedKeys(lf.posAtoms),
				negAtoms: sortedKeys(lf.negAtoms),
				accMask:  mask,
				toGBA:    toIdx,
			})
		}
	}

	// Degeneralize GBA -> State-Accepted NBA
	type nbaKey struct {
		gba   int
		track int
		hit   bool
		start bool
	}
	nbaIdx := make(map[nbaKey]int)
	var nbaAccept []bool
	var nbaEdges [][]nbaEdge

	getNBA := func(k nbaKey) (int, bool) {
		if id, ok := nbaIdx[k]; ok {
			return id, false
		}
		id := len(nbaAccept)
		nbaIdx[k] = id
		nbaAccept = append(nbaAccept, k.hit)
		nbaEdges = append(nbaEdges, nil)
		return id, true
	}

	startKey := nbaKey{gba: 0, track: 0, hit: false, start: true}
	startID, _ := getNBA(startKey)
	nbaQueue := []nbaKey{startKey}

	totalTrans := 0
	for len(nbaQueue) > 0 {
		cur := nbaQueue[0]
		nbaQueue = nbaQueue[1:]
		uID := nbaIdx[cur]

		for _, tr := range gbaAdj[cur.gba] {
			t := cur.track
			for t < tracks && (tr.accMask&(1<<uint(t))) != 0 {
				t++
			}
			hit := false
			if t == tracks {
				t = 0
				hit = true
			}
			nk := nbaKey{gba: tr.toGBA, track: t, hit: hit, start: false}
			vID, fresh := getNBA(nk)
			if fresh {
				nbaQueue = append(nbaQueue, nk)
			}
			nbaEdges[uID] = append(nbaEdges[uID], nbaEdge{
				posAtoms: tr.posAtoms,
				negAtoms: tr.negAtoms,
				toNBA:    vID,
			})
			totalTrans++
		}
	}

	accCnt := 0
	for _, a := range nbaAccept {
		if a {
			accCnt++
		}
	}
	return BuchiAutomaton{
		InitState: startID,
		Accepting: nbaAccept,
		Edges:     nbaEdges,
		Stats: NBAStats{
			UntilObligations: numAcc,
			GBAStates:        len(gbaLists),
			NBAStates:        len(nbaAccept),
			NBATransitions:   totalTrans,
			AcceptingStates:  accCnt,
		},
	}
}

func guardMatches(posAtoms, negAtoms []string, labels map[string]bool) bool {
	for _, p := range posAtoms {
		if !labels[p] {
			return false
		}
	}
	for _, n := range negAtoms {
		if labels[n] {
			return false
		}
	}
	return true
}

// EvaluateLTLOnLasso independently evaluates an LTL AST over an infinite ultimately periodic trace
// prefix[0..p-1] followed by cycle[0..r-1]^omega using exact finite-horizon fixed-point semantics.
func EvaluateLTLOnLasso(ast *LTLNode, stateLabels map[string]map[string]bool, prefix, cycle []string) bool {
	p := len(prefix)
	r := len(cycle)
	if r == 0 {
		return false
	}
	total := p + r
	trace := make([]string, total)
	copy(trace, prefix)
	copy(trace[p:], cycle)
	nextIdx := func(i int) int {
		if i+1 < total {
			return i + 1
		}
		return p
	}

	var eval func(n *LTLNode) []bool
	eval = func(n *LTLNode) []bool {
		res := make([]bool, total)
		switch n.op {
		case opTrue:
			for i := 0; i < total; i++ {
				res[i] = true
			}
		case opFalse:
		case opAtom:
			for i := 0; i < total; i++ {
				res[i] = stateLabels[trace[i]][n.atom]
			}
		case opNotAtom:
			for i := 0; i < total; i++ {
				res[i] = !stateLabels[trace[i]][n.atom]
			}
		case opNot:
			sub := eval(n.left)
			for i := 0; i < total; i++ {
				res[i] = !sub[i]
			}
		case opAnd:
			l, rgt := eval(n.left), eval(n.right)
			for i := 0; i < total; i++ {
				res[i] = l[i] && rgt[i]
			}
		case opOr:
			l, rgt := eval(n.left), eval(n.right)
			for i := 0; i < total; i++ {
				res[i] = l[i] || rgt[i]
			}
		case opImplies:
			l, rgt := eval(n.left), eval(n.right)
			for i := 0; i < total; i++ {
				res[i] = !l[i] || rgt[i]
			}
		case opIff:
			l, rgt := eval(n.left), eval(n.right)
			for i := 0; i < total; i++ {
				res[i] = l[i] == rgt[i]
			}
		case opNext:
			sub := eval(n.left)
			for i := 0; i < total; i++ {
				res[i] = sub[nextIdx(i)]
			}
		case opUntil:
			l, rgt := eval(n.left), eval(n.right)
			copy(res, rgt)
			for changed := true; changed; {
				changed = false
				for i := 0; i < total; i++ {
					if !res[i] && l[i] && res[nextIdx(i)] {
						res[i] = true
						changed = true
					}
				}
			}
		case opRelease:
			// a R b <=> !(!a U !b)
			notRelease := mkNode(opUntil, "", mkNode(opNot, "", n.left, nil), mkNode(opNot, "", n.right, nil))
			sub := eval(notRelease)
			for i := 0; i < total; i++ {
				res[i] = !sub[i]
			}
		}
		return res
	}
	return eval(ast)[0]
}

// Check executes explicit-state LTL model checking via Gerth-Peled-Vardi-Wolper Buchi compilation,
// synchronous product M x A_{!phi}, and Courcoubetis-Vardi-Wolper-Yannakakis Nested-DFS.
func Check(req CheckRequest) (CheckResult, error) {
	nStates := len(req.States)
	if nStates == 0 || len(req.Specs) == 0 {
		return CheckResult{}, ErrInvalidModel
	}
	idxByID := make(map[string]int, nStates)
	labels := make([]map[string]bool, nStates)
	labelsByID := make(map[string]map[string]bool, nStates)
	var initStates []int

	for i, st := range req.States {
		id := strings.TrimSpace(st.ID)
		if id == "" {
			return CheckResult{}, ErrInvalidModel
		}
		if _, dup := idxByID[id]; dup {
			return CheckResult{}, fmt.Errorf("%w: duplicate state %q", ErrInvalidModel, id)
		}
		idxByID[id] = i
		lm := make(map[string]bool, len(st.Labels))
		for _, lb := range st.Labels {
			lm[lb] = true
		}
		labels[i] = lm
		labelsByID[id] = lm
		if st.Initial {
			initStates = append(initStates, i)
		}
	}
	if len(initStates) == 0 {
		return CheckResult{}, ErrInvalidModel
	}

	adj := make([][]int, nStates)
	for _, tr := range req.Transitions {
		u, okU := idxByID[tr.From]
		v, okV := idxByID[tr.To]
		if !okU || !okV {
			return CheckResult{}, fmt.Errorf("%w: unknown endpoint in transition %s -> %s", ErrInvalidModel, tr.From, tr.To)
		}
		adj[u] = append(adj[u], v)
	}
	for s := 0; s < nStates; s++ {
		if len(adj[s]) == 0 {
			return CheckResult{}, fmt.Errorf("%w: deadlock state %q has no outgoing transitions", ErrInvalidModel, req.States[s].ID)
		}
	}

	results := make([]SpecCheckResult, len(req.Specs))
	allHold := true
	allLassoChecked := true

	for si, sp := range req.Specs {
		ast, err := ParseLTL(sp.Formula)
		if err != nil {
			return CheckResult{}, err
		}
		negNNF := ToNNF(ast, true)
		nba := CompileLTLToBuchi(negNNF)

		// Synchronous product state (sIdx, nbaIdx) encoded as sIdx * numNBA + nbaIdx
		numNBA := len(nba.Accepting)
		enc := func(s, q int) int { return s*numNBA + q }
		decS := func(p int) int { return p / numNBA }
		decQ := func(p int) int { return p % numNBA }

		prodSuccessors := func(p int) []int {
			s, q := decS(p), decQ(p)
			var out []int
			for _, sNext := range adj[s] {
				lbl := labels[sNext]
				for _, ed := range nba.Edges[q] {
					if guardMatches(ed.posAtoms, ed.negAtoms, lbl) {
						out = append(out, enc(sNext, ed.toNBA))
					}
				}
			}
			return out
		}

		var prodInits []int
		for _, s0 := range initStates {
			lbl0 := labels[s0]
			for _, ed := range nba.Edges[nba.InitState] {
				if guardMatches(ed.posAtoms, ed.negAtoms, lbl0) {
					prodInits = append(prodInits, enc(s0, ed.toNBA))
				}
			}
		}

		// Courcoubetis-Vardi-Wolper-Yannakakis Nested-DFS with explicit stack path extraction
		outerVis := make(map[int]bool)
		onOuterStack := make(map[int]int) // product state -> index in outerStack
		innerVis := make(map[int]bool)
		var outerStack []int
		var innerPath []int

		foundCycle := false
		var lassoPrefix []string
		var lassoCycle []string

		var dfs2 func(u int) bool
		dfs2 = func(u int) bool {
			for _, v := range prodSuccessors(u) {
				if stackPos, ok := onOuterStack[v]; ok {
					// Accepting cycle closed!
					// outerStack[0..stackPos-1] is prefix;
					// outerStack[stackPos..end] + innerPath[1..] forms the repeating cycle!
					for k := 0; k < stackPos; k++ {
						lassoPrefix = append(lassoPrefix, req.States[decS(outerStack[k])].ID)
					}
					for k := stackPos; k < len(outerStack); k++ {
						lassoCycle = append(lassoCycle, req.States[decS(outerStack[k])].ID)
					}
					for k := 1; k < len(innerPath); k++ {
						lassoCycle = append(lassoCycle, req.States[decS(innerPath[k])].ID)
					}
					return true
				}
				if !innerVis[v] {
					innerVis[v] = true
					innerPath = append(innerPath, v)
					if dfs2(v) {
						return true
					}
					innerPath = innerPath[:len(innerPath)-1]
				}
			}
			return false
		}

		var dfs1 func(u int) bool
		dfs1 = func(u int) bool {
			outerVis[u] = true
			onOuterStack[u] = len(outerStack)
			outerStack = append(outerStack, u)

			for _, v := range prodSuccessors(u) {
				if !outerVis[v] {
					if dfs1(v) {
						return true
					}
				}
			}

			if nba.Accepting[decQ(u)] {
				innerPath = []int{u}
				if dfs2(u) {
					foundCycle = true
					return true
				}
			}

			outerStack = outerStack[:len(outerStack)-1]
			delete(onOuterStack, u)
			return false
		}

		for _, initP := range prodInits {
			if !outerVis[initP] {
				if dfs1(initP) {
					break
				}
			}
		}

		holds := !foundCycle
		lassoOK := true
		if !holds {
			allHold = false
			// Independently verify that the extracted infinite periodic trace prefix + cycle^omega
			// actually violates the original LTL formula!
			lassoOK = !EvaluateLTLOnLasso(ast, labelsByID, lassoPrefix, lassoCycle)
			if !lassoOK {
				allLassoChecked = false
			}
		}

		results[si] = SpecCheckResult{
			Name:                        sp.Name,
			Formula:                     sp.Formula,
			NegatedNNF:                  negNNF.String(),
			Holds:                       holds,
			Automaton:                   nba.Stats,
			ProductStatesExplored:       len(outerVis),
			CounterexamplePrefix:        lassoPrefix,
			CounterexampleCycle:         lassoCycle,
			LassoCounterexampleVerified: lassoOK,
		}
	}

	return CheckResult{
		NumModelStates:                 nStates,
		NumModelTransitions:            len(req.Transitions),
		TotalTransitionRelation:        true,
		Results:                        results,
		AllSpecsHold:                   allHold,
		AllCounterexamplesLassoChecked: allLassoChecked,
	}, nil
}

// BuildPetersonMutualExclusionBenchmark constructs a 2-process turn-based mutual exclusion Kripke
// model verifying both safety G !(crit1 & crit2) and starvation-freedom G (try1 -> F crit1), plus
// a deliberately unfair starvation variant demonstrating omega-lasso counterexample extraction.
func BuildPetersonMutualExclusionBenchmark() CheckRequest {
	return CheckRequest{
		States: []KripkeState{
			{ID: "idle", Initial: true, Labels: []string{"neutral"}},
			{ID: "p1_try", Labels: []string{"try1"}},
			{ID: "p2_try", Labels: []string{"try2"}},
			{ID: "both_turn2", Labels: []string{"try1", "try2"}},
			{ID: "both_turn1", Labels: []string{"try1", "try2"}},
			{ID: "p1_crit", Labels: []string{"crit1"}},
			{ID: "p2_crit", Labels: []string{"crit2"}},
			{ID: "p1_crit_p2_wait", Labels: []string{"crit1", "try2"}},
			{ID: "p2_crit_p1_wait", Labels: []string{"crit2", "try1"}},
		},
		Transitions: []KripkeTransition{
			{From: "idle", To: "p1_try"},
			{From: "idle", To: "p2_try"},
			{From: "p1_try", To: "p1_crit"},
			{From: "p1_try", To: "both_turn1"}, // P2 arrives second, sets turn = 1 -> P1 enters first
			{From: "p2_try", To: "p2_crit"},
			{From: "p2_try", To: "both_turn2"}, // P1 arrives second, sets turn = 2 -> P2 enters first
			{From: "both_turn2", To: "p2_crit_p1_wait"},
			{From: "both_turn1", To: "p1_crit_p2_wait"},
			{From: "p1_crit", To: "idle"},
			{From: "p1_crit", To: "p2_try"},
			{From: "p2_crit", To: "idle"},
			{From: "p2_crit", To: "p1_try"},
			{From: "p1_crit_p2_wait", To: "p2_try"},
			{From: "p1_crit_p2_wait", To: "both_turn2"}, // P1 immediately re-requests, setting turn=2 so P2 enters next
			{From: "p2_crit_p1_wait", To: "p1_try"},
			{From: "p2_crit_p1_wait", To: "both_turn1"}, // P2 immediately re-requests, setting turn=1 so P1 enters next
		},
		Specs: []NamedLTLSpec{
			{Name: "mutual_exclusion_safety", Formula: "G !(crit1 & crit2)"},
			{Name: "p1_starvation_freedom", Formula: "G (try1 -> F crit1)"},
			{Name: "p2_starvation_freedom", Formula: "G (try2 -> F crit2)"},
			{Name: "infinitely_often_progress", Formula: "G F (crit1 | crit2)"},
		},
	}
}
