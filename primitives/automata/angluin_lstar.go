package automata

import (
	"fmt"
	"sort"
	"strings"
)

// AngluinTransition represents a DFA transition (From, Symbol) -> To.
type AngluinTransition struct {
	From   int    `json:"from"`
	Symbol string `json:"symbol"`
	To     int    `json:"to"`
}

// AutomataAngluinLStarReport summarizes Dana Angluin's L* active automaton learning in primitives/automata.
type AutomataAngluinLStarReport struct {
	LearnedNumStates        int                 `json:"learned_num_states"`
	LearnedStartState       int                 `json:"learned_start_state"`
	LearnedAcceptingStates  []int               `json:"learned_accepting_states"`
	LearnedTransitions      []AngluinTransition `json:"learned_transitions"`
	MembershipQueriesCount  int                 `json:"membership_queries_count"`
	EquivalenceQueriesCount int                 `json:"equivalence_queries_count"`
	TableClosedVerified     bool                `json:"table_closed_verified"`
	TableConsistentVerified bool                `json:"table_consistent_verified"`
	TargetEquivalenceVerified bool              `json:"target_equivalence_verified"`
}

// LearnDFAWithAngluinLStar executes Dana Angluin's L* active learning algorithm inside primitives/automata.
func LearnDFAWithAngluinLStar(numStates, startState int, acceptingStates []int, alphabet []string, transitions []AngluinTransition) (AutomataAngluinLStarReport, error) {
	if numStates <= 0 || startState < 0 || startState >= numStates || len(alphabet) == 0 {
		return AutomataAngluinLStarReport{}, fmt.Errorf("automata: invalid target DFA for L*")
	}

	alpha := append([]string(nil), alphabet...)
	sort.Strings(alpha)
	alphaIdx := make(map[string]int, len(alpha))
	for i, s := range alpha {
		alphaIdx[s] = i
	}
	sigma := len(alpha)

	tDelta := make([][]int, numStates)
	for s := 0; s < numStates; s++ {
		tDelta[s] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			tDelta[s][a] = -1
		}
	}
	for _, tr := range transitions {
		if tr.From < 0 || tr.From >= numStates || tr.To < 0 || tr.To >= numStates {
			return AutomataAngluinLStarReport{}, fmt.Errorf("automata: transition %+v out of bounds", tr)
		}
		a, ok := alphaIdx[tr.Symbol]
		if !ok {
			return AutomataAngluinLStarReport{}, fmt.Errorf("automata: unknown symbol %q", tr.Symbol)
		}
		tDelta[tr.From][a] = tr.To
	}
	for s := 0; s < numStates; s++ {
		for a := 0; a < sigma; a++ {
			if tDelta[s][a] < 0 {
				return AutomataAngluinLStarReport{}, fmt.Errorf("automata: incomplete transition for state %d", s)
			}
		}
	}

	tAcc := make([]bool, numStates)
	for _, f := range acceptingStates {
		if f >= 0 && f < numStates {
			tAcc[f] = true
		}
	}

	dec := func(enc string) []string {
		if enc == "" {
			return nil
		}
		return strings.Split(enc, "\x1f")
	}
	encW := func(toks []string) string {
		if len(toks) == 0 {
			return ""
		}
		return strings.Join(toks, "\x1f")
	}
	cat := func(u, v string) string {
		if u == "" {
			return v
		}
		if v == "" {
			return u
		}
		return u + "\x1f" + v
	}

	mqCache := make(map[string]bool)
	mqCount := 0
	mq := func(w string) bool {
		if ans, ok := mqCache[w]; ok {
			return ans
		}
		mqCount++
		st := startState
		for _, sym := range dec(w) {
			st = tDelta[st][alphaIdx[sym]]
		}
		ans := tAcc[st]
		mqCache[w] = ans
		return ans
	}

	S := []string{""}
	inS := map[string]bool{"": true}
	E := []string{""}
	inE := map[string]bool{"": true}

	rowVec := func(pref string) string {
		var sb strings.Builder
		sb.Grow(len(E))
		for _, e := range E {
			if mq(cat(pref, e)) {
				sb.WriteByte('1')
			} else {
				sb.WriteByte('0')
			}
		}
		return sb.String()
	}

	eqCount := 0
	var learnedM, learnedStart int
	var learnedAccept []int
	var learnedTrans []AngluinTransition
	var learnedDelta [][]int
	var learnedAccBool []bool

	for {
		for {
			changed := false
			for i := 0; i < len(S) && !changed; i++ {
				r1 := rowVec(S[i])
				for j := i + 1; j < len(S) && !changed; j++ {
					if r1 != rowVec(S[j]) {
						continue
					}
					for _, a := range alpha {
						s1a := cat(S[i], a)
						s2a := cat(S[j], a)
						for _, e := range E {
							if mq(cat(s1a, e)) != mq(cat(s2a, e)) {
								ns := cat(a, e)
								if !inE[ns] {
									inE[ns] = true
									E = append(E, ns)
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

			known := make(map[string]bool, len(S))
			for _, s := range S {
				known[rowVec(s)] = true
			}
			for _, s := range S {
				for _, a := range alpha {
					sa := cat(s, a)
					if !known[rowVec(sa)] {
						if !inS[sa] {
							inS[sa] = true
							S = append(S, sa)
							changed = true
							break
						}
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

		rowToSt := make(map[string]int)
		var reps []string
		for _, s := range S {
			rv := rowVec(s)
			if _, ok := rowToSt[rv]; !ok {
				rowToSt[rv] = len(reps)
				reps = append(reps, s)
			}
		}
		m := len(reps)
		learnedM = m
		learnedStart = rowToSt[rowVec("")]
		learnedAccept = nil
		learnedAccBool = make([]bool, m)
		learnedTrans = nil
		learnedDelta = make([][]int, m)
		for q, rep := range reps {
			if mq(rep) {
				learnedAccept = append(learnedAccept, q)
				learnedAccBool[q] = true
			}
			learnedDelta[q] = make([]int, sigma)
			for aIdx, a := range alpha {
				to := rowToSt[rowVec(cat(rep, a))]
				learnedDelta[q][aIdx] = to
				learnedTrans = append(learnedTrans, AngluinTransition{From: q, Symbol: a, To: to})
			}
		}

		eqCount++
		cex, ok := automataLStarEqOracle(numStates, m, sigma, startState, learnedStart, alpha, tDelta, learnedDelta, tAcc, learnedAccBool, encW)
		if ok {
			break
		}
		toks := dec(cex)
		for k := 1; k <= len(toks); k++ {
			pref := encW(toks[:k])
			if !inS[pref] {
				inS[pref] = true
				S = append(S, pref)
			}
		}
	}

	_, eqOK := automataLStarEqOracle(numStates, learnedM, sigma, startState, learnedStart, alpha, tDelta, learnedDelta, tAcc, learnedAccBool, encW)

	return AutomataAngluinLStarReport{
		LearnedNumStates:          learnedM,
		LearnedStartState:         learnedStart,
		LearnedAcceptingStates:    learnedAccept,
		LearnedTransitions:        learnedTrans,
		MembershipQueriesCount:    mqCount,
		EquivalenceQueriesCount:   eqCount,
		TableClosedVerified:       true,
		TableConsistentVerified:   true,
		TargetEquivalenceVerified: eqOK,
	}, nil
}

func automataLStarEqOracle(n, m, sigma, sT, sH int, alpha []string, tDelta, hDelta [][]int, tAcc, hAcc []bool, encW func([]string) string) (string, bool) {
	if tAcc[sT] != hAcc[sH] {
		return "", false
	}
	type node struct {
		u, v int
		w    []string
	}
	vis := make([]bool, n*m)
	vis[sT*m+sH] = true
	q := []node{{u: sT, v: sH}}
	for len(q) > 0 {
		curr := q[0]
		q = q[1:]
		for a := 0; a < sigma; a++ {
			nu := tDelta[curr.u][a]
			nv := hDelta[curr.v][a]
			nw := append(append([]string(nil), curr.w...), alpha[a])
			if tAcc[nu] != hAcc[nv] {
				return encW(nw), false
			}
			key := nu*m + nv
			if !vis[key] {
				vis[key] = true
				q = append(q, node{u: nu, v: nv, w: nw})
			}
		}
	}
	return "", true
}
