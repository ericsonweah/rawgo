package angluin

import (
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
)

// Version identifies the release version of the angluin active automata learning primitive.
const Version = "v0.2.0"

var (
	// ErrInvalidDFA indicates an invalid or incomplete deterministic finite automaton specification.
	ErrInvalidDFA = errors.New("angluin: invalid DFA specification")
	// ErrInvalidMealyMachine indicates an invalid or incomplete Mealy state machine specification.
	ErrInvalidMealyMachine = errors.New("angluin: invalid Mealy machine specification")
	// ErrInvalidOracle indicates a nil oracle or empty alphabet.
	ErrInvalidOracle = errors.New("angluin: invalid active learning oracle")
	// ErrInvalidCounterexample indicates an equivalence oracle returned a word that is not a counterexample.
	ErrInvalidCounterexample = errors.New("angluin: equivalence oracle returned non-disagreeing counterexample")
)

// ============================================================================
// 1. Canonical DFA Model, Hopcroft Minimization & Isomorphism Verification
// ============================================================================

// DFA represents a complete Deterministic Finite Automaton M = (Q, q_0, F, \Sigma, \delta).
type DFA struct {
	NumStates       int             `json:"num_states"`
	StartState      int             `json:"start_state"`
	AcceptingStates []int           `json:"accepting_states"`
	Alphabet        []string        `json:"alphabet"`
	Transitions     []DFATransition `json:"transitions"`

	alpha    []string
	alphaIdx map[string]int
	delta    [][]int
	accept   []bool
}

func (d *DFA) compile() error {
	if d == nil || d.NumStates <= 0 || d.StartState < 0 || d.StartState >= d.NumStates || len(d.Alphabet) == 0 {
		return ErrInvalidDFA
	}
	alpha := append([]string(nil), d.Alphabet...)
	sort.Strings(alpha)
	alphaIdx := make(map[string]int, len(alpha))
	for i, s := range alpha {
		if s == "" {
			return fmt.Errorf("%w: empty alphabet symbol", ErrInvalidDFA)
		}
		if _, dup := alphaIdx[s]; dup {
			return fmt.Errorf("%w: duplicate alphabet symbol %q", ErrInvalidDFA, s)
		}
		alphaIdx[s] = i
	}
	sigma := len(alpha)
	delta := make([][]int, d.NumStates)
	for q := 0; q < d.NumStates; q++ {
		delta[q] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			delta[q][a] = -1
		}
	}
	for _, tr := range d.Transitions {
		if tr.From < 0 || tr.From >= d.NumStates || tr.To < 0 || tr.To >= d.NumStates {
			return fmt.Errorf("%w: transition %+v out of bounds", ErrInvalidDFA, tr)
		}
		a, ok := alphaIdx[tr.Symbol]
		if !ok {
			return fmt.Errorf("%w: unknown transition symbol %q", ErrInvalidDFA, tr.Symbol)
		}
		delta[tr.From][a] = tr.To
	}
	for q := 0; q < d.NumStates; q++ {
		for a := 0; a < sigma; a++ {
			if delta[q][a] < 0 {
				return fmt.Errorf("%w: missing transition for state %d symbol %q", ErrInvalidDFA, q, alpha[a])
			}
		}
	}
	acc := make([]bool, d.NumStates)
	for _, f := range d.AcceptingStates {
		if f < 0 || f >= d.NumStates {
			return fmt.Errorf("%w: accepting state %d out of bounds", ErrInvalidDFA, f)
		}
		acc[f] = true
	}
	d.alpha = alpha
	d.alphaIdx = alphaIdx
	d.delta = delta
	d.accept = acc
	return nil
}

// Validate checks completeness and well-formedness of d.
func (d *DFA) Validate() error {
	return d.compile()
}

// Accepts evaluates whether word is accepted by d from StartState.
func (d *DFA) Accepts(word []string) (bool, error) {
	if d == nil {
		return false, ErrInvalidDFA
	}
	if d.delta == nil {
		if err := d.compile(); err != nil {
			return false, err
		}
	}
	q := d.StartState
	for _, sym := range word {
		a, ok := d.alphaIdx[sym]
		if !ok {
			return false, fmt.Errorf("%w: unknown input symbol %q", ErrInvalidDFA, sym)
		}
		q = d.delta[q][a]
	}
	return d.accept[q], nil
}

// Minimize computes the unique canonical Myhill-Nerode minimal DFA via unreachable-state pruning
// and Hopcroft/Moore equivalence-class partition refinement.
func (d *DFA) Minimize() (*DFA, error) {
	if d == nil {
		return nil, ErrInvalidDFA
	}
	if err := d.compile(); err != nil {
		return nil, err
	}
	sigma := len(d.alpha)

	// 1. Prune unreachable states via BFS from StartState.
	reachID := make([]int, d.NumStates)
	for i := range reachID {
		reachID[i] = -1
	}
	var reachStates []int
	reachID[d.StartState] = 0
	reachStates = append(reachStates, d.StartState)
	for head := 0; head < len(reachStates); head++ {
		u := reachStates[head]
		for a := 0; a < sigma; a++ {
			v := d.delta[u][a]
			if reachID[v] < 0 {
				reachID[v] = len(reachStates)
				reachStates = append(reachStates, v)
			}
		}
	}

	rn := len(reachStates)
	rDelta := make([][]int, rn)
	rAcc := make([]bool, rn)
	for i, origQ := range reachStates {
		rAcc[i] = d.accept[origQ]
		rDelta[i] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			rDelta[i][a] = reachID[d.delta[origQ][a]]
		}
	}

	// 2. Partition refinement into Myhill-Nerode equivalence classes (canonical BFS numbering from class(0)).
	cls := make([]int, rn)
	for i := 0; i < rn; i++ {
		if rAcc[i] {
			cls[i] = 1
		} else {
			cls[i] = 0
		}
	}
	for {
		sigToNew := make(map[string]int)
		nextCls := make([]int, rn)
		var sb strings.Builder
		for q := 0; q < rn; q++ {
			sb.Reset()
			fmt.Fprintf(&sb, "%d|", cls[q])
			for a := 0; a < sigma; a++ {
				fmt.Fprintf(&sb, "%d,", cls[rDelta[q][a]])
			}
			key := sb.String()
			id, ok := sigToNew[key]
			if !ok {
				id = len(sigToNew)
				sigToNew[key] = id
			}
			nextCls[q] = id
		}
		sameCount := true
		prevMax, nextMax := 0, 0
		for q := 0; q < rn; q++ {
			if cls[q] > prevMax {
				prevMax = cls[q]
			}
			if nextCls[q] > nextMax {
				nextMax = nextCls[q]
			}
		}
		if nextMax != prevMax {
			sameCount = false
		}
		cls = nextCls
		if sameCount {
			break
		}
	}

	numMin := 0
	for _, c := range cls {
		if c+1 > numMin {
			numMin = c + 1
		}
	}
	repState := make([]int, numMin)
	for q := rn - 1; q >= 0; q-- {
		repState[cls[q]] = q
	}

	// Re-index classes in canonical BFS order from start class cls[0]:
	canonID := make([]int, numMin)
	for i := range canonID {
		canonID[i] = -1
	}
	var order []int
	canonID[cls[0]] = 0
	order = append(order, cls[0])
	for head := 0; head < len(order); head++ {
		c := order[head]
		rep := repState[c]
		for a := 0; a < sigma; a++ {
			nc := cls[rDelta[rep][a]]
			if canonID[nc] < 0 {
				canonID[nc] = len(order)
				order = append(order, nc)
			}
		}
	}

	var minAcc []int
	var minTrans []DFATransition
	for newQ, oldC := range order {
		rep := repState[oldC]
		if rAcc[rep] {
			minAcc = append(minAcc, newQ)
		}
		for a, sym := range d.alpha {
			minTrans = append(minTrans, DFATransition{
				From:   newQ,
				Symbol: sym,
				To:     canonID[cls[rDelta[rep][a]]],
			})
		}
	}

	out := &DFA{
		NumStates:       len(order),
		StartState:      0,
		AcceptingStates: minAcc,
		Alphabet:        append([]string(nil), d.alpha...),
		Transitions:     minTrans,
	}
	_ = out.compile()
	return out, nil
}

// IsIsomorphicTo checks whether d and other are strictly state-isomorphic DFAs over the same alphabet.
func (d *DFA) IsIsomorphicTo(other *DFA) (bool, error) {
	if d == nil || other == nil {
		return false, ErrInvalidDFA
	}
	if err := d.compile(); err != nil {
		return false, err
	}
	if err := other.compile(); err != nil {
		return false, err
	}
	if d.NumStates != other.NumStates || len(d.alpha) != len(other.alpha) {
		return false, nil
	}
	for i := range d.alpha {
		if d.alpha[i] != other.alpha[i] {
			return false, nil
		}
	}

	// Construct unique bijection via BFS from (d.StartState, other.StartState):
	fwd := make([]int, d.NumStates)
	rev := make([]int, other.NumStates)
	for i := range fwd {
		fwd[i] = -1
	}
	for i := range rev {
		rev[i] = -1
	}
	fwd[d.StartState] = other.StartState
	rev[other.StartState] = d.StartState
	queue := []int{d.StartState}
	visited := 0
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		v := fwd[u]
		visited++
		if d.accept[u] != other.accept[v] {
			return false, nil
		}
		for a := 0; a < len(d.alpha); a++ {
			nu := d.delta[u][a]
			nv := other.delta[v][a]
			if fwd[nu] < 0 && rev[nv] < 0 {
				fwd[nu] = nv
				rev[nv] = nu
				queue = append(queue, nu)
			} else if fwd[nu] != nv || rev[nv] != nu {
				return false, nil
			}
		}
	}
	return visited == d.NumStates, nil
}

// ============================================================================
// 2. DFA Oracles (Exact Teacher & Chow W-Method / Random-Walk Conformance)
// ============================================================================

// DFAOracle provides Membership and Equivalence Queries for active regular-language learning.
type DFAOracle interface {
	Alphabet() []string
	MembershipQuery(word []string) (bool, error)
	EquivalenceQuery(hyp *DFA) (counterexample []string, equivalent bool, err error)
}

// ExactDFAOracle answers Membership and Equivalence Queries against a ground-truth teacher DFA.
// If CounterexamplePrefixPumpLen > 0 and StartState has a self-loop or cycle, tests can also inject
// long counterexamples via CustomCounterexampleFn to benchmark Rivest-Schapire O(log |w|) binary search.
type ExactDFAOracle struct {
	target                 *DFA
	CustomCounterexampleFn func(hyp *DFA, shortest []string) []string
}

// NewExactDFAOracle builds an ExactDFAOracle from a LearnRequest specification.
func NewExactDFAOracle(req LearnRequest) (*ExactDFAOracle, error) {
	d := &DFA{
		NumStates:       req.NumStates,
		StartState:      req.StartState,
		AcceptingStates: append([]int(nil), req.AcceptingStates...),
		Alphabet:        append([]string(nil), req.Alphabet...),
		Transitions:     append([]DFATransition(nil), req.Transitions...),
	}
	if err := d.compile(); err != nil {
		return nil, err
	}
	return &ExactDFAOracle{target: d}, nil
}

func (o *ExactDFAOracle) Alphabet() []string {
	return append([]string(nil), o.target.alpha...)
}

func (o *ExactDFAOracle) MembershipQuery(word []string) (bool, error) {
	return o.target.Accepts(word)
}

func (o *ExactDFAOracle) EquivalenceQuery(hyp *DFA) ([]string, bool, error) {
	if err := hyp.compile(); err != nil {
		return nil, false, err
	}
	cexEnc, eq := angluinEquivalenceOracle(
		o.target.NumStates, hyp.NumStates, len(o.target.alpha),
		o.target.StartState, hyp.StartState, o.target.alpha,
		o.target.delta, hyp.delta, o.target.accept, hyp.accept,
	)
	if eq {
		return nil, true, nil
	}
	shortest := decodeWord(cexEnc)
	if o.CustomCounterexampleFn != nil {
		if custom := o.CustomCounterexampleFn(hyp, shortest); custom != nil {
			return custom, false, nil
		}
	}
	return shortest, false, nil
}

// ConformanceOracleConfig configures Chow's W-Method + Random-Walk Conformance Equivalence Oracles.
type ConformanceOracleConfig struct {
	MaxExtraStates int   `json:"max_extra_states"` // W-method middle exploration depth k_extra (tests Sigma^{<= k_extra+1}); default 2
	NumRandomWalks int   `json:"num_random_walks"` // random walks after W-method; default 128
	MaxWalkLength  int   `json:"max_walk_length"`  // maximum length per random walk; default 32
	RandomSeed     int64 `json:"random_seed"`      // deterministic PRNG seed; default 42
}

func normalizeConformanceConfig(cfg []ConformanceOracleConfig) ConformanceOracleConfig {
	c := ConformanceOracleConfig{
		MaxExtraStates: 2,
		NumRandomWalks: 128,
		MaxWalkLength:  32,
		RandomSeed:     42,
	}
	if len(cfg) > 0 {
		in := cfg[0]
		if in.MaxExtraStates >= 0 {
			c.MaxExtraStates = in.MaxExtraStates
		}
		if in.NumRandomWalks >= 0 {
			c.NumRandomWalks = in.NumRandomWalks
		}
		if in.MaxWalkLength > 0 {
			c.MaxWalkLength = in.MaxWalkLength
		}
		if in.RandomSeed != 0 {
			c.RandomSeed = in.RandomSeed
		}
	}
	return c
}

// ConformanceDFAOracle implements DFAOracle for an unknown black-box predicate membershipFn
// using Chow's (1978) W-Method state/characterization conformance suite plus seeded random walks.
type ConformanceDFAOracle struct {
	alpha        []string
	membershipFn func(word []string) bool
	cfg          ConformanceOracleConfig
	rng          *rand.Rand
}

// NewConformanceDFAOracle constructs a black-box DFAOracle from an alphabet and membership predicate.
func NewConformanceDFAOracle(
	alphabet []string,
	membershipFn func(word []string) bool,
	cfg ...ConformanceOracleConfig,
) (*ConformanceDFAOracle, error) {
	if len(alphabet) == 0 || membershipFn == nil {
		return nil, ErrInvalidOracle
	}
	alpha := append([]string(nil), alphabet...)
	sort.Strings(alpha)
	seen := make(map[string]bool, len(alpha))
	for _, s := range alpha {
		if s == "" || seen[s] {
			return nil, fmt.Errorf("%w: empty or duplicate symbol %q", ErrInvalidOracle, s)
		}
		seen[s] = true
	}
	c := normalizeConformanceConfig(cfg)
	return &ConformanceDFAOracle{
		alpha:        alpha,
		membershipFn: membershipFn,
		cfg:          c,
		rng:          rand.New(rand.NewSource(c.RandomSeed)),
	}, nil
}

func (o *ConformanceDFAOracle) Alphabet() []string {
	return append([]string(nil), o.alpha...)
}

func (o *ConformanceDFAOracle) MembershipQuery(word []string) (bool, error) {
	return o.membershipFn(word), nil
}

func computeDFAStateCoverAndWSet(hyp *DFA) (stateCover [][]string, wSet [][]string) {
	n := hyp.NumStates
	sigma := len(hyp.alpha)

	// 1. State cover P via BFS from StartState.
	visited := make([]bool, n)
	visited[hyp.StartState] = true
	stateCover = make([][]string, 0, n)
	type qItem struct {
		q    int
		word []string
	}
	bfs := []qItem{{q: hyp.StartState, word: nil}}
	for len(bfs) > 0 {
		cur := bfs[0]
		bfs = bfs[1:]
		stateCover = append(stateCover, cur.word)
		for a := 0; a < sigma; a++ {
			nq := hyp.delta[cur.q][a]
			if !visited[nq] {
				visited[nq] = true
				nw := append(append([]string(nil), cur.word...), hyp.alpha[a])
				bfs = append(bfs, qItem{q: nq, word: nw})
			}
		}
	}

	// 2. Characterization set W distinguishing all inequivalent state pairs (p, q).
	wMap := map[string][]string{"": nil}
	for p := 0; p < n; p++ {
		for q := p + 1; q < n; q++ {
			if hyp.accept[p] != hyp.accept[q] {
				continue // already distinguished by ""
			}
			type pairNode struct {
				u, v int
				suff []string
			}
			seenPair := make([]bool, n*n)
			seenPair[p*n+q] = true
			pq := []pairNode{{u: p, v: q, suff: nil}}
			for len(pq) > 0 {
				cur := pq[0]
				pq = pq[1:]
				found := false
				for a := 0; a < sigma; a++ {
					nu := hyp.delta[cur.u][a]
					nv := hyp.delta[cur.v][a]
					ns := append(append([]string(nil), cur.suff...), hyp.alpha[a])
					if hyp.accept[nu] != hyp.accept[nv] {
						wMap[encodeWord(ns)] = ns
						found = true
						break
					}
					key := nu*n + nv
					if !seenPair[key] {
						seenPair[key] = true
						pq = append(pq, pairNode{u: nu, v: nv, suff: ns})
					}
				}
				if found {
					break
				}
			}
		}
	}

	keys := make([]string, 0, len(wMap))
	for k := range wMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		wSet = append(wSet, wMap[k])
	}
	return stateCover, wSet
}

func enumerateWordsUpToLength(alpha []string, maxLen int) [][]string {
	res := [][]string{nil}
	curLevel := [][]string{nil}
	for d := 1; d <= maxLen; d++ {
		var nextLevel [][]string
		for _, w := range curLevel {
			for _, a := range alpha {
				nw := append(append([]string(nil), w...), a)
				nextLevel = append(nextLevel, nw)
				res = append(res, nw)
			}
		}
		curLevel = nextLevel
	}
	return res
}

func (o *ConformanceDFAOracle) EquivalenceQuery(hyp *DFA) ([]string, bool, error) {
	if err := hyp.compile(); err != nil {
		return nil, false, err
	}

	// 1. Chow's W-Method suite: P * Sigma^{<= MaxExtraStates + 1} * W.
	stateCover, wSet := computeDFAStateCoverAndWSet(hyp)
	mids := enumerateWordsUpToLength(o.alpha, o.cfg.MaxExtraStates+1)

	for _, p := range stateCover {
		for _, mid := range mids {
			for _, w := range wSet {
				cand := make([]string, 0, len(p)+len(mid)+len(w))
				cand = append(cand, p...)
				cand = append(cand, mid...)
				cand = append(cand, w...)
				hypAns, err := hyp.Accepts(cand)
				if err != nil {
					return nil, false, err
				}
				if o.membershipFn(cand) != hypAns {
					return cand, false, nil
				}
			}
		}
	}

	// 2. Seeded Random-Walk Conformance Exploration.
	sigma := len(o.alpha)
	for walk := 0; walk < o.cfg.NumRandomWalks; walk++ {
		length := 1 + o.rng.Intn(o.cfg.MaxWalkLength)
		cand := make([]string, length)
		for i := 0; i < length; i++ {
			cand[i] = o.alpha[o.rng.Intn(sigma)]
		}
		hypAns, err := hyp.Accepts(cand)
		if err != nil {
			return nil, false, err
		}
		if o.membershipFn(cand) != hypAns {
			return cand, false, nil
		}
	}

	return nil, true, nil
}

// ============================================================================
// 3. Kearns-Vazirani Discrimination-Tree + Rivest-Schapire Binary-Search Learner
// ============================================================================

// DiscriminationTreeNode represents an internal distinguishing-suffix node or an access-string leaf
// in a Kearns-Vazirani Discrimination Tree.
type DiscriminationTreeNode struct {
	IsLeaf       bool                    `json:"is_leaf"`
	Suffix       []string                `json:"suffix,omitempty"`        // internal node distinguishing suffix d in \Sigma^*
	AccessString []string                `json:"access_string,omitempty"` // leaf access string s in \Sigma^*
	StateID      int                     `json:"state_id"`                // leaf state index (-1 on internal nodes)
	FalseChild   *DiscriminationTreeNode `json:"false_child,omitempty"`
	TrueChild    *DiscriminationTreeNode `json:"true_child,omitempty"`
}

// RivestSchapireBreakpoint records the O(log |w|) binary-search isolation of a single bad transition
// in a counterexample w.
type RivestSchapireBreakpoint struct {
	CounterexampleLen    int      `json:"counterexample_len"`
	BreakpointIndex      int      `json:"breakpoint_index"`
	SourceAccessString   []string `json:"source_access_string"`
	TransitionSymbol     string   `json:"transition_symbol"`
	NewLeafAccessString  []string `json:"new_leaf_access_string"`
	SplitLeafAccess      []string `json:"split_leaf_access"`
	DistinguishingSuffix []string `json:"distinguishing_suffix"`
}

// DiscriminationTreeLearnResult summarizes active DFA learning via Kearns-Vazirani Discrimination Tree
// and Rivest-Schapire O(log |w|) counterexample binary search.
type DiscriminationTreeLearnResult struct {
	LearnedDFA               *DFA                       `json:"learned_dfa"`
	TreeRoot                 *DiscriminationTreeNode    `json:"tree_root"`
	AccessStrings            [][]string                 `json:"access_strings"`
	DistinguishingSuffixes   [][]string                 `json:"distinguishing_suffixes"`
	MembershipQueriesCount   int                        `json:"membership_queries_count"`
	BinarySearchQueriesCount int                        `json:"binary_search_queries_count"`
	EquivalenceQueriesCount  int                        `json:"equivalence_queries_count"`
	Counterexamples          [][]string                 `json:"counterexamples"`
	Breakpoints              []RivestSchapireBreakpoint `json:"breakpoints"`
	MinimalCanonicalVerified bool                       `json:"minimal_canonical_verified"`
}

// LearnDFADiscriminationTree learns the minimal canonical DFA of a target regular language using a
// compact Kearns-Vazirani Discrimination Tree (internal nodes = distinguishing suffixes, leaves =
// access strings) coupled with Rivest-Schapire O(log |w|) binary search on every counterexample!
func LearnDFADiscriminationTree(oracle DFAOracle) (*DiscriminationTreeLearnResult, error) {
	if oracle == nil {
		return nil, ErrInvalidOracle
	}
	rawAlpha := oracle.Alphabet()
	if len(rawAlpha) == 0 {
		return nil, ErrInvalidOracle
	}
	alpha := append([]string(nil), rawAlpha...)
	sort.Strings(alpha)
	sigma := len(alpha)

	mqCache := make(map[string]bool)
	mqCount := 0
	binSearchMQs := 0
	inBinSearch := false

	mq := func(word []string) (bool, error) {
		key := encodeWord(word)
		if ans, ok := mqCache[key]; ok {
			return ans, nil
		}
		ans, err := oracle.MembershipQuery(word)
		if err != nil {
			return false, err
		}
		mqCache[key] = ans
		mqCount++
		if inBinSearch {
			binSearchMQs++
		}
		return ans, nil
	}

	concatWords := func(a, b []string) []string {
		if len(a) == 0 && len(b) == 0 {
			return nil
		}
		out := make([]string, 0, len(a)+len(b))
		out = append(out, a...)
		out = append(out, b...)
		return out
	}

	// Start with a single leaf for the empty access string \varepsilon (State 0).
	root := &DiscriminationTreeNode{
		IsLeaf:       true,
		AccessString: nil,
		StateID:      0,
	}

	sift := func(word []string) (*DiscriminationTreeNode, error) {
		cur := root
		for !cur.IsLeaf {
			ans, err := mq(concatWords(word, cur.Suffix))
			if err != nil {
				return nil, err
			}
			if ans {
				cur = cur.TrueChild
			} else {
				cur = cur.FalseChild
			}
		}
		return cur, nil
	}

	eqCount := 0
	var cexHistory [][]string
	var breakpoints []RivestSchapireBreakpoint

	for {
		// 1. Collect current leaves in deterministic tree order and assign state IDs (with \varepsilon at state 0).
		var leaves []*DiscriminationTreeNode
		var suffixes [][]string
		var collect func(n *DiscriminationTreeNode)
		collect = func(n *DiscriminationTreeNode) {
			if n == nil {
				return
			}
			if n.IsLeaf {
				leaves = append(leaves, n)
				return
			}
			suffixes = append(suffixes, append([]string(nil), n.Suffix...))
			collect(n.FalseChild)
			collect(n.TrueChild)
		}
		collect(root)

		// Put \varepsilon first as State 0 for canonical readability:
		epsPos := 0
		for i, lf := range leaves {
			if len(lf.AccessString) == 0 {
				epsPos = i
				break
			}
		}
		if epsPos != 0 {
			leaves[0], leaves[epsPos] = leaves[epsPos], leaves[0]
		}
		for idx, lf := range leaves {
			lf.StateID = idx
		}

		// 2. Construct hypothesis DFA M_H by sifting (s_q . a) down the Discrimination Tree!
		m := len(leaves)
		var accepting []int
		var transitions []DFATransition
		for q, lf := range leaves {
			isAcc, err := mq(lf.AccessString)
			if err != nil {
				return nil, err
			}
			if isAcc {
				accepting = append(accepting, q)
			}
			for a := 0; a < sigma; a++ {
				targetLeaf, err := sift(concatWords(lf.AccessString, []string{alpha[a]}))
				if err != nil {
					return nil, err
				}
				transitions = append(transitions, DFATransition{
					From:   q,
					Symbol: alpha[a],
					To:     targetLeaf.StateID,
				})
			}
		}

		hyp := &DFA{
			NumStates:       m,
			StartState:      0,
			AcceptingStates: accepting,
			Alphabet:        append([]string(nil), alpha...),
			Transitions:     transitions,
		}
		if err := hyp.compile(); err != nil {
			return nil, err
		}

		// 3. Issue Equivalence Query!
		eqCount++
		cex, eq, err := oracle.EquivalenceQuery(hyp)
		if err != nil {
			return nil, err
		}
		if eq {
			minDFA, err := hyp.Minimize()
			if err != nil {
				return nil, err
			}
			isoOK, err := hyp.IsIsomorphicTo(minDFA)
			if err != nil {
				return nil, err
			}
			accessList := make([][]string, len(leaves))
			for i, lf := range leaves {
				accessList[i] = append([]string(nil), lf.AccessString...)
			}
			return &DiscriminationTreeLearnResult{
				LearnedDFA:               hyp,
				TreeRoot:                 root,
				AccessStrings:            accessList,
				DistinguishingSuffixes:   suffixes,
				MembershipQueriesCount:   mqCount,
				BinarySearchQueriesCount: binSearchMQs,
				EquivalenceQueriesCount:  eqCount,
				Counterexamples:          cexHistory,
				Breakpoints:              breakpoints,
				MinimalCanonicalVerified: isoOK && hyp.NumStates == minDFA.NumStates,
			}, nil
		}

		cexCopy := append([]string(nil), cex...)
		cexHistory = append(cexHistory, cexCopy)

		// 4. Validate counterexample w and trace hypothesis states q_0, q_1, ..., q_{|w|} along w!
		alphaZero, err := mq(cex)
		if err != nil {
			return nil, err
		}
		hypAns, err := hyp.Accepts(cex)
		if err != nil {
			return nil, err
		}
		if alphaZero == hypAns || len(cex) == 0 {
			return nil, fmt.Errorf("%w: word %v has target=%v hyp=%v", ErrInvalidCounterexample, cex, alphaZero, hypAns)
		}

		traceStates := make([]int, len(cex)+1)
		traceStates[0] = hyp.StartState
		for i, sym := range cex {
			traceStates[i+1] = hyp.delta[traceStates[i]][hyp.alphaIdx[sym]]
		}

		// 5. Rivest-Schapire O(log |w|) Binary Search!
		//    Evaluate \alpha(i) = MQ(s(q_i) . w[i:]):
		//    \alpha(0) = MQ(w) = alphaZero != hypAns = MQ(s(q_{|w|})) = \alpha(|w|).
		inBinSearch = true
		low, high := 0, len(cex)
		for high-low > 1 {
			mid := (low + high) / 2
			qMid := traceStates[mid]
			valMid, err := mq(concatWords(leaves[qMid].AccessString, cex[mid:]))
			if err != nil {
				inBinSearch = false
				return nil, err
			}
			if valMid == alphaZero {
				low = mid
			} else {
				high = mid
			}
		}
		inBinSearch = false

		// Breakpoint isolated at step i = low:
		//   u = s(q_low), a = cex[low], vLeaf = leaves[q_{low+1}], d = cex[low+1:]
		uAccess := append([]string(nil), leaves[traceStates[low]].AccessString...)
		symA := cex[low]
		newAccess := concatWords(uAccess, []string{symA})
		vLeaf := leaves[traceStates[low+1]]
		oldAccess := append([]string(nil), vLeaf.AccessString...)
		distSuffix := append([]string(nil), cex[low+1:]...)

		newVal, err := mq(concatWords(newAccess, distSuffix))
		if err != nil {
			return nil, err
		}
		oldVal, err := mq(concatWords(oldAccess, distSuffix))
		if err != nil {
			return nil, err
		}
		if newVal == oldVal {
			return nil, fmt.Errorf("angluin: internal Rivest-Schapire invariant violation at index %d", low)
		}

		breakpoints = append(breakpoints, RivestSchapireBreakpoint{
			CounterexampleLen:    len(cex),
			BreakpointIndex:      low,
			SourceAccessString:   uAccess,
			TransitionSymbol:     symA,
			NewLeafAccessString:  newAccess,
			SplitLeafAccess:      oldAccess,
			DistinguishingSuffix: distSuffix,
		})

		// Split vLeaf in place into an internal suffix node with children oldLeaf and newLeaf!
		oldChild := &DiscriminationTreeNode{
			IsLeaf:       true,
			AccessString: oldAccess,
			StateID:      -1,
		}
		newChild := &DiscriminationTreeNode{
			IsLeaf:       true,
			AccessString: newAccess,
			StateID:      -1,
		}
		vLeaf.IsLeaf = false
		vLeaf.AccessString = nil
		vLeaf.StateID = -1
		vLeaf.Suffix = distSuffix
		if newVal {
			vLeaf.TrueChild = newChild
			vLeaf.FalseChild = oldChild
		} else {
			vLeaf.FalseChild = newChild
			vLeaf.TrueChild = oldChild
		}
	}
}

// LearnDFADiscriminationTreeRequest is a convenience wrapper executing LearnDFADiscriminationTree
// against a ground-truth LearnRequest teacher specification.
func LearnDFADiscriminationTreeRequest(req LearnRequest) (*DiscriminationTreeLearnResult, error) {
	oracle, err := NewExactDFAOracle(req)
	if err != nil {
		return nil, err
	}
	return LearnDFADiscriminationTree(oracle)
}

// LearnDFATableWithOracle executes classic observation-table Angluin L* (adding all |w| prefixes of
// every counterexample to S) against any DFAOracle so callers and benchmarks can directly compare
// observation-table query counts against LearnDFADiscriminationTree on identical counterexamples.
func LearnDFATableWithOracle(oracle DFAOracle) (LearnResult, error) {
	if oracle == nil || len(oracle.Alphabet()) == 0 {
		return LearnResult{}, ErrInvalidOracle
	}
	alpha := append([]string(nil), oracle.Alphabet()...)
	sort.Strings(alpha)
	sigma := len(alpha)

	mqCache := make(map[string]bool)
	mqCount := 0
	membershipQuery := func(wordEnc string) (bool, error) {
		if ans, ok := mqCache[wordEnc]; ok {
			return ans, nil
		}
		ans, err := oracle.MembershipQuery(decodeWord(wordEnc))
		if err != nil {
			return false, err
		}
		mqCache[wordEnc] = ans
		mqCount++
		return ans, nil
	}
	concatEnc := func(u, v string) string {
		if u == "" {
			return v
		}
		if v == "" {
			return u
		}
		return u + "\x1f" + v
	}

	S := []string{""}
	inS := map[string]bool{"": true}
	E := []string{""}
	inE := map[string]bool{"": true}

	rowVector := func(prefix string) (string, error) {
		var sb strings.Builder
		sb.Grow(len(E))
		for _, e := range E {
			ans, err := membershipQuery(concatEnc(prefix, e))
			if err != nil {
				return "", err
			}
			if ans {
				sb.WriteByte('1')
			} else {
				sb.WriteByte('0')
			}
		}
		return sb.String(), nil
	}

	closedPromotions := 0
	consistencyAdditions := 0
	eqCount := 0
	var counterexamples []string

	for {
		for {
			changed := false
			for i := 0; i < len(S) && !changed; i++ {
				r1, err := rowVector(S[i])
				if err != nil {
					return LearnResult{}, err
				}
				for j := i + 1; j < len(S) && !changed; j++ {
					r2, err := rowVector(S[j])
					if err != nil {
						return LearnResult{}, err
					}
					if r1 != r2 {
						continue
					}
					for _, a := range alpha {
						s1a := concatEnc(S[i], a)
						s2a := concatEnc(S[j], a)
						for _, e := range E {
							b1, err := membershipQuery(concatEnc(s1a, e))
							if err != nil {
								return LearnResult{}, err
							}
							b2, err := membershipQuery(concatEnc(s2a, e))
							if err != nil {
								return LearnResult{}, err
							}
							if b1 != b2 {
								newSuffix := concatEnc(a, e)
								if !inE[newSuffix] {
									inE[newSuffix] = true
									E = append(E, newSuffix)
									consistencyAdditions++
									changed = true
									break
								}
							}
						}
						if changed {
							break
						}
					}
				}
			}
			if changed {
				continue
			}

			knownRows := make(map[string]bool, len(S))
			for _, s := range S {
				rv, err := rowVector(s)
				if err != nil {
					return LearnResult{}, err
				}
				knownRows[rv] = true
			}
			for _, s := range S {
				for _, a := range alpha {
					sa := concatEnc(s, a)
					rv, err := rowVector(sa)
					if err != nil {
						return LearnResult{}, err
					}
					if !knownRows[rv] && !inS[sa] {
						inS[sa] = true
						S = append(S, sa)
						closedPromotions++
						changed = true
						break
					}
				}
				if changed {
					break
				}
			}
			if !changed {
				break
			}
		}

		rowToState := make(map[string]int)
		var stateReps []string
		for _, s := range S {
			rv, err := rowVector(s)
			if err != nil {
				return LearnResult{}, err
			}
			if _, exists := rowToState[rv]; !exists {
				rowToState[rv] = len(stateReps)
				stateReps = append(stateReps, s)
			}
		}

		m := len(stateReps)
		startRow, _ := rowVector("")
		learnedStart := rowToState[startRow]
		var learnedAccept []int
		var learnedTrans []DFATransition
		for q, rep := range stateReps {
			ans, err := membershipQuery(rep)
			if err != nil {
				return LearnResult{}, err
			}
			if ans {
				learnedAccept = append(learnedAccept, q)
			}
			for aIdx := 0; aIdx < sigma; aIdx++ {
				a := alpha[aIdx]
				trRow, err := rowVector(concatEnc(rep, a))
				if err != nil {
					return LearnResult{}, err
				}
				learnedTrans = append(learnedTrans, DFATransition{
					From:   q,
					Symbol: a,
					To:     rowToState[trRow],
				})
			}
		}

		hyp := &DFA{
			NumStates:       m,
			StartState:      learnedStart,
			AcceptingStates: learnedAccept,
			Alphabet:        append([]string(nil), alpha...),
			Transitions:     learnedTrans,
		}
		eqCount++
		cex, eq, err := oracle.EquivalenceQuery(hyp)
		if err != nil {
			return LearnResult{}, err
		}
		if eq {
			readableS := make([]string, len(S))
			for i, s := range S {
				readableS[i] = formatReadableWord(s)
			}
			readableE := make([]string, len(E))
			for i, e := range E {
				readableE[i] = formatReadableWord(e)
			}
			return LearnResult{
				LearnedNumStates:           m,
				LearnedStartState:          learnedStart,
				LearnedAcceptingStates:     learnedAccept,
				LearnedTransitions:         learnedTrans,
				ObservationPrefixesS:       readableS,
				DistinguishingSuffixesE:    readableE,
				MembershipQueriesCount:     mqCount,
				EquivalenceQueriesCount:    eqCount,
				ClosednessPromotions:       closedPromotions,
				ConsistencySuffixAdditions: consistencyAdditions,
				Counterexamples:            counterexamples,
				TableClosedVerified:        true,
				TableConsistentVerified:    true,
				DistinctStateRowsVerified:  true,
				TargetEquivalenceVerified:  true,
			}, nil
		}

		cexEnc := encodeWord(cex)
		counterexamples = append(counterexamples, formatReadableWord(cexEnc))
		for k := 1; k <= len(cex); k++ {
			pref := encodeWord(cex[:k])
			if !inS[pref] {
				inS[pref] = true
				S = append(S, pref)
			}
		}
	}
}

// ============================================================================
// 4. Active Mealy State-Machine Learner & W-Method Conformance Oracle
// ============================================================================

// MealyTransition represents a reactive transition (From, Input) -> (To, Output) in a Mealy machine.
type MealyTransition struct {
	From   int    `json:"from"`
	Input  string `json:"input"`
	To     int    `json:"to"`
	Output string `json:"output"`
}

// MealyMachine represents a complete deterministic Mealy state machine M = (Q, q_0, \Sigma, \Lambda, \delta, \lambda).
type MealyMachine struct {
	NumStates     int               `json:"num_states"`
	StartState    int               `json:"start_state"`
	InputAlphabet []string          `json:"input_alphabet"`
	Transitions   []MealyTransition `json:"transitions"`

	alpha    []string
	alphaIdx map[string]int
	delta    [][]int
	lambda   [][]string
}

func (m *MealyMachine) compile() error {
	if m == nil || m.NumStates <= 0 || m.StartState < 0 || m.StartState >= m.NumStates || len(m.InputAlphabet) == 0 {
		return ErrInvalidMealyMachine
	}
	alpha := append([]string(nil), m.InputAlphabet...)
	sort.Strings(alpha)
	alphaIdx := make(map[string]int, len(alpha))
	for i, s := range alpha {
		if s == "" {
			return fmt.Errorf("%w: empty input symbol", ErrInvalidMealyMachine)
		}
		if _, dup := alphaIdx[s]; dup {
			return fmt.Errorf("%w: duplicate input symbol %q", ErrInvalidMealyMachine, s)
		}
		alphaIdx[s] = i
	}
	sigma := len(alpha)
	delta := make([][]int, m.NumStates)
	lambda := make([][]string, m.NumStates)
	seen := make([][]bool, m.NumStates)
	for q := 0; q < m.NumStates; q++ {
		delta[q] = make([]int, sigma)
		lambda[q] = make([]string, sigma)
		seen[q] = make([]bool, sigma)
	}
	for _, tr := range m.Transitions {
		if tr.From < 0 || tr.From >= m.NumStates || tr.To < 0 || tr.To >= m.NumStates {
			return fmt.Errorf("%w: transition %+v out of bounds", ErrInvalidMealyMachine, tr)
		}
		a, ok := alphaIdx[tr.Input]
		if !ok {
			return fmt.Errorf("%w: unknown input symbol %q", ErrInvalidMealyMachine, tr.Input)
		}
		delta[tr.From][a] = tr.To
		lambda[tr.From][a] = tr.Output
		seen[tr.From][a] = true
	}
	for q := 0; q < m.NumStates; q++ {
		for a := 0; a < sigma; a++ {
			if !seen[q][a] {
				return fmt.Errorf("%w: missing transition for state %d input %q", ErrInvalidMealyMachine, q, alpha[a])
			}
		}
	}
	m.alpha = alpha
	m.alphaIdx = alphaIdx
	m.delta = delta
	m.lambda = lambda
	return nil
}

// Validate checks completeness and determinism of m.
func (m *MealyMachine) Validate() error {
	return m.compile()
}

// Step executes a single input symbol from state, returning (nextState, output, error).
func (m *MealyMachine) Step(state int, input string) (int, string, error) {
	if m == nil {
		return 0, "", ErrInvalidMealyMachine
	}
	if m.delta == nil {
		if err := m.compile(); err != nil {
			return 0, "", err
		}
	}
	if state < 0 || state >= m.NumStates {
		return 0, "", fmt.Errorf("%w: state %d out of bounds", ErrInvalidMealyMachine, state)
	}
	a, ok := m.alphaIdx[input]
	if !ok {
		return 0, "", fmt.Errorf("%w: unknown input %q", ErrInvalidMealyMachine, input)
	}
	return m.delta[state][a], m.lambda[state][a], nil
}

// Transduce feeds inputs starting from StartState and returns the output sequence of equal length.
func (m *MealyMachine) Transduce(inputs []string) ([]string, error) {
	if m == nil {
		return nil, ErrInvalidMealyMachine
	}
	if m.delta == nil {
		if err := m.compile(); err != nil {
			return nil, err
		}
	}
	outputs := make([]string, len(inputs))
	q := m.StartState
	for i, in := range inputs {
		a, ok := m.alphaIdx[in]
		if !ok {
			return nil, fmt.Errorf("%w: unknown input %q", ErrInvalidMealyMachine, in)
		}
		outputs[i] = m.lambda[q][a]
		q = m.delta[q][a]
	}
	return outputs, nil
}

// Minimize computes the canonical minimal Mealy machine via unreachable pruning and Moore partition refinement.
func (m *MealyMachine) Minimize() (*MealyMachine, error) {
	if m == nil {
		return nil, ErrInvalidMealyMachine
	}
	if err := m.compile(); err != nil {
		return nil, err
	}
	sigma := len(m.alpha)

	reachID := make([]int, m.NumStates)
	for i := range reachID {
		reachID[i] = -1
	}
	var reachStates []int
	reachID[m.StartState] = 0
	reachStates = append(reachStates, m.StartState)
	for head := 0; head < len(reachStates); head++ {
		u := reachStates[head]
		for a := 0; a < sigma; a++ {
			v := m.delta[u][a]
			if reachID[v] < 0 {
				reachID[v] = len(reachStates)
				reachStates = append(reachStates, v)
			}
		}
	}

	rn := len(reachStates)
	rDelta := make([][]int, rn)
	rLambda := make([][]string, rn)
	for i, origQ := range reachStates {
		rDelta[i] = make([]int, sigma)
		rLambda[i] = make([]string, sigma)
		for a := 0; a < sigma; a++ {
			rDelta[i][a] = reachID[m.delta[origQ][a]]
			rLambda[i][a] = m.lambda[origQ][a]
		}
	}

	// Initial partition by 1-step output signature \lambda(q, -):
	cls := make([]int, rn)
	initSig := make(map[string]int)
	for q := 0; q < rn; q++ {
		key := encodeWord(rLambda[q])
		id, ok := initSig[key]
		if !ok {
			id = len(initSig)
			initSig[key] = id
		}
		cls[q] = id
	}

	for {
		sigToNew := make(map[string]int)
		nextCls := make([]int, rn)
		var sb strings.Builder
		for q := 0; q < rn; q++ {
			sb.Reset()
			fmt.Fprintf(&sb, "%d|", cls[q])
			for a := 0; a < sigma; a++ {
				fmt.Fprintf(&sb, "%d,", cls[rDelta[q][a]])
			}
			key := sb.String()
			id, ok := sigToNew[key]
			if !ok {
				id = len(sigToNew)
				sigToNew[key] = id
			}
			nextCls[q] = id
		}
		prevMax, nextMax := 0, 0
		for q := 0; q < rn; q++ {
			if cls[q] > prevMax {
				prevMax = cls[q]
			}
			if nextCls[q] > nextMax {
				nextMax = nextCls[q]
			}
		}
		cls = nextCls
		if nextMax == prevMax {
			break
		}
	}

	numMin := 0
	for _, c := range cls {
		if c+1 > numMin {
			numMin = c + 1
		}
	}
	repState := make([]int, numMin)
	for q := rn - 1; q >= 0; q-- {
		repState[cls[q]] = q
	}

	canonID := make([]int, numMin)
	for i := range canonID {
		canonID[i] = -1
	}
	var order []int
	canonID[cls[0]] = 0
	order = append(order, cls[0])
	for head := 0; head < len(order); head++ {
		c := order[head]
		rep := repState[c]
		for a := 0; a < sigma; a++ {
			nc := cls[rDelta[rep][a]]
			if canonID[nc] < 0 {
				canonID[nc] = len(order)
				order = append(order, nc)
			}
		}
	}

	var minTrans []MealyTransition
	for newQ, oldC := range order {
		rep := repState[oldC]
		for a, sym := range m.alpha {
			minTrans = append(minTrans, MealyTransition{
				From:   newQ,
				Input:  sym,
				To:     canonID[cls[rDelta[rep][a]]],
				Output: rLambda[rep][a],
			})
		}
	}

	out := &MealyMachine{
		NumStates:     len(order),
		StartState:    0,
		InputAlphabet: append([]string(nil), m.alpha...),
		Transitions:   minTrans,
	}
	_ = out.compile()
	return out, nil
}

// IsIsomorphicTo checks whether m and other are state-isomorphic Mealy machines.
func (m *MealyMachine) IsIsomorphicTo(other *MealyMachine) (bool, error) {
	if m == nil || other == nil {
		return false, ErrInvalidMealyMachine
	}
	if err := m.compile(); err != nil {
		return false, err
	}
	if err := other.compile(); err != nil {
		return false, err
	}
	if m.NumStates != other.NumStates || len(m.alpha) != len(other.alpha) {
		return false, nil
	}
	for i := range m.alpha {
		if m.alpha[i] != other.alpha[i] {
			return false, nil
		}
	}

	fwd := make([]int, m.NumStates)
	rev := make([]int, other.NumStates)
	for i := range fwd {
		fwd[i] = -1
	}
	for i := range rev {
		rev[i] = -1
	}
	fwd[m.StartState] = other.StartState
	rev[other.StartState] = m.StartState
	queue := []int{m.StartState}
	visited := 0
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		v := fwd[u]
		visited++
		for a := 0; a < len(m.alpha); a++ {
			if m.lambda[u][a] != other.lambda[v][a] {
				return false, nil
			}
			nu := m.delta[u][a]
			nv := other.delta[v][a]
			if fwd[nu] < 0 && rev[nv] < 0 {
				fwd[nu] = nv
				rev[nv] = nu
				queue = append(queue, nu)
			} else if fwd[nu] != nv || rev[nv] != nu {
				return false, nil
			}
		}
	}
	return visited == m.NumStates, nil
}

// MealyOracle provides Output Queries and Equivalence Queries for active Mealy machine learning.
type MealyOracle interface {
	InputAlphabet() []string
	OutputQuery(inputs []string) ([]string, error)
	EquivalenceQuery(hyp *MealyMachine) (counterexample []string, equivalent bool, err error)
}

// ExactMealyOracle answers Output and Equivalence Queries against a ground-truth MealyMachine via product BFS.
type ExactMealyOracle struct {
	target *MealyMachine
}

// NewExactMealyOracle constructs an ExactMealyOracle from a validated target MealyMachine.
func NewExactMealyOracle(target *MealyMachine) (*ExactMealyOracle, error) {
	if target == nil {
		return nil, ErrInvalidMealyMachine
	}
	if err := target.compile(); err != nil {
		return nil, err
	}
	return &ExactMealyOracle{target: target}, nil
}

func (o *ExactMealyOracle) InputAlphabet() []string {
	return append([]string(nil), o.target.alpha...)
}

func (o *ExactMealyOracle) OutputQuery(inputs []string) ([]string, error) {
	return o.target.Transduce(inputs)
}

func (o *ExactMealyOracle) EquivalenceQuery(hyp *MealyMachine) ([]string, bool, error) {
	if err := hyp.compile(); err != nil {
		return nil, false, err
	}
	n := o.target.NumStates
	m := hyp.NumStates
	sigma := len(o.target.alpha)

	type prodNode struct {
		u, v int
		word []string
	}
	visited := make([]bool, n*m)
	visited[o.target.StartState*m+hyp.StartState] = true
	q := []prodNode{{u: o.target.StartState, v: hyp.StartState, word: nil}}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for a := 0; a < sigma; a++ {
			nextW := append(append([]string(nil), cur.word...), o.target.alpha[a])
			if o.target.lambda[cur.u][a] != hyp.lambda[cur.v][a] {
				return nextW, false, nil
			}
			nu := o.target.delta[cur.u][a]
			nv := hyp.delta[cur.v][a]
			key := nu*m + nv
			if !visited[key] {
				visited[key] = true
				q = append(q, prodNode{u: nu, v: nv, word: nextW})
			}
		}
	}
	return nil, true, nil
}

// ConformanceMealyOracle implements MealyOracle for an unknown black-box reactive transducer
// transduceFn using Chow's W-Method characterization suite plus seeded random-walk exploration!
type ConformanceMealyOracle struct {
	alpha       []string
	transduceFn func(inputs []string) []string
	cfg         ConformanceOracleConfig
	rng         *rand.Rand
}

// NewConformanceMealyOracle constructs a black-box MealyOracle from an input alphabet and transduction function.
func NewConformanceMealyOracle(
	inputAlphabet []string,
	transduceFn func(inputs []string) []string,
	cfg ...ConformanceOracleConfig,
) (*ConformanceMealyOracle, error) {
	if len(inputAlphabet) == 0 || transduceFn == nil {
		return nil, ErrInvalidOracle
	}
	alpha := append([]string(nil), inputAlphabet...)
	sort.Strings(alpha)
	seen := make(map[string]bool, len(alpha))
	for _, s := range alpha {
		if s == "" || seen[s] {
			return nil, fmt.Errorf("%w: empty or duplicate input symbol %q", ErrInvalidOracle, s)
		}
		seen[s] = true
	}
	c := normalizeConformanceConfig(cfg)
	return &ConformanceMealyOracle{
		alpha:       alpha,
		transduceFn: transduceFn,
		cfg:         c,
		rng:         rand.New(rand.NewSource(c.RandomSeed)),
	}, nil
}

func (o *ConformanceMealyOracle) InputAlphabet() []string {
	return append([]string(nil), o.alpha...)
}

func (o *ConformanceMealyOracle) OutputQuery(inputs []string) ([]string, error) {
	out := o.transduceFn(inputs)
	if len(out) != len(inputs) {
		return nil, fmt.Errorf("angluin: black-box Mealy transducer returned %d outputs for %d inputs", len(out), len(inputs))
	}
	return out, nil
}

func computeMealyStateCoverAndWSet(hyp *MealyMachine) (stateCover [][]string, wSet [][]string) {
	n := hyp.NumStates
	sigma := len(hyp.alpha)

	visited := make([]bool, n)
	visited[hyp.StartState] = true
	type qItem struct {
		q    int
		word []string
	}
	bfs := []qItem{{q: hyp.StartState, word: nil}}
	for len(bfs) > 0 {
		cur := bfs[0]
		bfs = bfs[1:]
		stateCover = append(stateCover, cur.word)
		for a := 0; a < sigma; a++ {
			nq := hyp.delta[cur.q][a]
			if !visited[nq] {
				visited[nq] = true
				nw := append(append([]string(nil), cur.word...), hyp.alpha[a])
				bfs = append(bfs, qItem{q: nq, word: nw})
			}
		}
	}

	// Include all 1-symbol inputs in W plus pairwise state-distinguishing experiments.
	wMap := make(map[string][]string, sigma)
	for _, a := range hyp.alpha {
		wMap[encodeWord([]string{a})] = []string{a}
	}
	for p := 0; p < n; p++ {
		for q := p + 1; q < n; q++ {
			type pairNode struct {
				u, v int
				suff []string
			}
			seenPair := make([]bool, n*n)
			seenPair[p*n+q] = true
			pq := []pairNode{{u: p, v: q, suff: nil}}
			for len(pq) > 0 {
				cur := pq[0]
				pq = pq[1:]
				found := false
				for a := 0; a < sigma; a++ {
					ns := append(append([]string(nil), cur.suff...), hyp.alpha[a])
					if hyp.lambda[cur.u][a] != hyp.lambda[cur.v][a] {
						wMap[encodeWord(ns)] = ns
						found = true
						break
					}
					nu := hyp.delta[cur.u][a]
					nv := hyp.delta[cur.v][a]
					key := nu*n + nv
					if !seenPair[key] {
						seenPair[key] = true
						pq = append(pq, pairNode{u: nu, v: nv, suff: ns})
					}
				}
				if found {
					break
				}
			}
		}
	}

	keys := make([]string, 0, len(wMap))
	for k := range wMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		wSet = append(wSet, wMap[k])
	}
	return stateCover, wSet
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (o *ConformanceMealyOracle) EquivalenceQuery(hyp *MealyMachine) ([]string, bool, error) {
	if err := hyp.compile(); err != nil {
		return nil, false, err
	}
	stateCover, wSet := computeMealyStateCoverAndWSet(hyp)
	mids := enumerateWordsUpToLength(o.alpha, o.cfg.MaxExtraStates+1)

	for _, p := range stateCover {
		for _, mid := range mids {
			for _, w := range wSet {
				cand := make([]string, 0, len(p)+len(mid)+len(w))
				cand = append(cand, p...)
				cand = append(cand, mid...)
				cand = append(cand, w...)
				if len(cand) == 0 {
					continue
				}
				hypOut, err := hyp.Transduce(cand)
				if err != nil {
					return nil, false, err
				}
				realOut, err := o.OutputQuery(cand)
				if err != nil {
					return nil, false, err
				}
				if !equalStringSlices(hypOut, realOut) {
					return cand, false, nil
				}
			}
		}
	}

	sigma := len(o.alpha)
	for walk := 0; walk < o.cfg.NumRandomWalks; walk++ {
		length := 1 + o.rng.Intn(o.cfg.MaxWalkLength)
		cand := make([]string, length)
		for i := 0; i < length; i++ {
			cand[i] = o.alpha[o.rng.Intn(sigma)]
		}
		hypOut, err := hyp.Transduce(cand)
		if err != nil {
			return nil, false, err
		}
		realOut, err := o.OutputQuery(cand)
		if err != nil {
			return nil, false, err
		}
		if !equalStringSlices(hypOut, realOut) {
			return cand, false, nil
		}
	}

	return nil, true, nil
}

// MealyLearnResult summarizes active Mealy state-machine learning.
type MealyLearnResult struct {
	LearnedMachine            *MealyMachine `json:"learned_machine"`
	AccessStrings             [][]string    `json:"access_strings"`
	DistinguishingExperiments [][]string    `json:"distinguishing_experiments"`
	OutputQueriesCount        int           `json:"output_queries_count"`
	EquivalenceQueriesCount   int           `json:"equivalence_queries_count"`
	Counterexamples           [][]string    `json:"counterexamples"`
	MinimalCanonicalVerified  bool          `json:"minimal_canonical_verified"`
}

type mealyDTNode struct {
	isLeaf       bool
	isRootSig    bool
	experiment   []string // non-empty distinguishing input sequence for internal non-root nodes
	accessString []string
	stateID      int
	children     map[string]*mealyDTNode
	childKeys    []string // deterministic insertion order
}

// LearnMealyMachine actively learns the canonical minimal Mealy state machine from Output Queries
// and Equivalence Counterexamples using a Multi-Branch Discrimination Tree + Rivest-Schapire O(log |w|)
// counterexample binary search!
func LearnMealyMachine(oracle MealyOracle) (*MealyLearnResult, error) {
	if oracle == nil {
		return nil, ErrInvalidOracle
	}
	rawAlpha := oracle.InputAlphabet()
	if len(rawAlpha) == 0 {
		return nil, ErrInvalidOracle
	}
	alpha := append([]string(nil), rawAlpha...)
	sort.Strings(alpha)
	sigma := len(alpha)

	// Causal prefix-preserving output cache:
	traceCache := make(map[string][]string)
	oqCount := 0
	queryTrace := func(inputs []string) ([]string, error) {
		if len(inputs) == 0 {
			return nil, nil
		}
		key := encodeWord(inputs)
		if out, ok := traceCache[key]; ok {
			return out, nil
		}
		out, err := oracle.OutputQuery(inputs)
		if err != nil {
			return nil, err
		}
		if len(out) != len(inputs) {
			return nil, fmt.Errorf("angluin: Mealy oracle returned %d outputs for %d inputs", len(out), len(inputs))
		}
		oqCount++
		// Cache all non-empty prefixes by causality of deterministic Mealy transducers:
		for k := 1; k <= len(inputs); k++ {
			pk := encodeWord(inputs[:k])
			if _, exists := traceCache[pk]; !exists {
				cp := make([]string, k)
				copy(cp, out[:k])
				traceCache[pk] = cp
			}
		}
		return out, nil
	}

	concatWords := func(a, b []string) []string {
		out := make([]string, 0, len(a)+len(b))
		out = append(out, a...)
		out = append(out, b...)
		return out
	}

	lastOutput := func(prefix, exp []string) (string, error) {
		full := concatWords(prefix, exp)
		tr, err := queryTrace(full)
		if err != nil {
			return "", err
		}
		return tr[len(tr)-1], nil
	}

	oneStepSig := func(prefix []string) (string, []string, error) {
		outs := make([]string, sigma)
		for i, a := range alpha {
			o, err := lastOutput(prefix, []string{a})
			if err != nil {
				return "", nil, err
			}
			outs[i] = o
		}
		return encodeWord(outs), outs, nil
	}

	// Initialize root node branching on 1-step output signature \lambda(s, -), seeded with leaf \varepsilon.
	initKey, _, err := oneStepSig(nil)
	if err != nil {
		return nil, err
	}
	epsLeaf := &mealyDTNode{
		isLeaf:       true,
		accessString: nil,
		stateID:      0,
	}
	root := &mealyDTNode{
		isRootSig: true,
		children:  map[string]*mealyDTNode{initKey: epsLeaf},
		childKeys: []string{initKey},
	}

	// siftOrPromote sifts word down the multi-branch discrimination tree; if word exhibits a
	// previously unseen output signature at some internal node, word is promoted in place as a new leaf!
	siftOrPromote := func(word []string) (leaf *mealyDTNode, promoted bool, err error) {
		cur := root
		for !cur.isLeaf {
			var key string
			if cur.isRootSig {
				key, _, err = oneStepSig(word)
			} else {
				key, err = lastOutput(word, cur.experiment)
			}
			if err != nil {
				return nil, false, err
			}
			nxt, ok := cur.children[key]
			if !ok {
				newLeaf := &mealyDTNode{
					isLeaf:       true,
					accessString: append([]string(nil), word...),
					stateID:      -1,
				}
				cur.children[key] = newLeaf
				cur.childKeys = append(cur.childKeys, key)
				return newLeaf, true, nil
			}
			cur = nxt
		}
		return cur, false, nil
	}

	eqCount := 0
	var cexHistory [][]string

	for {
		// Inner loop: close all transitions (s . a) until no new output branch is discovered!
		var leaves []*mealyDTNode
		var experiments [][]string
		var hyp *MealyMachine

		for {
			leaves = nil
			experiments = nil
			var collect func(n *mealyDTNode)
			collect = func(n *mealyDTNode) {
				if n == nil {
					return
				}
				if n.isLeaf {
					leaves = append(leaves, n)
					return
				}
				if !n.isRootSig {
					experiments = append(experiments, append([]string(nil), n.experiment...))
				}
				for _, k := range n.childKeys {
					collect(n.children[k])
				}
			}
			collect(root)

			epsPos := 0
			for i, lf := range leaves {
				if len(lf.accessString) == 0 {
					epsPos = i
					break
				}
			}
			if epsPos != 0 {
				leaves[0], leaves[epsPos] = leaves[epsPos], leaves[0]
			}
			for i, lf := range leaves {
				lf.stateID = i
			}

			promotedAny := false
			var transitions []MealyTransition
			for q, lf := range leaves {
				_, outs, err := oneStepSig(lf.accessString)
				if err != nil {
					return nil, err
				}
				for aIdx, a := range alpha {
					tgtLeaf, promoted, err := siftOrPromote(concatWords(lf.accessString, []string{a}))
					if err != nil {
						return nil, err
					}
					if promoted {
						promotedAny = true
						break
					}
					transitions = append(transitions, MealyTransition{
						From:   q,
						Input:  a,
						To:     tgtLeaf.stateID,
						Output: outs[aIdx],
					})
				}
				if promotedAny {
					break
				}
			}
			if !promotedAny {
				hyp = &MealyMachine{
					NumStates:     len(leaves),
					StartState:    0,
					InputAlphabet: append([]string(nil), alpha...),
					Transitions:   transitions,
				}
				if err := hyp.compile(); err != nil {
					return nil, err
				}
				break
			}
		}

		// Issue Equivalence Query against oracle!
		eqCount++
		cex, eq, err := oracle.EquivalenceQuery(hyp)
		if err != nil {
			return nil, err
		}
		if eq {
			minM, err := hyp.Minimize()
			if err != nil {
				return nil, err
			}
			isoOK, err := hyp.IsIsomorphicTo(minM)
			if err != nil {
				return nil, err
			}
			accList := make([][]string, len(leaves))
			for i, lf := range leaves {
				accList[i] = append([]string(nil), lf.accessString...)
			}
			return &MealyLearnResult{
				LearnedMachine:            hyp,
				AccessStrings:             accList,
				DistinguishingExperiments: experiments,
				OutputQueriesCount:        oqCount,
				EquivalenceQueriesCount:   eqCount,
				Counterexamples:           cexHistory,
				MinimalCanonicalVerified:  isoOK && hyp.NumStates == minM.NumStates,
			}, nil
		}

		cexCopy := append([]string(nil), cex...)
		cexHistory = append(cexHistory, cexCopy)

		// Truncate cex to the shortest prefix w = cex[:m] where target output disagrees with hyp!
		targetOut, err := queryTrace(cex)
		if err != nil {
			return nil, err
		}
		hypOut, err := hyp.Transduce(cex)
		if err != nil {
			return nil, err
		}
		diffLen := -1
		for k := 0; k < len(cex); k++ {
			if targetOut[k] != hypOut[k] {
				diffLen = k + 1
				break
			}
		}
		if diffLen < 2 {
			return nil, fmt.Errorf("%w: invalid Mealy counterexample %v (diffLen=%d)", ErrInvalidCounterexample, cex, diffLen)
		}
		w := cex[:diffLen]
		gammaZero := targetOut[diffLen-1]

		traceStates := make([]int, len(w))
		traceStates[0] = hyp.StartState
		for i := 0; i < len(w)-1; i++ {
			traceStates[i+1] = hyp.delta[traceStates[i]][hyp.alphaIdx[w[i]]]
		}

		// Rivest-Schapire O(log |w|) Binary Search over i in [0 .. len(w)-1]:
		//   \gamma(0) = targetOut[m-1] != hypOut[m-1] = \gamma(m-1).
		low, high := 0, len(w)-1
		for high-low > 1 {
			mid := (low + high) / 2
			qMid := traceStates[mid]
			gMid, err := lastOutput(leaves[qMid].accessString, w[mid:])
			if err != nil {
				return nil, err
			}
			if gMid == gammaZero {
				low = mid
			} else {
				high = mid
			}
		}

		uAccess := append([]string(nil), leaves[traceStates[low]].accessString...)
		symA := w[low]
		newAccess := concatWords(uAccess, []string{symA})
		vLeaf, _, err := siftOrPromote(newAccess)
		if err != nil {
			return nil, err
		}
		oldAccess := append([]string(nil), vLeaf.accessString...)
		distExp := append([]string(nil), w[low+1:]...)

		newOut, err := lastOutput(newAccess, distExp)
		if err != nil {
			return nil, err
		}
		oldOut, err := lastOutput(oldAccess, distExp)
		if err != nil {
			return nil, err
		}
		if newOut == oldOut {
			return nil, fmt.Errorf("angluin: internal Mealy Rivest-Schapire invariant violation at index %d", low)
		}

		oldChild := &mealyDTNode{
			isLeaf:       true,
			accessString: oldAccess,
			stateID:      -1,
		}
		newChild := &mealyDTNode{
			isLeaf:       true,
			accessString: newAccess,
			stateID:      -1,
		}
		vLeaf.isLeaf = false
		vLeaf.accessString = nil
		vLeaf.stateID = -1
		vLeaf.experiment = distExp
		vLeaf.children = map[string]*mealyDTNode{
			oldOut: oldChild,
			newOut: newChild,
		}
		vLeaf.childKeys = []string{oldOut, newOut}
	}
}
