package automata

import (
	"fmt"
	"sort"
)

// HopcroftTransition represents a deterministic transition (From, Symbol) -> To.
type HopcroftTransition struct {
	From   int    `json:"from"`
	Symbol string `json:"symbol"`
	To     int    `json:"to"`
}

// AutomataHopcroftMinimizationReport summarizes Hopcroft's O(|Sigma| N log N) DFA state minimization.
type AutomataHopcroftMinimizationReport struct {
	OriginalNumStates               int                  `json:"original_num_states"`
	ReachableNumStates              int                  `json:"reachable_num_states"`
	UnreachableStatesRemoved        int                  `json:"unreachable_states_removed"`
	MinimizedNumStates              int                  `json:"minimized_num_states"`
	MinimizedStartState             int                  `json:"minimized_start_state"`
	MinimizedAcceptingStates        []int                `json:"minimized_accepting_states"`
	MinimizedTransitions            []HopcroftTransition `json:"minimized_transitions"`
	EquivalenceClasses              [][]int              `json:"equivalence_classes"`
	RefinementSplitsExecuted        int                  `json:"refinement_splits_executed"`
	PairwiseDistinguishableVerified bool                 `json:"pairwise_distinguishable_verified"`
	LanguageEquivalenceVerified     bool                 `json:"language_equivalence_verified"`
}

// MinimizeDFAHopcroft executes John Hopcroft's O(|Sigma| N log N) smaller-half partition refinement
// inside primitives/automata and verifies Myhill-Nerode pairwise distinguishability and language equivalence.
func MinimizeDFAHopcroft(numStates, startState int, acceptingStates []int, alphabet []string, transitions []HopcroftTransition) (AutomataHopcroftMinimizationReport, error) {
	if numStates <= 0 || startState < 0 || startState >= numStates || len(alphabet) == 0 {
		return AutomataHopcroftMinimizationReport{}, fmt.Errorf("automata: invalid DFA specification")
	}

	alpha := append([]string(nil), alphabet...)
	sort.Strings(alpha)
	alphaIdx := make(map[string]int, len(alpha))
	for i, s := range alpha {
		alphaIdx[s] = i
	}
	sigma := len(alpha)

	origDelta := make([][]int, numStates)
	for s := 0; s < numStates; s++ {
		origDelta[s] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			origDelta[s][a] = -1
		}
	}
	for _, tr := range transitions {
		if tr.From < 0 || tr.From >= numStates || tr.To < 0 || tr.To >= numStates {
			return AutomataHopcroftMinimizationReport{}, fmt.Errorf("automata: transition %+v out of bounds", tr)
		}
		a, ok := alphaIdx[tr.Symbol]
		if !ok {
			return AutomataHopcroftMinimizationReport{}, fmt.Errorf("automata: unknown symbol %q", tr.Symbol)
		}
		origDelta[tr.From][a] = tr.To
	}
	for s := 0; s < numStates; s++ {
		for a := 0; a < sigma; a++ {
			if origDelta[s][a] < 0 {
				return AutomataHopcroftMinimizationReport{}, fmt.Errorf("automata: incomplete transition for state %d symbol %q", s, alpha[a])
			}
		}
	}

	origAccept := make([]bool, numStates)
	for _, f := range acceptingStates {
		if f < 0 || f >= numStates {
			return AutomataHopcroftMinimizationReport{}, fmt.Errorf("automata: accepting state %d out of bounds", f)
		}
		origAccept[f] = true
	}

	// Prune unreachable states
	reachable := make([]bool, numStates)
	q := []int{startState}
	reachable[startState] = true
	for len(q) > 0 {
		u := q[0]
		q = q[1:]
		for a := 0; a < sigma; a++ {
			v := origDelta[u][a]
			if !reachable[v] {
				reachable[v] = true
				q = append(q, v)
			}
		}
	}
	var reachStates []int
	for s := 0; s < numStates; s++ {
		if reachable[s] {
			reachStates = append(reachStates, s)
		}
	}

	var blocks [][]int
	var accB, nonAccB []int
	for _, s := range reachStates {
		if origAccept[s] {
			accB = append(accB, s)
		} else {
			nonAccB = append(nonAccB, s)
		}
	}
	if len(accB) > 0 {
		blocks = append(blocks, accB)
	}
	if len(nonAccB) > 0 {
		blocks = append(blocks, nonAccB)
	}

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

	splits := 0
	for len(worklist) > 0 {
		splitter := worklist[0]
		worklist = worklist[1:]
		inSp := make([]bool, numStates)
		for _, s := range splitter {
			inSp[s] = true
		}

		for a := 0; a < sigma; a++ {
			inX := make([]bool, numStates)
			xCount := 0
			for _, s := range reachStates {
				if inSp[origDelta[s][a]] {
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
					splits++
					nextBlocks = append(nextBlocks, inter, diff)
					replaced := false
					for wi := range worklist {
						if len(worklist[wi]) == len(Y) {
							eq := true
							for k := range Y {
								if worklist[wi][k] != Y[k] {
									eq = false
									break
								}
							}
							if eq {
								worklist[wi] = inter
								worklist = append(worklist, diff)
								replaced = true
								break
							}
						}
					}
					if !replaced {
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

	for i := range blocks {
		sort.Ints(blocks[i])
	}
	sort.Slice(blocks, func(i, j int) bool {
		hasI := false
		for _, v := range blocks[i] {
			if v == startState {
				hasI = true
			}
		}
		hasJ := false
		for _, v := range blocks[j] {
			if v == startState {
				hasJ = true
			}
		}
		if hasI != hasJ {
			return hasI
		}
		return blocks[i][0] < blocks[j][0]
	})

	stateToClass := make([]int, numStates)
	for cid, blk := range blocks {
		for _, s := range blk {
			stateToClass[s] = cid
		}
	}

	m := len(blocks)
	minStart := stateToClass[startState]
	var minAccept []int
	minAcceptBool := make([]bool, m)
	var minTrans []HopcroftTransition
	minDelta := make([][]int, m)
	for cid, blk := range blocks {
		rep := blk[0]
		if origAccept[rep] {
			minAccept = append(minAccept, cid)
			minAcceptBool[cid] = true
		}
		minDelta[cid] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			target := stateToClass[origDelta[rep][a]]
			minDelta[cid][a] = target
			minTrans = append(minTrans, HopcroftTransition{
				From:   cid,
				Symbol: alpha[a],
				To:     target,
			})
		}
	}

	pairwiseOK := true
	for p := 0; p < m; p++ {
		for q2 := p + 1; q2 < m; q2++ {
			if !automataPairsDistinguishable(p, q2, m, sigma, minDelta, minAcceptBool) {
				pairwiseOK = false
			}
		}
	}

	langEqOK := automataVerifyProductEquiv(numStates, m, sigma, startState, minStart, origDelta, minDelta, origAccept, minAcceptBool)

	return AutomataHopcroftMinimizationReport{
		OriginalNumStates:               numStates,
		ReachableNumStates:              len(reachStates),
		UnreachableStatesRemoved:        numStates - len(reachStates),
		MinimizedNumStates:              m,
		MinimizedStartState:             minStart,
		MinimizedAcceptingStates:        minAccept,
		MinimizedTransitions:            minTrans,
		EquivalenceClasses:              blocks,
		RefinementSplitsExecuted:        splits,
		PairwiseDistinguishableVerified: pairwiseOK,
		LanguageEquivalenceVerified:     langEqOK,
	}, nil
}

func automataPairsDistinguishable(p, q, m, sigma int, delta [][]int, accept []bool) bool {
	if accept[p] != accept[q] {
		return true
	}
	visited := make([]bool, m*m)
	visited[p*m+q] = true
	queue := [][2]int{{p, q}}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for a := 0; a < sigma; a++ {
			nu := delta[curr[0]][a]
			nv := delta[curr[1]][a]
			if accept[nu] != accept[nv] {
				return true
			}
			key := nu*m + nv
			if !visited[key] {
				visited[key] = true
				queue = append(queue, [2]int{nu, nv})
			}
		}
	}
	return false
}

func automataVerifyProductEquiv(n, m, sigma, sOrig, sMin int, origDelta, minDelta [][]int, origAccept, minAccept []bool) bool {
	visited := make([]bool, n*m)
	visited[sOrig*m+sMin] = true
	queue := [][2]int{{sOrig, sMin}}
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
