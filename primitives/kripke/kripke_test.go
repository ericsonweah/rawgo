package kripke

import "testing"

func TestCheckCTLModelMutualExclusionAndFairStarvationFreedom(t *testing.T) {
	// Peterson-style 2-process mutual exclusion Kripke structure
	req := ModelCheckRequest{
		States: []State{
			{ID: "n1_n2", Initial: true, Labels: []string{"idle1", "idle2", "fair_sched"}},
			{ID: "t1_n2", Labels: []string{"try1", "idle2", "fair_sched"}},
			{ID: "n1_t2", Labels: []string{"idle1", "try2", "fair_sched"}},
			{ID: "c1_n2", Labels: []string{"crit1", "idle2", "fair_sched"}},
			{ID: "n1_c2", Labels: []string{"idle1", "crit2", "fair_sched"}},
			{ID: "c1_t2", Labels: []string{"crit1", "try2", "fair_sched"}},
			{ID: "t1_c2", Labels: []string{"try1", "crit2", "fair_sched"}},
		},
		Transitions: []Transition{
			{From: "n1_n2", To: "t1_n2"},
			{From: "n1_n2", To: "n1_t2"},
			{From: "t1_n2", To: "c1_n2"},
			{From: "t1_n2", To: "c1_t2"},
			{From: "n1_t2", To: "n1_c2"},
			{From: "n1_t2", To: "t1_c2"},
			{From: "c1_n2", To: "n1_n2"},
			{From: "n1_c2", To: "n1_n2"},
			{From: "c1_t2", To: "n1_t2"},
			{From: "t1_c2", To: "t1_n2"},
		},
		FairnessAtoms: []string{"fair_sched"},
		Properties: []NamedProperty{
			{
				Name: "mutual_exclusion_AG_not_both_crit",
				Formula: CTLFormula{
					Op: "AG",
					Left: &CTLFormula{
						Op: "NOT",
						Left: &CTLFormula{
							Op:    "AND",
							Left:  &CTLFormula{Op: "atom", Atom: "crit1"},
							Right: &CTLFormula{Op: "atom", Atom: "crit2"},
						},
					},
				},
			},
			{
				Name: "starvation_freedom_AG_try1_implies_AF_crit1",
				Formula: CTLFormula{
					Op: "AG",
					Left: &CTLFormula{
						Op:    "IMPLIES",
						Left:  &CTLFormula{Op: "atom", Atom: "try1"},
						Right: &CTLFormula{Op: "AF", Left: &CTLFormula{Op: "atom", Atom: "crit1"}},
					},
				},
			},
			{
				Name: "reachability_EF_crit2",
				Formula: CTLFormula{
					Op:   "EF",
					Left: &CTLFormula{Op: "atom", Atom: "crit2"},
				},
			},
		},
	}

	res, err := CheckCTLModel(req)
	if err != nil {
		t.Fatalf("CheckCTLModel failed: %v", err)
	}
	if !res.TotalTransitionRelation || !res.AllPropertiesHold || !res.AllDualitiesVerified {
		t.Fatalf("expected all CTL properties and De Morgan dualities to hold, got %+v", res)
	}
}
