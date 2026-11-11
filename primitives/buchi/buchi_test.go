package buchi

import (
	"errors"
	"testing"
)

func TestPetersonMutualExclusionAndLivenessHolds(t *testing.T) {
	req := BuildPetersonMutualExclusionBenchmark()
	res, err := Check(req)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.AllSpecsHold || !res.AllCounterexamplesLassoChecked {
		t.Fatalf("expected all 4 Peterson LTL specs to hold, got: %+v", res)
	}
	for _, r := range res.Results {
		if !r.Holds {
			t.Fatalf("spec %s unexpectedly failed: %+v", r.Name, r)
		}
	}
}

func TestStarvationCounterexampleLassoExtractionAndFairnessImplication(t *testing.T) {
	// Unfair scheduler where process 2 can monopolize critical section forever while try1 stays true:
	// Under unconditional LTL, G(try1 -> F crit1) MUST fail with a verified omega-lasso counterexample;
	// Under strong compassion fairness (G F crit1 | !G F try1) <=> ((G F try1 -> G F crit1) -> ...),
	// let's test both the lasso violation and a holding fairness-conditioned LTL formula!
	req := CheckRequest{
		States: []KripkeState{
			{ID: "s0", Initial: true, Labels: []string{"idle"}},
			{ID: "s1_wait", Labels: []string{"try1", "try2"}},
			{ID: "s2_p2crit", Labels: []string{"try1", "crit2"}},
			{ID: "s3_p1crit", Labels: []string{"crit1"}},
		},
		Transitions: []KripkeTransition{
			{From: "s0", To: "s1_wait"},
			{From: "s1_wait", To: "s2_p2crit"}, // unfair starvation loop s1_wait <-> s2_p2crit
			{From: "s2_p2crit", To: "s1_wait"},
			{From: "s1_wait", To: "s3_p1crit"},
			{From: "s3_p1crit", To: "s0"},
		},
		Specs: []NamedLTLSpec{
			{Name: "safety_mutex", Formula: "G !(crit1 & crit2)"},
			{Name: "unfair_liveness_fails", Formula: "G (try1 -> F crit1)"},
			{Name: "compassion_guarded_holds", Formula: "(G F !try1 | G F crit1) -> G (try1 -> F (crit1 | !try1))"},
			{Name: "next_operator_holds", Formula: "X try1"},
		},
	}
	res, err := Check(req)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.Results[0].Holds {
		t.Fatalf("expected safety_mutex to hold")
	}
	if res.Results[1].Holds {
		t.Fatalf("expected unfair_liveness_fails to fail and produce an omega-lasso counterexample")
	}
	if len(res.Results[1].CounterexampleCycle) == 0 || !res.Results[1].LassoCounterexampleVerified {
		t.Fatalf("expected verified non-empty omega-lasso counterexample cycle, got: %+v", res.Results[1])
	}
	if !res.Results[2].Holds {
		t.Fatalf("expected compassion_guarded_holds to hold, got: %+v", res.Results[2])
	}
	if !res.Results[3].Holds {
		t.Fatalf("expected next_operator_holds (X try1) to hold, got: %+v", res.Results[3])
	}
}

func TestInvalidFormulaAndDeadlockModel(t *testing.T) {
	if _, err := ParseLTL("G (p -> "); !errors.Is(err, ErrInvalidFormula) {
		t.Fatalf("expected ErrInvalidFormula, got %v", err)
	}
	_, err := Check(CheckRequest{
		States:      []KripkeState{{ID: "s0", Initial: true}},
		Transitions: nil,
		Specs:       []NamedLTLSpec{{Name: "p", Formula: "G true"}},
	})
	if !errors.Is(err, ErrInvalidModel) {
		t.Fatalf("expected ErrInvalidModel on deadlock state, got %v", err)
	}
}
