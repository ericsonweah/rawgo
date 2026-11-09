package bdd

import "testing"

func TestROBDDEquivalenceQuantifierEliminationAndExactModelCounting(t *testing.T) {
	m := NewManager()
	vars := map[string]int{"a": 0, "b": 1, "c": 2}

	// Verify De Morgan's Law: !(a & b) <-> (!a | !b) is a tautology (TrueNode)
	lhs, _, err := m.CompileFormula("!(a & b)", vars)
	if err != nil {
		t.Fatalf("CompileFormula lhs: %v", err)
	}
	rhs, _, err := m.CompileFormula("!a | !b", vars)
	if err != nil {
		t.Fatalf("CompileFormula rhs: %v", err)
	}
	if !m.AreEquivalent(lhs, rhs) {
		t.Fatalf("expected De Morgan ROBDDs to be identical NodeIDs, got %d vs %d", lhs, rhs)
	}
	taut, _, err := m.CompileFormula("(!(a & b)) <-> (!a | !b)", vars)
	if err != nil {
		t.Fatalf("CompileFormula taut: %v", err)
	}
	if !m.IsTautology(taut) {
		t.Fatalf("expected tautology TrueNode, got %d", taut)
	}

	// Verify #SAT model counting over 3 variables:
	// f = (a | b) & (!a | c)
	// Truth table over (a,b,c):
	// a=0: b must be 1, c can be 0 or 1 -> (0,1,0), (0,1,1) [2 models]
	// a=1: c must be 1, b can be 0 or 1 -> (1,0,1), (1,1,1) [2 models]
	// Total = 4 satisfying assignments out of 8.
	f, _, err := m.CompileFormula("(a | b) & (!a | c)", vars)
	if err != nil {
		t.Fatalf("CompileFormula f: %v", err)
	}
	if cnt := m.SatCount(f, 3); cnt != 4 {
		t.Fatalf("expected #SAT = 4, got %d", cnt)
	}

	// Existential quantification: \exists a . ((a | b) & (!a | c)) === (b | c)
	existsA := m.Exists(f, 0)
	bOrC, _, err := m.CompileFormula("b | c", vars)
	if err != nil {
		t.Fatalf("CompileFormula b|c: %v", err)
	}
	if !m.AreEquivalent(existsA, bOrC) {
		t.Fatalf("expected Exists(a, (a|b)&(!a|c)) == (b|c), got %d vs %d", existsA, bOrC)
	}
	// Over 3 variables (a, b, c) where a is free, b|c has 3*2 = 6 models
	if cnt := m.SatCount(existsA, 3); cnt != 6 {
		t.Fatalf("expected #SAT(b|c over 3 vars) = 6, got %d", cnt)
	}

	// Universal quantification: \forall a . ((a | b) & (!a | c)) === (b & c)
	forallA := m.Forall(f, 0)
	bAndC, _, err := m.CompileFormula("b & c", vars)
	if err != nil {
		t.Fatalf("CompileFormula b&c: %v", err)
	}
	if !m.AreEquivalent(forallA, bAndC) {
		t.Fatalf("expected Forall(a, (a|b)&(!a|c)) == (b&c), got %d vs %d", forallA, bAndC)
	}

	assign, err := m.AnySat(bAndC, 3)
	if err != nil {
		t.Fatalf("AnySat: %v", err)
	}
	if !assign[1] || !assign[2] {
		t.Fatalf("expected b=true, c=true in AnySat, got %+v", assign)
	}
}
