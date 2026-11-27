package angluin

import "testing"

func TestLearnDFAAngluinLStarParityAutomaton(t *testing.T) {
	// Target language: binary strings with an even number of 0s AND an even number of 1s (4 minimal states).
	req := LearnRequest{
		NumStates:       4,
		StartState:      0,
		AcceptingStates: []int{0},
		Alphabet:        []string{"0", "1"},
		Transitions: []DFATransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 0},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 3},
			{From: 2, Symbol: "1", To: 0},
			{From: 3, Symbol: "0", To: 2},
			{From: 3, Symbol: "1", To: 1},
		},
	}

	res, err := LearnDFA(req)
	if err != nil {
		t.Fatalf("LearnDFA failed: %v", err)
	}
	if res.LearnedNumStates != 4 {
		t.Fatalf("expected Angluin L* to learn the exact 4-state minimal DFA, got %d (%+v)", res.LearnedNumStates, res)
	}
	if !res.TableClosedVerified || !res.TableConsistentVerified || !res.DistinctStateRowsVerified || !res.TargetEquivalenceVerified {
		t.Fatalf("expected all Angluin L* observation table and equivalence invariants verified, got %+v", res)
	}
}
