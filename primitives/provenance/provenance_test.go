package provenance

import "testing"

func TestStratifiedDatalogAndProvenanceSemiring(t *testing.T) {
	baseFacts := []BaseFact{
		{Predicate: "edge", Args: []string{"a", "b"}, Token: "t1"},
		{Predicate: "edge", Args: []string{"b", "c"}, Token: "t2"},
		{Predicate: "edge", Args: []string{"a", "d"}, Token: "t3"},
		{Predicate: "edge", Args: []string{"d", "c"}, Token: "t4"},
		{Predicate: "blocked", Args: []string{"d"}, Token: "t5"},
	}

	rules := []Rule{
		{
			ID:   "r_step",
			Head: Atom{Predicate: "valid_edge", Args: []string{"?X", "?Y"}},
			Body: []Literal{
				{Predicate: "edge", Args: []string{"?X", "?Y"}, Negated: false},
				{Predicate: "blocked", Args: []string{"?X"}, Negated: true},
				{Predicate: "blocked", Args: []string{"?Y"}, Negated: true},
			},
		},
		{
			ID:   "r_two_hop",
			Head: Atom{Predicate: "two_hop", Args: []string{"?X", "?Z"}},
			Body: []Literal{
				{Predicate: "edge", Args: []string{"?X", "?Y"}, Negated: false},
				{Predicate: "edge", Args: []string{"?Y", "?Z"}, Negated: false},
			},
		},
		{
			ID:   "r_safe_two_hop",
			Head: Atom{Predicate: "safe_two_hop", Args: []string{"?X", "?Z"}},
			Body: []Literal{
				{Predicate: "valid_edge", Args: []string{"?X", "?Y"}, Negated: false},
				{Predicate: "valid_edge", Args: []string{"?Y", "?Z"}, Negated: false},
			},
		},
	}

	res, err := EvaluateStratifiedWithProvenance(baseFacts, rules)
	if err != nil {
		t.Fatalf("EvaluateStratifiedWithProvenance failed: %v", err)
	}

	// two_hop(a,c) has two paths: a->b->c (t1*t2) and a->d->c (t3*t4)
	th, ok := res.Facts["two_hop(a,c)"]
	if !ok {
		t.Fatalf("expected two_hop(a,c) to be derived")
	}
	if th.HowPolynomial != "t1*t2 + t3*t4" {
		t.Fatalf("expected How-polynomial 't1*t2 + t3*t4', got %q", th.HowPolynomial)
	}
	if len(th.WhyWitnesses) != 2 {
		t.Fatalf("expected 2 minimal Why-witnesses for two_hop(a,c), got %v", th.WhyWitnesses)
	}

	// safe_two_hop(a,c) has only 1 path (a->b->c) because node d is blocked
	sth, ok := res.Facts["safe_two_hop(a,c)"]
	if !ok {
		t.Fatalf("expected safe_two_hop(a,c) to be derived via stratified negation")
	}
	if sth.HowPolynomial != "t1*t2" {
		t.Fatalf("expected How-polynomial 't1*t2' for safe_two_hop(a,c), got %q", sth.HowPolynomial)
	}
	if sth.Stratum < 1 {
		t.Fatalf("expected safe_two_hop to be in stratum >= 1 due to negation, got %d", sth.Stratum)
	}

	// Counterfactual deletion of t1 revokes a->b->c, so safe_two_hop(a,c) is invalidated while two_hop(a,c) survives with t3*t4
	cf := EvaluateCounterfactualDeletion(res, []string{"t1"})
	if _, stillOK := cf.SurvivingFacts["safe_two_hop(a,c)"]; stillOK {
		t.Fatalf("expected safe_two_hop(a,c) to be invalidated when t1 is deleted")
	}
	survTH, ok := cf.SurvivingFacts["two_hop(a,c)"]
	if !ok || survTH.HowPolynomial != "t3*t4" {
		t.Fatalf("expected two_hop(a,c) to survive with 't3*t4', got %+v", survTH)
	}
}

func TestUnstratifiableNegationRejected(t *testing.T) {
	rules := []Rule{
		{
			ID:   "r1",
			Head: Atom{Predicate: "p", Args: []string{"?X"}},
			Body: []Literal{
				{Predicate: "base", Args: []string{"?X"}},
				{Predicate: "q", Args: []string{"?X"}, Negated: true},
			},
		},
		{
			ID:   "r2",
			Head: Atom{Predicate: "q", Args: []string{"?X"}},
			Body: []Literal{
				{Predicate: "base", Args: []string{"?X"}},
				{Predicate: "p", Args: []string{"?X"}, Negated: true},
			},
		},
	}
	_, _, err := StratifyRules(rules)
	if err != ErrUnstratifiableNegation {
		t.Fatalf("expected ErrUnstratifiableNegation, got %v", err)
	}
}
