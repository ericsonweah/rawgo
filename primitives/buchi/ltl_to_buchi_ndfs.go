package buchi

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrLassoVerificationFailed indicates that a candidate counterexample lasso failed structural
	// Kripke transition validation, Büchi acceptance, or LTL violation verification.
	ErrLassoVerificationFailed = errors.New("buchi/ndfs: counterexample lasso verification failed on Kripke model")
)

// --- 1. Full Propositional LTL AST (`LTLFormula`), Constructors & NNF Inspection ---

// LTLFormula is the canonical LTL abstract syntax tree type (compatible with ParseLTL & ToNNF).
type LTLFormula = LTLNode

// LTLOpKind enumerates exported LTL connective kinds before and after NNF compilation.
type LTLOpKind string

const (
	LTLOpTrue    LTLOpKind = "true"
	LTLOpFalse   LTLOpKind = "false"
	LTLOpAtom    LTLOpKind = "atom"
	LTLOpNotAtom LTLOpKind = "not_atom"
	LTLOpNot     LTLOpKind = "not"
	LTLOpAnd     LTLOpKind = "and"
	LTLOpOr      LTLOpKind = "or"
	LTLOpImplies LTLOpKind = "implies"
	LTLOpIff     LTLOpKind = "iff"
	LTLOpNext    LTLOpKind = "next"
	LTLOpUntil   LTLOpKind = "until"
	LTLOpRelease LTLOpKind = "release"
)

// OpKind returns the exported connective kind of an LTLFormula node.
func (n *LTLNode) OpKind() LTLOpKind {
	if n == nil {
		return LTLOpFalse
	}
	switch n.op {
	case opTrue:
		return LTLOpTrue
	case opFalse:
		return LTLOpFalse
	case opAtom:
		return LTLOpAtom
	case opNotAtom:
		return LTLOpNotAtom
	case opNot:
		return LTLOpNot
	case opAnd:
		return LTLOpAnd
	case opOr:
		return LTLOpOr
	case opImplies:
		return LTLOpImplies
	case opIff:
		return LTLOpIff
	case opNext:
		return LTLOpNext
	case opUntil:
		return LTLOpUntil
	case opRelease:
		return LTLOpRelease
	default:
		return LTLOpFalse
	}
}

// AtomName returns the atomic proposition identifier for LTLOpAtom and LTLOpNotAtom nodes.
func (n *LTLNode) AtomName() string {
	if n == nil {
		return ""
	}
	return n.atom
}

// LeftChild returns the left (or sole unary) subformula of n.
func (n *LTLNode) LeftChild() *LTLFormula {
	if n == nil {
		return nil
	}
	return n.left
}

// RightChild returns the right binary subformula of n.
func (n *LTLNode) RightChild() *LTLFormula {
	if n == nil {
		return nil
	}
	return n.right
}

// NNF converts n into equivalent Negation Normal Form (pushing ! inward to literals, eliminating -> and <->).
func (n *LTLNode) NNF() *LTLFormula {
	if n == nil {
		return LTLFalse()
	}
	return ToNNF(n, false)
}

// NegateNNF converts !n directly into Negation Normal Form via De Morgan, X, and U/R dualities.
func (n *LTLNode) NegateNNF() *LTLFormula {
	if n == nil {
		return LTLTrue()
	}
	return ToNNF(n, true)
}

// IsNNF reports whether n is strictly in Negation Normal Form (containing no opNot, opImplies, or opIff).
func (n *LTLNode) IsNNF() bool {
	if n == nil {
		return false
	}
	switch n.op {
	case opTrue, opFalse, opAtom, opNotAtom:
		return true
	case opNot, opImplies, opIff:
		return false
	case opNext:
		return n.left != nil && n.left.IsNNF()
	case opAnd, opOr, opUntil, opRelease:
		return n.left != nil && n.right != nil && n.left.IsNNF() && n.right.IsNNF()
	default:
		return false
	}
}

// UntilSubformulas returns the canonical strings of all distinct Until (phi U psi) subformulas in n.
func (n *LTLNode) UntilSubformulas() []string {
	seen := make(map[string]*LTLNode)
	var order []string
	collectUntilSubformulas(n, seen, &order)
	return order
}

// LTL AST programmatic constructors:
func LTLTrue() *LTLFormula                         { return mkNode(opTrue, "", nil, nil) }
func LTLFalse() *LTLFormula                        { return mkNode(opFalse, "", nil, nil) }
func LTLAtom(atom string) *LTLFormula              { return mkNode(opAtom, atom, nil, nil) }
func LTLNot(f *LTLFormula) *LTLFormula             { return mkNode(opNot, "", f, nil) }
func LTLAnd(l, r *LTLFormula) *LTLFormula          { return mkNode(opAnd, "", l, r) }
func LTLOr(l, r *LTLFormula) *LTLFormula           { return mkNode(opOr, "", l, r) }
func LTLImplies(l, r *LTLFormula) *LTLFormula      { return mkNode(opImplies, "", l, r) }
func LTLIff(l, r *LTLFormula) *LTLFormula          { return mkNode(opIff, "", l, r) }
func LTLNext(f *LTLFormula) *LTLFormula            { return mkNode(opNext, "", f, nil) }
func LTLUntil(l, r *LTLFormula) *LTLFormula        { return mkNode(opUntil, "", l, r) }
func LTLRelease(l, r *LTLFormula) *LTLFormula      { return mkNode(opRelease, "", l, r) }
func LTLEventually(f *LTLFormula) *LTLFormula      { return mkNode(opUntil, "", LTLTrue(), f) }
func LTLGlobally(f *LTLFormula) *LTLFormula        { return mkNode(opRelease, "", LTLFalse(), f) }

// --- 2. Gerth-Peled-Vardi-Wolper Tableau (`GeneralizedBuchiAutomaton`) & Degeneralization (`LTLToBuchi`) ---

// GBAState represents an expanded obligation set in a Gerth-Peled-Vardi-Wolper Generalized Büchi Automaton.
type GBAState struct {
	ID          int      `json:"id"`
	Key         string   `json:"key"`
	Obligations []string `json:"obligations"`
}

// GBATransition represents a labeled symbolic transition From -> To in a GBA,
// carrying one acceptance flag per U-subformula (true iff that U-subformula is NOT postponed).
type GBATransition struct {
	PosAtoms       []string `json:"pos_atoms"`
	NegAtoms       []string `json:"neg_atoms"`
	AcceptanceSets []bool   `json:"acceptance_sets"`
	ToState        int      `json:"to_state"`
}

// GeneralizedBuchiAutomaton represents a multi-acceptance Generalized Büchi Automaton synthesized
// directly by Gerth-Peled-Vardi-Wolper tableau expansion over an NNF LTL formula.
type GeneralizedBuchiAutomaton struct {
	InitState         int               `json:"init_state"`
	UntilObligations  []string          `json:"until_obligations"`
	NumAcceptanceSets int               `json:"num_acceptance_sets"`
	States            []GBAState        `json:"states"`
	Transitions       [][]GBATransition `json:"transitions"`
}

// BuildGPVWTableau compiles any LTLFormula (normalizing to NNF if needed) into a Gerth-Peled-Vardi-Wolper
// Generalized Büchi Automaton with one acceptance set per Until subformula (phi U psi), ensuring that
// along any infinite accepting run no active phi U psi postpones psi forever!
func BuildGPVWTableau(formula *LTLFormula) GeneralizedBuchiAutomaton {
	nnf := formula.NNF()
	untilSeen := make(map[string]*LTLNode)
	var untilOrder []string
	collectUntilSubformulas(nnf, untilSeen, &untilOrder)
	numAcc := len(untilOrder)

	gbaIndex := make(map[string]int)
	var gbaLists [][]*LTLNode
	var states []GBAState
	var trans [][]GBATransition

	addState := func(key string, list []*LTLNode) int {
		id := len(states)
		gbaIndex[key] = id
		gbaLists = append(gbaLists, list)
		obs := make([]string, len(list))
		for i, n := range list {
			obs[i] = n.canon
		}
		states = append(states, GBAState{ID: id, Key: key, Obligations: obs})
		trans = append(trans, nil)
		return id
	}

	initMap := map[string]*LTLNode{nnf.canon: nnf}
	initKey, initList := canonicalObligationKey(initMap)
	addState(initKey, initList)

	queue := []int{0}
	for len(queue) > 0 {
		q := queue[0]
		queue = queue[1:]

		todo := make([]*LTLNode, len(gbaLists[q]))
		copy(todo, gbaLists[q])
		var leaves []expandLeaf
		expandObligations(
			todo,
			make(map[string]bool),
			make(map[string]bool),
			make(map[string]bool),
			make(map[string]*LTLNode),
			make(map[string]bool),
			&leaves,
		)

		for _, lf := range leaves {
			nKey, nList := canonicalObligationKey(lf.nextNodes)
			toIdx, exists := gbaIndex[nKey]
			if !exists {
				toIdx = addState(nKey, nList)
				queue = append(queue, toIdx)
			}
			var acc []bool
			if numAcc == 0 {
				acc = []bool{true}
			} else {
				acc = make([]bool, numAcc)
				for j, uCanon := range untilOrder {
					acc[j] = !lf.postponed[uCanon]
				}
			}
			trans[q] = append(trans[q], GBATransition{
				PosAtoms:       sortedKeys(lf.posAtoms),
				NegAtoms:       sortedKeys(lf.negAtoms),
				AcceptanceSets: acc,
				ToState:        toIdx,
			})
		}
	}

	return GeneralizedBuchiAutomaton{
		InitState:         0,
		UntilObligations:  untilOrder,
		NumAcceptanceSets: numAcc,
		States:            states,
		Transitions:       trans,
	}
}

// DegeneralizeGBA converts a GeneralizedBuchiAutomaton with k acceptance sets into a standard
// single-acceptance-set BuchiAutomaton via counting track 0..max(1,k)-1.
func DegeneralizeGBA(gba GeneralizedBuchiAutomaton) BuchiAutomaton {
	tracks := gba.NumAcceptanceSets
	if tracks == 0 {
		tracks = 1
	}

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

	startKey := nbaKey{gba: gba.InitState, track: 0, hit: false, start: true}
	startID, _ := getNBA(startKey)
	queue := []nbaKey{startKey}
	totalTrans := 0

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		uID := nbaIdx[cur]

		for _, tr := range gba.Transitions[cur.gba] {
			t := cur.track
			for t < tracks && t < len(tr.AcceptanceSets) && tr.AcceptanceSets[t] {
				t++
			}
			hit := false
			if t == tracks {
				t = 0
				hit = true
			}
			nk := nbaKey{gba: tr.ToState, track: t, hit: hit, start: false}
			vID, fresh := getNBA(nk)
			if fresh {
				queue = append(queue, nk)
			}
			nbaEdges[uID] = append(nbaEdges[uID], nbaEdge{
				posAtoms: tr.PosAtoms,
				negAtoms: tr.NegAtoms,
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
			UntilObligations: gba.NumAcceptanceSets,
			GBAStates:        len(gba.States),
			NBAStates:        len(nbaAccept),
			NBATransitions:   totalTrans,
			AcceptingStates:  accCnt,
		},
	}
}

// LTLToBuchi compiles any LTLFormula (converting to NNF automatically if needed) into an equivalent
// Nondeterministic Büchi Automaton via GPVW tableau construction and counting-track degeneralization.
func LTLToBuchi(formula *LTLFormula) BuchiAutomaton {
	gba := BuildGPVWTableau(formula)
	return DegeneralizeGBA(gba)
}

// AcceptsLasso decides whether ba accepts the infinite periodic omega-word prefix . cycle^omega
// under the atomic state labeling stateLabels.
func AcceptsLasso(ba BuchiAutomaton, stateLabels map[string]map[string]bool, prefix, cycle []string) bool {
	if len(cycle) == 0 || len(ba.Accepting) == 0 {
		return false
	}
	nQ := len(ba.Accepting)
	active := map[int]bool{ba.InitState: true}
	for _, stID := range prefix {
		lbl := stateLabels[stID]
		nextActive := make(map[int]bool)
		for q := range active {
			for _, ed := range ba.Edges[q] {
				if guardMatches(ed.posAtoms, ed.negAtoms, lbl) {
					nextActive[ed.toNBA] = true
				}
			}
		}
		active = nextActive
		if len(active) == 0 {
			return false
		}
	}

	// Precompute 1-pass cycle summary edges: qStart ==(cycle)==> (qEnd, visitedAccepting)
	type cycleStep struct {
		to  int
		acc bool
	}
	cycleSummary := make([][]cycleStep, nQ)
	for qStart := 0; qStart < nQ; qStart++ {
		// Track map[q] -> visitedAccepting (true dominates false!)
		cur := map[int]bool{qStart: false}
		for _, stID := range cycle {
			lbl := stateLabels[stID]
			nxt := make(map[int]bool)
			for q, sawAcc := range cur {
				for _, ed := range ba.Edges[q] {
					if guardMatches(ed.posAtoms, ed.negAtoms, lbl) {
						accNow := sawAcc || ba.Accepting[ed.toNBA]
						if prev, exists := nxt[ed.toNBA]; !exists || (!prev && accNow) {
							nxt[ed.toNBA] = accNow
						}
					}
				}
			}
			cur = nxt
			if len(cur) == 0 {
				break
			}
		}
		for qEnd, sawAcc := range cur {
			cycleSummary[qStart] = append(cycleSummary[qStart], cycleStep{to: qEnd, acc: sawAcc})
		}
	}

	// Reachable states after m >= 0 full passes of cycle:
	reachable := make(map[int]bool)
	var stack []int
	for q := range active {
		reachable[q] = true
		stack = append(stack, q)
	}
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, cs := range cycleSummary[u] {
			if !reachable[cs.to] {
				reachable[cs.to] = true
				stack = append(stack, cs.to)
			}
		}
	}

	// Check if any reachable state qLoop can return to qLoop in >= 1 cycle passes while visiting Accepting:
	for qLoop := range reachable {
		type visKey struct {
			q   int
			acc bool
		}
		vis := make(map[visKey]bool)
		var queue []visKey
		for _, cs := range cycleSummary[qLoop] {
			vk := visKey{q: cs.to, acc: cs.acc}
			if !vis[vk] {
				vis[vk] = true
				queue = append(queue, vk)
			}
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur.q == qLoop && cur.acc {
				return true
			}
			for _, cs := range cycleSummary[cur.q] {
				nk := visKey{q: cs.to, acc: cur.acc || cs.acc}
				if !vis[nk] {
					vis[nk] = true
					queue = append(queue, nk)
				}
			}
		}
	}
	return false
}

// --- 3. Synchronous Kripke Product & Two-Color Nested DFS (`ModelCheckLTL`) ---

// KripkeModel represents a finite total Kripke transition structure M = (S, S_0, R, L).
type KripkeModel struct {
	States      []KripkeState      `json:"states"`
	Transitions []KripkeTransition `json:"transitions"`
}

// LassoCounterexample represents an infinite ultimately periodic counterexample run Prefix . Cycle^omega
// in M x B_{!phi} where Cycle contains an accepting Büchi product state and Cycle[last] transitions to Cycle[0].
type LassoCounterexample struct {
	Prefix                []string `json:"prefix"`
	Cycle                 []string `json:"cycle"`
	AcceptingCycleIndex   int      `json:"accepting_cycle_index"`
	AcceptingProductState string   `json:"accepting_product_state"`
	ValidPathOnModel      bool     `json:"valid_path_on_model"`
	AcceptedByNegBuchi    bool     `json:"accepted_by_neg_buchi"`
	ViolatesSpecification bool     `json:"violates_specification"`
}

// LTLModelCheckResult summarizes on-the-fly M x B_{!phi} two-color Nested-DFS model checking.
type LTLModelCheckResult struct {
	Formula           string                    `json:"formula"`
	NegatedNNF        string                    `json:"negated_nnf"`
	Holds             bool                      `json:"holds"`
	GBA               GeneralizedBuchiAutomaton `json:"gba"`
	Automaton         NBAStats                  `json:"automaton"`
	BlueStatesVisited int                       `json:"blue_states_visited"`
	RedStatesVisited  int                       `json:"red_states_visited"`
	Counterexample    *LassoCounterexample      `json:"counterexample,omitempty"`
}

type indexedKripke struct {
	idxByID    map[string]int
	initSet    map[int]bool
	initStates []int
	adj        [][]int
	adjSet     []map[int]bool
	labels     []map[string]bool
	labelsByID map[string]map[string]bool
}

func compileKripkeModel(model KripkeModel) (*indexedKripke, error) {
	n := len(model.States)
	if n == 0 {
		return nil, ErrInvalidModel
	}
	ik := &indexedKripke{
		idxByID:    make(map[string]int, n),
		initSet:    make(map[int]bool),
		adj:        make([][]int, n),
		adjSet:     make([]map[int]bool, n),
		labels:     make([]map[string]bool, n),
		labelsByID: make(map[string]map[string]bool, n),
	}
	for i, st := range model.States {
		id := strings.TrimSpace(st.ID)
		if id == "" {
			return nil, ErrInvalidModel
		}
		if _, dup := ik.idxByID[id]; dup {
			return nil, fmt.Errorf("%w: duplicate state %q", ErrInvalidModel, id)
		}
		ik.idxByID[id] = i
		ik.adjSet[i] = make(map[int]bool)
		lm := make(map[string]bool, len(st.Labels))
		for _, lb := range st.Labels {
			lm[lb] = true
		}
		ik.labels[i] = lm
		ik.labelsByID[id] = lm
		if st.Initial {
			ik.initSet[i] = true
			ik.initStates = append(ik.initStates, i)
		}
	}
	if len(ik.initStates) == 0 {
		return nil, ErrInvalidModel
	}
	for _, tr := range model.Transitions {
		u, okU := ik.idxByID[tr.From]
		v, okV := ik.idxByID[tr.To]
		if !okU || !okV {
			return nil, fmt.Errorf("%w: unknown endpoint in transition %s -> %s", ErrInvalidModel, tr.From, tr.To)
		}
		if !ik.adjSet[u][v] {
			ik.adjSet[u][v] = true
			ik.adj[u] = append(ik.adj[u], v)
		}
	}
	for s := 0; s < n; s++ {
		if len(ik.adj[s]) == 0 {
			return nil, fmt.Errorf("%w: deadlock state %q has no outgoing transitions", ErrInvalidModel, model.States[s].ID)
		}
	}
	return ik, nil
}

// VerifyLassoCounterexample independently validates a LassoCounterexample on KripkeModel M:
//  1. Checks initial-state membership and every Kripke step along Prefix -> Cycle -> Cycle[0].
//  2. Confirms AcceptsLasso(negNBA, Prefix, Cycle) == true.
//  3. Confirms EvaluateLTLOnLasso(ast, Prefix, Cycle) == false.
func VerifyLassoCounterexample(model KripkeModel, ast *LTLFormula, negNBA BuchiAutomaton, lasso *LassoCounterexample) error {
	if lasso == nil || len(lasso.Cycle) == 0 {
		return fmt.Errorf("%w: empty cycle", ErrLassoVerificationFailed)
	}
	ik, err := compileKripkeModel(model)
	if err != nil {
		return err
	}
	if lasso.AcceptingCycleIndex < 0 || lasso.AcceptingCycleIndex >= len(lasso.Cycle) {
		return fmt.Errorf("%w: accepting cycle index %d out of [0, %d)", ErrLassoVerificationFailed, lasso.AcceptingCycleIndex, len(lasso.Cycle))
	}

	firstID := lasso.Cycle[0]
	if len(lasso.Prefix) > 0 {
		firstID = lasso.Prefix[0]
	}
	firstIdx, ok := ik.idxByID[firstID]
	if !ok || !ik.initSet[firstIdx] {
		return fmt.Errorf("%w: lasso start state %q is not an initial state of M", ErrLassoVerificationFailed, firstID)
	}

	checkEdge := func(fromID, toID string) error {
		u, okU := ik.idxByID[fromID]
		v, okV := ik.idxByID[toID]
		if !okU || !okV || !ik.adjSet[u][v] {
			return fmt.Errorf("%w: invalid Kripke transition %s -> %s", ErrLassoVerificationFailed, fromID, toID)
		}
		return nil
	}

	for i := 0; i+1 < len(lasso.Prefix); i++ {
		if err := checkEdge(lasso.Prefix[i], lasso.Prefix[i+1]); err != nil {
			return err
		}
	}
	if len(lasso.Prefix) > 0 {
		if err := checkEdge(lasso.Prefix[len(lasso.Prefix)-1], lasso.Cycle[0]); err != nil {
			return err
		}
	}
	for j := 0; j+1 < len(lasso.Cycle); j++ {
		if err := checkEdge(lasso.Cycle[j], lasso.Cycle[j+1]); err != nil {
			return err
		}
	}
	// Closing lasso back-edge Cycle[last] -> Cycle[0]:
	if err := checkEdge(lasso.Cycle[len(lasso.Cycle)-1], lasso.Cycle[0]); err != nil {
		return err
	}
	lasso.ValidPathOnModel = true

	lasso.AcceptedByNegBuchi = AcceptsLasso(negNBA, ik.labelsByID, lasso.Prefix, lasso.Cycle)
	if !lasso.AcceptedByNegBuchi {
		return fmt.Errorf("%w: B_{!phi} rejected candidate counterexample lasso", ErrLassoVerificationFailed)
	}

	lasso.ViolatesSpecification = !EvaluateLTLOnLasso(ast, ik.labelsByID, lasso.Prefix, lasso.Cycle)
	if !lasso.ViolatesSpecification {
		return fmt.Errorf("%w: periodic evaluation of phi was true on candidate counterexample", ErrLassoVerificationFailed)
	}
	return nil
}

// ModelCheckLTL verifies M |= formula by compiling B_{!formula} via GPVW tableau + track degeneralization,
// constructing the synchronous product M x B_{!formula} on-the-fly, and executing Courcoubetis-Vardi-Wolper-Yannakakis
// linear-time two-color Nested DFS (Blue outer search + Red inner cycle search) with machine-verified lasso synthesis.
func ModelCheckLTL(model KripkeModel, formula string) (LTLModelCheckResult, error) {
	ik, err := compileKripkeModel(model)
	if err != nil {
		return LTLModelCheckResult{}, err
	}
	ast, err := ParseLTL(formula)
	if err != nil {
		return LTLModelCheckResult{}, err
	}
	negNNF := ast.NegateNNF()
	gba := BuildGPVWTableau(negNNF)
	nba := DegeneralizeGBA(gba)

	numNBA := len(nba.Accepting)
	enc := func(s, q int) int { return s*numNBA + q }
	decS := func(p int) int { return p / numNBA }
	decQ := func(p int) int { return p % numNBA }

	prodSuccessors := func(p int) []int {
		s, q := decS(p), decQ(p)
		var out []int
		for _, sNext := range ik.adj[s] {
			lbl := ik.labels[sNext]
			for _, ed := range nba.Edges[q] {
				if guardMatches(ed.posAtoms, ed.negAtoms, lbl) {
					out = append(out, enc(sNext, ed.toNBA))
				}
			}
		}
		return out
	}

	var prodInits []int
	for _, s0 := range ik.initStates {
		lbl0 := ik.labels[s0]
		for _, ed := range nba.Edges[nba.InitState] {
			if guardMatches(ed.posAtoms, ed.negAtoms, lbl0) {
				prodInits = append(prodInits, enc(s0, ed.toNBA))
			}
		}
	}

	// Courcoubetis-Vardi-Wolper-Yannakakis two-color Nested DFS:
	//   - blueVis: visited in outer DFS1
	//   - cyanStackPos: active recursion stack index in outerStack
	//   - redVis: visited in inner DFS2 (launched in post-order from accepting states)
	blueVis := make(map[int]bool)
	cyanStackPos := make(map[int]int)
	redVis := make(map[int]bool)
	var outerStack []int
	var innerPath []int
	var foundLasso *LassoCounterexample

	var dfsRed func(seedAcc, u int) bool
	dfsRed = func(seedAcc, u int) bool {
		for _, v := range prodSuccessors(u) {
			if stackPos, onStack := cyanStackPos[v]; onStack {
				prefix := make([]string, 0, stackPos)
				for k := 0; k < stackPos; k++ {
					prefix = append(prefix, model.States[decS(outerStack[k])].ID)
				}
				cycle := make([]string, 0, (len(outerStack)-stackPos)+(len(innerPath)-1))
				for k := stackPos; k < len(outerStack); k++ {
					cycle = append(cycle, model.States[decS(outerStack[k])].ID)
				}
				for k := 1; k < len(innerPath); k++ {
					cycle = append(cycle, model.States[decS(innerPath[k])].ID)
				}
				accIdxInCycle := (len(outerStack) - 1) - stackPos
				foundLasso = &LassoCounterexample{
					Prefix:                prefix,
					Cycle:                 cycle,
					AcceptingCycleIndex:   accIdxInCycle,
					AcceptingProductState: fmt.Sprintf("(%s, q%d)", model.States[decS(seedAcc)].ID, decQ(seedAcc)),
				}
				return true
			}
			if !redVis[v] {
				redVis[v] = true
				innerPath = append(innerPath, v)
				if dfsRed(seedAcc, v) {
					return true
				}
				innerPath = innerPath[:len(innerPath)-1]
			}
		}
		return false
	}

	var dfsBlue func(u int) bool
	dfsBlue = func(u int) bool {
		blueVis[u] = true
		cyanStackPos[u] = len(outerStack)
		outerStack = append(outerStack, u)

		for _, v := range prodSuccessors(u) {
			if !blueVis[v] {
				if dfsBlue(v) {
					return true
				}
			}
		}

		if nba.Accepting[decQ(u)] {
			redVis[u] = true
			innerPath = []int{u}
			if dfsRed(u, u) {
				return true
			}
		}

		outerStack = outerStack[:len(outerStack)-1]
		delete(cyanStackPos, u)
		return false
	}

	for _, initP := range prodInits {
		if !blueVis[initP] {
			if dfsBlue(initP) {
				break
			}
		}
	}

	if foundLasso != nil {
		if err := VerifyLassoCounterexample(model, ast, nba, foundLasso); err != nil {
			return LTLModelCheckResult{}, err
		}
	}

	return LTLModelCheckResult{
		Formula:           formula,
		NegatedNNF:        negNNF.String(),
		Holds:             foundLasso == nil,
		GBA:               gba,
		Automaton:         nba.Stats,
		BlueStatesVisited: len(blueVis),
		RedStatesVisited:  len(redVis),
		Counterexample:    foundLasso,
	}, nil
}

// --- 4. Canonical Settlement Protocol Verification Suite (`VerifySettlementLivenessSuite`) ---

// BuildFairSettlementProtocolModel constructs a bounded-retry + timeout settlement Kripke model
// where every submitted request either settles within 2 retries or deterministically times out into refund.
func BuildFairSettlementProtocolModel() KripkeModel {
	return KripkeModel{
		States: []KripkeState{
			{ID: "idle", Initial: true, Labels: []string{"idle"}},
			{ID: "submitted", Labels: []string{"submitted", "pending"}},
			{ID: "retry_1", Labels: []string{"retrying", "pending"}},
			{ID: "retry_2", Labels: []string{"retrying", "pending"}},
			{ID: "timeout_abort", Labels: []string{"timed_out", "pending"}},
			{ID: "settled", Labels: []string{"settled", "terminal"}},
			{ID: "refunded", Labels: []string{"refunded", "terminal"}},
		},
		Transitions: []KripkeTransition{
			{From: "idle", To: "idle"},
			{From: "idle", To: "submitted"},
			{From: "submitted", To: "settled"},
			{From: "submitted", To: "retry_1"},
			{From: "retry_1", To: "settled"},
			{From: "retry_1", To: "retry_2"},
			{From: "retry_2", To: "settled"},
			{From: "retry_2", To: "timeout_abort"},
			{From: "timeout_abort", To: "refunded"},
			{From: "settled", To: "settled"},
			{From: "refunded", To: "refunded"},
		},
	}
}

// BuildUnfairSettlementProtocolModel removes the retry budget / timeout from the settlement protocol,
// introducing a starvation cycle retry_1 <-> retry_backoff where submitted orders may never settle or refund.
func BuildUnfairSettlementProtocolModel() KripkeModel {
	return KripkeModel{
		States: []KripkeState{
			{ID: "idle", Initial: true, Labels: []string{"idle"}},
			{ID: "submitted", Labels: []string{"submitted", "pending"}},
			{ID: "retry_1", Labels: []string{"retrying", "retry_attempt", "pending"}},
			{ID: "retry_backoff", Labels: []string{"retrying", "pending"}},
			{ID: "settled", Labels: []string{"settled", "terminal"}},
			{ID: "refunded", Labels: []string{"refunded", "terminal"}},
		},
		Transitions: []KripkeTransition{
			{From: "idle", To: "submitted"},
			{From: "submitted", To: "settled"},
			{From: "submitted", To: "retry_1"},
			{From: "retry_1", To: "retry_backoff"}, // unbounded starvation loop retry_1 <-> retry_backoff
			{From: "retry_backoff", To: "retry_1"},
			{From: "retry_1", To: "settled"},
			{From: "settled", To: "settled"},
			{From: "refunded", To: "refunded"},
		},
	}
}

// SettlementLivenessReport summarizes verification of fair vs. unfair settlement protocols via ModelCheckLTL.
type SettlementLivenessReport struct {
	FairLivenessHolds              bool                 `json:"fair_liveness_holds"`
	FairMutualExclusionHolds       bool                 `json:"fair_mutual_exclusion_holds"`
	FairUntilPendingHolds          bool                 `json:"fair_until_pending_holds"`
	FairNextRefundHolds            bool                 `json:"fair_next_refund_holds"`
	FairTerminalIffHolds           bool                 `json:"fair_terminal_iff_holds"`
	FairFinalityHolds              bool                 `json:"fair_finality_holds"`
	UnfairLivenessViolated         bool                 `json:"unfair_liveness_violated"`
	UnfairStarvationLasso          *LassoCounterexample `json:"unfair_starvation_lasso"`
	UnfairStrongCompassionHolds    bool                 `json:"unfair_strong_compassion_holds"`
	AllChecksPassed                bool                 `json:"all_checks_passed"`
}

// VerifySettlementLivenessSuite runs the canonical v0.2.0 settlement protocol verification suite:
//  1. Proves G(submitted -> F(settled || refunded)) holds on the fair bounded-retry + timeout settlement protocol,
//     along with safety G !(settled && refunded), pending-until-resolution, X-refund, <-> terminal characterization, and finality.
//  2. Proves G(submitted -> F(settled || refunded)) FAILS when retry bounds/timeout are removed, synthesizing and
//     verifying the exact starvation lasso (idle -> submitted -> [retry_1 -> retry_backoff]^omega).
//  3. Proves strong compassion fairness ((G F retry_attempt -> G F settled) -> G(submitted -> F(settled || refunded)))
//     restores liveness on the unbounded-retry model!
func VerifySettlementLivenessSuite() (SettlementLivenessReport, error) {
	rep := SettlementLivenessReport{}
	fairModel := BuildFairSettlementProtocolModel()

	rLive, err := ModelCheckLTL(fairModel, "G(submitted -> F(settled || refunded))")
	if err != nil {
		return rep, err
	}
	rep.FairLivenessHolds = rLive.Holds

	rMutex, err := ModelCheckLTL(fairModel, "G !(settled && refunded)")
	if err != nil {
		return rep, err
	}
	rep.FairMutualExclusionHolds = rMutex.Holds

	rUntil, err := ModelCheckLTL(fairModel, "G(submitted -> (pending U (settled || refunded)))")
	if err != nil {
		return rep, err
	}
	rep.FairUntilPendingHolds = rUntil.Holds

	rNext, err := ModelCheckLTL(fairModel, "G(timed_out -> X refunded)")
	if err != nil {
		return rep, err
	}
	rep.FairNextRefundHolds = rNext.Holds

	rIff, err := ModelCheckLTL(fairModel, "G(terminal <-> (settled || refunded))")
	if err != nil {
		return rep, err
	}
	rep.FairTerminalIffHolds = rIff.Holds

	rFinal, err := ModelCheckLTL(fairModel, "G((settled -> G settled) && (refunded -> G refunded))")
	if err != nil {
		return rep, err
	}
	rep.FairFinalityHolds = rFinal.Holds

	// Unfair model without timeout/retry bound:
	unfairModel := BuildUnfairSettlementProtocolModel()
	rUnfair, err := ModelCheckLTL(unfairModel, "G(submitted -> F(settled || refunded))")
	if err != nil {
		return rep, err
	}
	rep.UnfairLivenessViolated = !rUnfair.Holds &&
		rUnfair.Counterexample != nil &&
		rUnfair.Counterexample.ValidPathOnModel &&
		rUnfair.Counterexample.AcceptedByNegBuchi &&
		rUnfair.Counterexample.ViolatesSpecification
	rep.UnfairStarvationLasso = rUnfair.Counterexample

	// Multi-Until strong compassion fairness implication on unfair model:
	rCompassion, err := ModelCheckLTL(unfairModel, "(G F retry_attempt -> G F settled) -> G(submitted -> F(settled || refunded))")
	if err != nil {
		return rep, err
	}
	rep.UnfairStrongCompassionHolds = rCompassion.Holds

	rep.AllChecksPassed = rep.FairLivenessHolds &&
		rep.FairMutualExclusionHolds &&
		rep.FairUntilPendingHolds &&
		rep.FairNextRefundHolds &&
		rep.FairTerminalIffHolds &&
		rep.FairFinalityHolds &&
		rep.UnfairLivenessViolated &&
		rep.UnfairStrongCompassionHolds
	if !rep.AllChecksPassed {
		return rep, fmt.Errorf("SettlementLivenessReport failed checks: %+v", rep)
	}
	return rep, nil
}
