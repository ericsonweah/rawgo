package hopcroft

import "testing"

func TestMinimizeDFAHopcroftPartitionRefinement(t *testing.T) {
	// Classic 6-state DFA with 1 unreachable state (5) and two redundant pairs:
	// States {1, 2} are Myhill-Nerode equivalent, and accepting states {3, 4} are equivalent.
	// Minimal DFA has 3 states: {0}, {1,2}, {3,4}.
	req := MinimizeRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{3, 4},
		Alphabet:        []string{"0", "1"},
		Transitions: []Transition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 1},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 1},
			{From: 2, Symbol: "1", To: 4},
			{From: 3, Symbol: "0", To: 3},
			{From: 3, Symbol: "1", To: 3},
			{From: 4, Symbol: "0", To: 4},
			{From: 4, Symbol: "1", To: 4},
			// State 5 is unreachable
			{From: 5, Symbol: "0", To: 5},
			{From: 5, Symbol: "1", To: 3},
		},
	}

	res, err := MinimizeDFA(req)
	if err != nil {
		t.Fatalf("MinimizeDFA failed: %v", err)
	}
	if res.UnreachableStatesRemoved != 1 || res.ReachableNumStates != 5 {
		t.Fatalf("expected 1 unreachable state removed and 5 reachable, got %+v", res)
	}
	if res.MinimizedNumStates != 3 {
		t.Fatalf("expected 3 minimal Myhill-Nerode states, got %d (%+v)", res.MinimizedNumStates, res.EquivalenceClasses)
	}
	if !res.PairwiseDistinguishableVerified || !res.LanguageEquivalenceVerified {
		t.Fatalf("expected pairwise distinguishability and language equivalence verified, got %+v", res)
	}
	if len(res.DistinguishingWitnesses) != 3 {
		t.Fatalf("expected C(3,2)=3 distinguishing witnesses, got %d", len(res.DistinguishingWitnesses))
	}
}
