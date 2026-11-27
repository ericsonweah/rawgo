package datalog

import (
	"errors"
	"testing"
)

func TestDatalogSemiNaiveRecursiveTransitiveClosureAndStratifiedNegation(t *testing.T) {
	eng := NewEngine()
	prog := `
		% Organizational hierarchy and transitive permission inheritance
		reports_to("dave", "carol").
		reports_to("carol", "bob").
		reports_to("bob", "alice").

		suspended("carol").

		manages(Mgr, Emp) :- reports_to(Emp, Mgr).
		manages(Mgr, Emp) :- reports_to(Mid, Mgr), manages(Mid, Emp).

		active_manager(Mgr, Emp) :- manages(Mgr, Emp), not suspended(Mgr).
	`
	if err := eng.LoadProgram(prog); err != nil {
		t.Fatalf("LoadProgram failed: %v", err)
	}

	// Query transitive closure: who does "alice" manage? -> bob, carol, dave (3 bindings)
	res, err := eng.Query(`manages("alice", Sub)`)
	if err != nil {
		t.Fatalf("Query manages failed: %v", err)
	}
	if len(res) != 3 {
		t.Fatalf("expected 3 subordinates for alice, got %+v", res)
	}

	// Query stratified negation: active_manager("carol", Sub) must be empty because carol is suspended!
	carolRes, err := eng.Query(`active_manager("carol", Sub)`)
	if err != nil {
		t.Fatalf("Query active_manager(carol) failed: %v", err)
	}
	if len(carolRes) != 0 {
		t.Fatalf("expected 0 active_manager bindings for suspended carol, got %+v", carolRes)
	}

	// Verify provenance explanation for manages("alice", "dave")
	deriv, ok := eng.Explain(`manages("alice", "dave")`)
	if !ok || len(deriv.Premises) == 0 {
		t.Fatalf("expected provenance derivation for manages(alice, dave), got %+v", deriv)
	}

	// Verify negative cycle rejection (ErrUnstratifiableNegation)
	badEng := NewEngine()
	_ = badEng.LoadProgram(`
		base("x").
		p(X) :- base(X), not q(X).
		q(X) :- base(X), not p(X).
	`)
	if _, err := badEng.Evaluate(); !errors.Is(err, ErrUnstratifiableNegation) {
		t.Fatalf("expected ErrUnstratifiableNegation on negative cycle, got %v", err)
	}
}
