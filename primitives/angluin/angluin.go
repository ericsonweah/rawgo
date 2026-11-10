package angluin

import (
	"fmt"
	"sort"
	"strings"
)

// DFATransition represents a transition (From, Symbol) -> To in a target or learned DFA.
type DFATransition struct {
	From   int    `json:"from"`
	Symbol string `json:"symbol"`
	To     int    `json:"to"`
}

// LearnRequest specifies a target regular language via a ground-truth teacher DFA for Angluin's L* learner.
type LearnRequest struct {
	NumStates       int             `json:"num_states"`
	StartState      int             `json:"start_state"`
	AcceptingStates []int           `json:"accepting_states"`
	Alphabet        []string        `json:"alphabet"`
	Transitions     []DFATransition `json:"transitions"`
}

// LearnResult reports the learned minimal DFA, observation table sets (S, E), query counts,
// counterexamples used, and Angluin L* structural verifications.
type LearnResult struct {
	LearnedNumStates           int             `json:"learned_num_states"`
	LearnedStartState          int             `json:"learned_start_state"`
	LearnedAcceptingStates     []int           `json:"learned_accepting_states"`
	LearnedTransitions         []DFATransition `json:"learned_transitions"`
	ObservationPrefixesS       []string        `json:"observation_prefixes_s"`
	DistinguishingSuffixesE    []string        `json:"distinguishing_suffixes_e"`
	MembershipQueriesCount     int             `json:"membership_queries_count"`
	EquivalenceQueriesCount    int             `json:"equivalence_queries_count"`
	ClosednessPromotions       int             `json:"closedness_promotions"`
	ConsistencySuffixAdditions int             `json:"consistency_suffix_additions"`
	Counterexamples            []string        `json:"counterexamples"`
	TableClosedVerified        bool            `json:"table_closed_verified"`
	TableConsistentVerified    bool            `json:"table_consistent_verified"`
	DistinctStateRowsVerified  bool            `json:"distinct_state_rows_verified"`
	TargetEquivalenceVerified  bool            `json:"target_equivalence_verified"`
}

func encodeWord(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	return strings.Join(tokens, "\x1f")
}

func decodeWord(encoded string) []string {
	if encoded == "" {
		return nil
	}
	return strings.Split(encoded, "\x1f")
}

func formatReadableWord(encoded string) string {
	if encoded == "" {
		return "ε"
	}
	return strings.Join(decodeWord(encoded), "")
}

// LearnDFA executes Dana Angluin's L* algorithm using Membership Queries and a Symmetric-Difference
// Equivalence Oracle against the target teacher DFA.
func LearnDFA(req LearnRequest) (LearnResult, error) {
	n := req.NumStates
	if n <= 0 || req.StartState < 0 || req.StartState >= n || len(req.Alphabet) == 0 {
		return LearnResult{}, fmt.Errorf("angluin: invalid target DFA specification")
	}

	alpha := append([]string(nil), req.Alphabet...)
	sort.Strings(alpha)
	alphaIdx := make(map[string]int, len(alpha))
	for i, s := range alpha {
		alphaIdx[s] = i
	}
	sigma := len(alpha)

	targetDelta := make([][]int, n)
	for s := 0; s < n; s++ {
		targetDelta[s] = make([]int, sigma)
		for a := 0; a < sigma; a++ {
			targetDelta[s][a] = -1
		}
	}
	for _, tr := range req.Transitions {
		if tr.From < 0 || tr.From >= n || tr.To < 0 || tr.To >= n {
			return LearnResult{}, fmt.Errorf("angluin: transition %+v out of bounds", tr)
		}
		a, ok := alphaIdx[tr.Symbol]
		if !ok {
			return LearnResult{}, fmt.Errorf("angluin: unknown alphabet symbol %q", tr.Symbol)
		}
		targetDelta[tr.From][a] = tr.To
	}
	for s := 0; s < n; s++ {
		for a := 0; a < sigma; a++ {
			if targetDelta[s][a] < 0 {
				return LearnResult{}, fmt.Errorf("angluin: incomplete target transition for state %d symbol %q", s, alpha[a])
			}
		}
	}

	targetAccept := make([]bool, n)
	for _, f := range req.AcceptingStates {
		if f < 0 || f >= n {
			return LearnResult{}, fmt.Errorf("angluin: accepting state %d out of bounds", f)
		}
		targetAccept[f] = true
	}

	mqCache := make(map[string]bool)
	mqCount := 0
	membershipQuery := func(wordEnc string) bool {
		if ans, ok := mqCache[wordEnc]; ok {
			return ans
		}
		mqCount++
		state := req.StartState
		for _, sym := range decodeWord(wordEnc) {
			state = targetDelta[state][alphaIdx[sym]]
		}
		ans := targetAccept[state]
		mqCache[wordEnc] = ans
		return ans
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

	// Observation table sets S (prefixes) and E (experiments/suffixes)
	S := []string{""}
	inS := map[string]bool{"": true}
	E := []string{""}
	inE := map[string]bool{"": true}

	rowVector := func(prefix string) string {
		var sb strings.Builder
		sb.Grow(len(E))
		for _, e := range E {
			if membershipQuery(concatEnc(prefix, e)) {
				sb.WriteByte('1')
			} else {
				sb.WriteByte('0')
			}
		}
		return sb.String()
	}

	closedPromotions := 0
	consistencyAdditions := 0
	eqCount := 0
	var counterexamples []string

	var learnedNumStates, learnedStart int
	var learnedAccept []int
	var learnedTrans []DFATransition
	var learnedDelta [][]int
	var learnedAcceptBool []bool

	for {
		// Inner loop: make Observation Table (S, E, T) both Closed and Consistent
		for {
			changed := false

			// 1. Check Consistency: if s1, s2 in S have row(s1) == row(s2), then for all a in Sigma,
			// row(s1.a) must equal row(s2.a).
			for i := 0; i < len(S) && !changed; i++ {
				r1 := rowVector(S[i])
				for j := i + 1; j < len(S) && !changed; j++ {
					if r1 != rowVector(S[j]) {
						continue
					}
					for _, a := range alpha {
						s1a := concatEnc(S[i], a)
						s2a := concatEnc(S[j], a)
						for _, e := range E {
							if membershipQuery(concatEnc(s1a, e)) != membershipQuery(concatEnc(s2a, e)) {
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

			// 2. Check Closedness: for every s in S and a in Sigma, row(s.a) must appear in {row(s') | s' in S}.
			knownRows := make(map[string]bool, len(S))
			for _, s := range S {
				knownRows[rowVector(s)] = true
			}
			for _, s := range S {
				for _, a := range alpha {
					sa := concatEnc(s, a)
					if !knownRows[rowVector(sa)] {
						if !inS[sa] {
							inS[sa] = true
							S = append(S, sa)
							closedPromotions++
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

		// Build hypothesis DFA M_H from distinct rows of S
		rowToState := make(map[string]int)
		var stateReps []string
		for _, s := range S {
			rv := rowVector(s)
			if _, exists := rowToState[rv]; !exists {
				id := len(stateReps)
				rowToState[rv] = id
				stateReps = append(stateReps, s)
			}
		}

		m := len(stateReps)
		learnedNumStates = m
		learnedStart = rowToState[rowVector("")]
		learnedAccept = nil
		learnedAcceptBool = make([]bool, m)
		learnedTrans = nil
		learnedDelta = make([][]int, m)
		for q, rep := range stateReps {
			if membershipQuery(rep) {
				learnedAccept = append(learnedAccept, q)
				learnedAcceptBool[q] = true
			}
			learnedDelta[q] = make([]int, sigma)
			for aIdx, a := range alpha {
				targetRow := rowVector(concatEnc(rep, a))
				toState := rowToState[targetRow]
				learnedDelta[q][aIdx] = toState
				learnedTrans = append(learnedTrans, DFATransition{
					From:   q,
					Symbol: a,
					To:     toState,
				})
			}
		}

		// Equivalence Query against Teacher DFA via BFS over product automaton
		eqCount++
		cex, equivalent := angluinEquivalenceOracle(n, m, sigma, req.StartState, learnedStart, alpha, targetDelta, learnedDelta, targetAccept, learnedAcceptBool)
		if equivalent {
			break
		}
		counterexamples = append(counterexamples, formatReadableWord(cex))
		// Add counterexample and all its prefixes to S
		tokens := decodeWord(cex)
		for k := 1; k <= len(tokens); k++ {
			pref := encodeWord(tokens[:k])
			if !inS[pref] {
				inS[pref] = true
				S = append(S, pref)
			}
		}
	}

	// Verify final table closedness, consistency, and equivalence
	knownRows := make(map[string]int)
	for i, s := range S {
		knownRows[rowVector(s)] = i
	}
	closedOK := true
	for _, s := range S {
		for _, a := range alpha {
			if _, ok := knownRows[rowVector(concatEnc(s, a))]; !ok {
				closedOK = false
			}
		}
	}
	consistentOK := true
	for i := 0; i < len(S); i++ {
		for j := i + 1; j < len(S); j++ {
			if rowVector(S[i]) == rowVector(S[j]) {
				for _, a := range alpha {
					if rowVector(concatEnc(S[i], a)) != rowVector(concatEnc(S[j], a)) {
						consistentOK = false
					}
				}
			}
		}
	}
	_, eqOK := angluinEquivalenceOracle(n, learnedNumStates, sigma, req.StartState, learnedStart, alpha, targetDelta, learnedDelta, targetAccept, learnedAcceptBool)

	readableS := make([]string, len(S))
	for i, s := range S {
		readableS[i] = formatReadableWord(s)
	}
	readableE := make([]string, len(E))
	for i, e := range E {
		readableE[i] = formatReadableWord(e)
	}

	return LearnResult{
		LearnedNumStates:           learnedNumStates,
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
		TableClosedVerified:        closedOK,
		TableConsistentVerified:    consistentOK,
		DistinctStateRowsVerified:  learnedNumStates == len(knownRows),
		TargetEquivalenceVerified:  eqOK,
	}, nil
}

func angluinEquivalenceOracle(n, m, sigma, sTarget, sHyp int, alpha []string, tDelta, hDelta [][]int, tAcc, hAcc []bool) (string, bool) {
	if tAcc[sTarget] != hAcc[sHyp] {
		return "", false
	}
	type node struct {
		u, v int
		word []string
	}
	visited := make([]bool, n*m)
	visited[sTarget*m+sHyp] = true
	q := []node{{u: sTarget, v: sHyp, word: nil}}
	for len(q) > 0 {
		curr := q[0]
		q = q[1:]
		for a := 0; a < sigma; a++ {
			nu := tDelta[curr.u][a]
			nv := hDelta[curr.v][a]
			nextW := append(append([]string(nil), curr.word...), alpha[a])
			if tAcc[nu] != hAcc[nv] {
				return encodeWord(nextW), false
			}
			key := nu*m + nv
			if !visited[key] {
				visited[key] = true
				q = append(q, node{u: nu, v: nv, word: nextW})
			}
		}
	}
	return "", true
}
