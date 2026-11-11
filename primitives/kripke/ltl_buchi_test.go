package kripke

import "testing"

func TestCheckLTLBuchiModelInKripke(t *testing.T) {
	states := []State{
		{ID: "idle", Initial: true, Labels: []string{"neutral"}},
		{ID: "try1", Labels: []string{"try1"}},
		{ID: "crit1", Labels: []string{"crit1"}},
	}
	trans := []Transition{
		{From: "idle", To: "try1"},
		{From: "try1", To: "crit1"},
		{From: "crit1", To: "idle"},
	}
	// G(try1 -> F crit1) holds
	rep1, err := CheckLTLBuchiModel(states, trans, LTLFormula{
		Op: "G",
		Left: &LTLFormula{
			Op:    "implies",
			Left:  &LTLFormula{Op: "atom", Atom: "try1"},
			Right: &LTLFormula{Op: "F", Left: &LTLFormula{Op: "atom", Atom: "crit1"}},
		},
	})
	if err != nil {
		t.Fatalf("CheckLTLBuchiModel failed: %v", err)
	}
	if !rep1.Holds {
		t.Fatalf("expected G(try1 -> F crit1) to hold: %+v", rep1)
	}

	// G !crit1 fails with verified omega-lasso counterexample
	rep2, err := CheckLTLBuchiModel(states, trans, LTLFormula{
		Op:   "G",
		Left: &LTLFormula{Op: "not", Left: &LTLFormula{Op: "atom", Atom: "crit1"}},
	})
	if err != nil {
		t.Fatalf("CheckLTLBuchiModel failed: %v", err)
	}
	if rep2.Holds || len(rep2.CounterexampleCycle) == 0 || !rep2.LassoCounterexampleVerified {
		t.Fatalf("expected verified omega-lasso counterexample, got: %+v", rep2)
	}
}
