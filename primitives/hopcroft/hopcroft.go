package hopcroft

import (
	"fmt"
	"sort"
)

// Transition represents a deterministic transition (FromState, Symbol) -> ToState.
type Transition struct {
	From   int    `json:"from"`
	Symbol string `json:"symbol"`
	To     int    `json:"to"`
}

// MinimizeRequest specifies a Deterministic Finite Automaton (DFA) to minimize via Hopcroft's algorithm.
type MinimizeRequest struct {
	NumStates       int          `json:"num_states"`
	StartState      int          `json:"start_state"`
	AcceptingStates []int        `json:"accepting_states"`
	Alphabet        []string     `json:"alphabet"`
	Transitions     []Transition `json:"transitions"`
}

// DistinguishingWitness proves that two quotient states Q1 and Q2 are Myhill-Nerode inequivalent.
type DistinguishingWitness struct {
	StateA  int      `json:"state_a"`
	StateB  int      `json:"state_b"`
	Witness []string `json:"witness"`
}

// MinimizeResult reports the minimized canonical quotient DFA, partition refinement telemetry,
// Myhill-Nerode equivalence classes, and formal language equivalence verifications.
type MinimizeResult struct {
	OriginalNumStates               int                     `json:"original_num_states"`
	ReachableNumStates              int                     `json:"reachable_num_states"`
	UnreachableStatesRemoved        int                     `json:"unreachable_states_removed"`
	MinimizedNumStates              int                     `json:"minimized_num_states"`
	MinimizedStartState             int                     `json:"minimized_start_state"`
	MinimizedAcceptingStates        []int                   `json:"minimized_accepting_states"`
	MinimizedTransitions            []Transition            `json:"minimized_transitions"`
	EquivalenceClasses              [][]int                 `json:"equivalence_classes"`
	RefinementSplitsExecuted        int                     `json:"refinement_splits_executed"`
	DistinguishingWitnesses         []DistinguishingWitness `json:"distinguishing_witnesses"`
	PairwiseDistinguishableVerified bool                    `json:"pairwise_distinguishable_verified"`
	LanguageEquivalenceVerified     bool                    `json:"language_equivalence_verified"`
}

// MinimizeDFA executes Hopcroft's O(|Sigma| N log N) partition refinement algorithm to compute
// the unique (up to isomorphism) minimal Myhill-Nerode quotient DFA.
func MinimizeDFA(req MinimizeRequest) (MinimizeResult, error) {
	n := req.NumStates
	if n <= 0 {
		return MinimizeResult{}, fmt.Errorf("hopcroft: num_states must be >= 1")
	}
	if req.StartState < 0 || req.StartState >= n {
		return MinimizeResult{}, fmt.Errorf("hopcroft: start_state %d out of range [0, %d)", req.StartState, n)
	}
	if len(req.Alphabet) == 0 {
		return MinimizeResult{}, fmt.Errorf("hopcroft: alphabet must be non-empty")
	}

	alpha := append([]string(nil), req.Alphabet...)
	sort.Strings(alpha)
	alphaIdx := make(map[string]int, len(alpha))
	for i, sym := range alpha {
		alphaIdx[sym] = i
	}
	sigma := len(alpha)

	origDelta := make([][]int, n)
	for s := 0; s < n; s++ {
		origDelta[s] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			origDelta[s][a] = -1
		}
	}
	for _, tr := range req.Transitions {
		if tr.From < 0 || tr.From >= n || tr.To < 0 || tr.To >= n {
			return MinimizeResult{}, fmt.Errorf("hopcroft: transition %+v out of bounds", tr)
		}
		a, ok := alphaIdx[tr.Symbol]
		if !ok {
			return MinimizeResult{}, fmt.Errorf("hopcroft: symbol %q not in alphabet", tr.Symbol)
		}
		origDelta[tr.From][a] = tr.To
	}
	for s := 0; s < n; s++ {
		for a := 0; a < sigma; a++ {
			if origDelta[s][a] < 0 {
				return MinimizeResult{}, fmt.Errorf("hopcroft: incomplete DFA transition for state %d symbol %q", s, alpha[a])
			}
		}
	}

	origAccept := make([]bool, n)
	for _, f := range req.AcceptingStates {
		if f < 0 || f >= n {
			return MinimizeResult{}, fmt.Errorf("hopcroft: accepting state %d out of bounds", f)
		}
		origAccept[f] = true
	}

	// Step 1: BFS from StartState to prune unreachable states.
	reachable := make([]bool, n)
	queue := []int{req.StartState}
	reachable[req.StartState] = true
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for a := 0; a < sigma; a++ {
			v := origDelta[u][a]
			if !reachable[v] {
				reachable[v] = true
				queue = append(queue, v)
			}
		}
	}

	var reachStates []int
	for s := 0; s < n; s++ {
		if reachable[s] {
			reachStates = append(reachStates, s)
		}
	}
	rCount := len(reachStates)

	// Step 2: Initialize partition P = {F_reach, Q_reach \ F_reach} (non-empty blocks only)
	var blocks [][]int
	var accBlock, nonAccBlock []int
	for _, s := range reachStates {
		if origAccept[s] {
			accBlock = append(accBlock, s)
		} else {
			nonAccBlock = append(nonAccBlock, s)
		}
	}
	if len(accBlock) > 0 {
		blocks = append(blocks, accBlock)
	}
	if len(nonAccBlock) > 0 {
		blocks = append(blocks, nonAccBlock)
	}

	// Worklist W holds splitter sets (each splitter is a sorted slice of states)
	var worklist [][]int
	if len(blocks) == 2 {
		if len(blocks[0]) <= len(blocks[1]) {
			worklist = append(worklist, append([]int(nil), blocks[0]...))
		} else {
			worklist = append(worklist, append([]int(nil), blocks[1]...))
		}
	} else if len(blocks) == 1 {
		worklist = append(worklist, append([]int(nil), blocks[0]...))
	}

	splitsExecuted := 0
	for len(worklist) > 0 {
		splitter := worklist[0]
		worklist = worklist[1:]
		inSplitter := make([]bool, n)
		for _, s := range splitter {
			inSplitter[s] = true
		}

		for a := 0; a < sigma; a++ {
			// X = { s in reachStates | delta(s, a) in splitter }
			inX := make([]bool, n)
			xCount := 0
			for _, s := range reachStates {
				if inSplitter[origDelta[s][a]] {
					inX[s] = true
					xCount++
				}
			}
			if xCount == 0 {
				continue
			}

			var nextBlocks [][]int
			for _, Y := range blocks {
				var inter, diff []int
				for _, s := range Y {
					if inX[s] {
						inter = append(inter, s)
					} else {
						diff = append(diff, s)
					}
				}
				if len(inter) > 0 && len(diff) > 0 {
					splitsExecuted++
					nextBlocks = append(nextBlocks, inter, diff)
					// Check if Y is already in worklist
					replaced := false
					for wi := range worklist {
						if sameIntSlice(worklist[wi], Y) {
							worklist[wi] = inter
							worklist = append(worklist, diff)
							replaced = true
							break
						}
					}
					if !replaced {
						// Hopcroft's smaller-half rule: push the smaller block
						if len(inter) <= len(diff) {
							worklist = append(worklist, inter)
						} else {
							worklist = append(worklist, diff)
						}
					}
				} else {
					nextBlocks = append(nextBlocks, Y)
				}
			}
			blocks = nextBlocks
		}
	}

	// Canonicalize block ordering: block containing StartState is 0, then sorted by minimum element
	for i := range blocks {
		sort.Ints(blocks[i])
	}
	sort.Slice(blocks, func(i, j int) bool {
		hasStartI := containsInt(blocks[i], req.StartState)
		hasStartJ := containsInt(blocks[j], req.StartState)
		if hasStartI != hasStartJ {
			return hasStartI
		}
		return blocks[i][0] < blocks[j][0]
	})

	stateToClass := make([]int, n)
	for i := range stateToClass {
		stateToClass[i] = -1
	}
	for cid, blk := range blocks {
		for _, s := range blk {
			stateToClass[s] = cid
		}
	}

	m := len(blocks)
	minStart := stateToClass[req.StartState]
	var minAccept []int
	minAcceptBool := make([]bool, m)
	var minTransitions []Transition
	minDelta := make([][]int, m)
	for cid, blk := range blocks {
		rep := blk[0]
		if origAccept[rep] {
			minAccept = append(minAccept, cid)
			minAcceptBool[cid] = true
		}
		minDelta[cid] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			targetCid := stateToClass[origDelta[rep][a]]
			minDelta[cid][a] = targetCid
			minTransitions = append(minTransitions, Transition{
				From:   cid,
				Symbol: alpha[a],
				To:     targetCid,
			})
		}
	}

	// Verify 1: Every pair of distinct quotient states (p, q) is pairwise distinguishable
	// via BFS over product state pairs (p, q) in the minimized DFA.
	var witnesses []DistinguishingWitness
	pairwiseOK := true
	for p := 0; p < m; p++ {
		for q := p + 1; q < m; q++ {
			w, ok := findDistinguishingWord(p, q, m, sigma, alpha, minDelta, minAcceptBool)
			if !ok {
				pairwiseOK = false
			} else {
				witnesses = append(witnesses, DistinguishingWitness{
					StateA:  p,
					StateB:  q,
					Witness: w,
				})
			}
		}
	}

	// Verify 2: Symmetric-difference product automaton between Original DFA and Minimized DFA accepts empty language
	langEqOK := verifyProductLanguageEquivalence(n, m, sigma, req.StartState, minStart, origDelta, minDelta, origAccept, minAcceptBool)

	return MinimizeResult{
		OriginalNumStates:               n,
		ReachableNumStates:              rCount,
		UnreachableStatesRemoved:        n - rCount,
		MinimizedNumStates:              m,
		MinimizedStartState:             minStart,
		MinimizedAcceptingStates:        minAccept,
		MinimizedTransitions:            minTransitions,
		EquivalenceClasses:              blocks,
		RefinementSplitsExecuted:        splitsExecuted,
		DistinguishingWitnesses:         witnesses,
		PairwiseDistinguishableVerified: pairwiseOK,
		LanguageEquivalenceVerified:     langEqOK,
	}, nil
}

func sameIntSlice(a, b []int) bool {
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

func containsInt(a []int, x int) bool {
	for _, v := range a {
		if v == x {
			return true
		}
	}
	return false
}

func findDistinguishingWord(p, q, m, sigma int, alpha []string, delta [][]int, accept []bool) ([]string, bool) {
	if accept[p] != accept[q] {
		return []string{}, true
	}
	type pairNode struct {
		u, v int
		word []string
	}
	visited := make([]bool, m*m)
	visited[p*m+q] = true
	queue := []pairNode{{u: p, v: q, word: nil}}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for a := 0; a < sigma; a++ {
			nu := delta[curr.u][a]
			nv := delta[curr.v][a]
			nextWord := append(append([]string(nil), curr.word...), alpha[a])
			if accept[nu] != accept[nv] {
				return nextWord, true
			}
			key := nu*m + nv
			if !visited[key] {
				visited[key] = true
				queue = append(queue, pairNode{u: nu, v: nv, word: nextWord})
			}
		}
	}
	return nil, false
}

func verifyProductLanguageEquivalence(n, m, sigma, startOrig, startMin int, origDelta, minDelta [][]int, origAccept, minAccept []bool) bool {
	visited := make([]bool, n*m)
	startKey := startOrig*m + startMin
	visited[startKey] = true
	queue := [][2]int{{startOrig, startMin}}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		u, v := curr[0], curr[1]
		if origAccept[u] != minAccept[v] {
			return false
		}
		for a := 0; a < sigma; a++ {
			nu := origDelta[u][a]
			nv := minDelta[v][a]
			key := nu*m + nv
			if !visited[key] {
				visited[key] = true
				queue = append(queue, [2]int{nu, nv})
			}
		}
	}
	return true
}
