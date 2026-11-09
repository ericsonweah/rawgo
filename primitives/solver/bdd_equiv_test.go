package solver

import "testing"

func TestProveBooleanEquivalenceROBDDInSolver(t *testing.T) {
	rep, err := ProveBooleanEquivalenceROBDD("(a -> b) & (b -> c)", "(!a | b) & (!b | c)")
	if err != nil {
		t.Fatalf("ProveBooleanEquivalenceROBDD: %v", err)
	}
	if !rep.Equivalent || rep.SatCountA != 4 || rep.SatCountB != 4 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	repDiff, err := ProveBooleanEquivalenceROBDD("a & b", "a | b")
	if err != nil {
		t.Fatalf("ProveBooleanEquivalenceROBDD diff: %v", err)
	}
	if repDiff.Equivalent || len(repDiff.Counterexample) == 0 {
		t.Fatalf("expected non-equivalent with counterexample, got %+v", repDiff)
	}
}
