package smt

import "testing"

func TestSolveLRASatStrictAndFarkasMotzkinCertificates(t *testing.T) {
	// 1. Strict open interval: x > 1/3, y > 1/3, x + y < 3/4 (e.g. x=3/8=0.375? 3/8+3/8=6/8=3/4 not strict; solver picks exact delta0!)
	satRes, err := SolveLRA([]LinearConstraint{
		{ID: "x_lb", Terms: []LinearTerm{{Var: "x", Coeff: "1"}}, Op: ">", RHS: "1/3"},
		{ID: "y_lb", Terms: []LinearTerm{{Var: "y", Coeff: "1"}}, Op: ">", RHS: "1/3"},
		{ID: "sum_ub", Terms: []LinearTerm{{Var: "x", Coeff: "1"}, {Var: "y", Coeff: "1"}}, Op: "<", RHS: "3/4"},
	})
	if err != nil {
		t.Fatalf("SolveLRA strict SAT: %v", err)
	}
	if !satRes.Satisfiable || !satRes.CertificateVerified {
		t.Fatalf("expected verified strict rational SAT model, got %+v", satRes)
	}

	// 2. Non-strict Farkas portfolio contradiction
	constraints := BuildFarkasPortfolioGuardUnsatBenchmark()
	unsatRes, err := SolveLRA(constraints)
	if err != nil {
		t.Fatalf("SolveLRA Farkas UNSAT: %v", err)
	}
	if unsatRes.Satisfiable || unsatRes.Farkas == nil || !unsatRes.Farkas.Verified || !unsatRes.CertificateVerified {
		t.Fatalf("expected verified Farkas certificate, got %+v", unsatRes)
	}
	if !VerifyFarkasCertificate(constraints, *unsatRes.Farkas) {
		t.Fatalf("independent VerifyFarkasCertificate failed on %+v", unsatRes.Farkas)
	}

	// 3. Motzkin strict boundary contradiction: x + 2y >= 10 AND x + 2y < 10 (CombinedRHS == 0 with HasStrictSupport)
	strictUnsat := []LinearConstraint{
		{ID: "ge_10", Terms: []LinearTerm{{Var: "x", Coeff: "1"}, {Var: "y", Coeff: "2"}}, Op: ">=", RHS: "10"},
		{ID: "lt_10", Terms: []LinearTerm{{Var: "x", Coeff: "1"}, {Var: "y", Coeff: "2"}}, Op: "<", RHS: "10"},
	}
	motzkinRes, err := SolveLRA(strictUnsat)
	if err != nil {
		t.Fatalf("SolveLRA Motzkin strict UNSAT: %v", err)
	}
	if motzkinRes.Satisfiable || motzkinRes.Farkas == nil || !motzkinRes.Farkas.HasStrictSupport || !motzkinRes.Farkas.Verified {
		t.Fatalf("expected verified Motzkin strict certificate, got %+v", motzkinRes)
	}
}

func TestSolveLIAGomoryCutsAndDiophantineTightening(t *testing.T) {
	// 1. Classic Diophantine parity impossibility: 2x + 2y == 3 (LRA SAT at x=1, y=1/2; LIA UNSAT via GCD cut in 0 branches!)
	diophRes, err := SolveLIA([]LinearConstraint{
		{ID: "eq_odd", Terms: []LinearTerm{{Var: "x", Coeff: "2"}, {Var: "y", Coeff: "2"}}, Op: "==", RHS: "3"},
	}, []string{"x", "y"})
	if err != nil {
		t.Fatalf("SolveLIA Diophantine: %v", err)
	}
	if diophRes.Satisfiable || !diophRes.CertificateVerified || diophRes.BranchesExplored != 0 {
		t.Fatalf("expected 0-branch GCD-cut UNSAT on 2x+2y==3, got %+v", diophRes)
	}

	// 2. Classic integer-free LP triangle: 2x + y <= 2, -2x + y <= 0, y >= 1
	// Over Q, unique solution is (x=1/2, y=1); over Z, provably UNSAT!
	triConstraints := []LinearConstraint{
		{ID: "right_edge", Terms: []LinearTerm{{Var: "x", Coeff: "2"}, {Var: "y", Coeff: "1"}}, Op: "<=", RHS: "2"},
		{ID: "left_edge", Terms: []LinearTerm{{Var: "x", Coeff: "-2"}, {Var: "y", Coeff: "1"}}, Op: "<=", RHS: "0"},
		{ID: "base", Terms: []LinearTerm{{Var: "y", Coeff: "1"}}, Op: ">=", RHS: "1"},
	}
	lraTri, err := SolveLRA(triConstraints)
	if err != nil || !lraTri.Satisfiable || lraTri.RatModel["x"] != "1/2" || lraTri.RatModel["y"] != "1" {
		t.Fatalf("expected unique LRA vertex (1/2, 1), got %+v err=%v", lraTri, err)
	}
	liaTri, err := SolveLIA(triConstraints, []string{"x", "y"})
	if err != nil {
		t.Fatalf("SolveLIA triangle: %v", err)
	}
	if liaTri.Satisfiable || !liaTri.CertificateVerified {
		t.Fatalf("expected LIA UNSAT on integer-free triangle, got %+v", liaTri)
	}

	// 3. Satisfiable Frobenius stamp problem: 3a + 5b == 19, a >= 1, b >= 1 => unique integer solution a=3, b=2!
	stampRes, err := SolveLIA([]LinearConstraint{
		{ID: "postage", Terms: []LinearTerm{{Var: "a", Coeff: "3"}, {Var: "b", Coeff: "5"}}, Op: "==", RHS: "19"},
		{ID: "a_pos", Terms: []LinearTerm{{Var: "a", Coeff: "1"}}, Op: ">=", RHS: "1"},
		{ID: "b_pos", Terms: []LinearTerm{{Var: "b", Coeff: "1"}}, Op: ">=", RHS: "1"},
	}, []string{"a", "b"})
	if err != nil {
		t.Fatalf("SolveLIA stamps: %v", err)
	}
	if !stampRes.Satisfiable || !stampRes.CertificateVerified || stampRes.IntModel["a"] != 3 || stampRes.IntModel["b"] != 2 {
		t.Fatalf("expected unique integer solution (a=3, b=2), got %+v", stampRes)
	}
}

func TestHybridDPLLTEUFAndLRADisjunction(t *testing.T) {
	// Disjunctive SMT guard:
	//   (lot <= 4 OR lot >= 7) /\ (2*lot >= 10) /\ (lot <= 6) /\ f(a) == a
	// Over Z: lot >= 5 and lot <= 6 forces lot in {5, 6}, which violates (lot <= 4 OR lot >= 7) => UNSAT!
	req := FormulaRequest{
		Name:    "hybrid-euf-lia-disjunction",
		NumVars: 5,
		Clauses: [][]int{
			{1, -2}, // lot <= 4  OR  !(lot <= 6) i.e. lot >= 7
			{-3},    // !(2*lot <= 9) i.e. 2*lot > 9 => lot >= 5
			{4},     // lot <= 6
			{5},     // f(a) = a
		},
		EUFAtoms: []EUFAtom{
			{Var: 5, LHS: App("f", Const("a")), RHS: Const("a")},
		},
		LRAAtoms: []LRAAtom{
			{Var: 1, ID: "lot_le_4", Terms: []LinearTerm{{Var: "lot", Coeff: "1"}}, RHS: "4"},
			{Var: 2, ID: "lot_le_6_disj", Terms: []LinearTerm{{Var: "lot", Coeff: "1"}}, RHS: "6"},
			{Var: 3, ID: "two_lot_le_9", Terms: []LinearTerm{{Var: "lot", Coeff: "2"}}, RHS: "9"},
			{Var: 4, ID: "lot_le_6_cap", Terms: []LinearTerm{{Var: "lot", Coeff: "1"}}, RHS: "6"},
		},
		IntVars: []string{"lot"},
	}
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve hybrid EUF+LIA: %v", err)
	}
	if res.Satisfiable || !res.CertificateVerified || res.TheoryLemmasLearned == 0 {
		t.Fatalf("expected verified hybrid UNSAT with T-lemmas, got %+v", res)
	}

	// Relax cap from 6 to 7 => unique integer solution lot == 7!
	req.LRAAtoms[3].RHS = "7"
	satRes, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve hybrid EUF+LIA SAT: %v", err)
	}
	if !satRes.Satisfiable || !satRes.CertificateVerified || satRes.IntModel["lot"] != 7 {
		t.Fatalf("expected verified hybrid SAT with lot=7, got %+v", satRes)
	}
}

func BenchmarkSolveLRAFarkas(b *testing.B) {
	constraints := BuildFarkasPortfolioGuardUnsatBenchmark()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := SolveLRA(constraints)
		if err != nil || res.Satisfiable || !res.CertificateVerified {
			b.Fatalf("unexpected result: %+v err=%v", res, err)
		}
	}
}

func BenchmarkSolveLIAGomory(b *testing.B) {
	constraints := []LinearConstraint{
		{ID: "postage", Terms: []LinearTerm{{Var: "a", Coeff: "3"}, {Var: "b", Coeff: "5"}}, Op: "==", RHS: "19"},
		{ID: "a_pos", Terms: []LinearTerm{{Var: "a", Coeff: "1"}}, Op: ">=", RHS: "1"},
		{ID: "b_pos", Terms: []LinearTerm{{Var: "b", Coeff: "1"}}, Op: ">=", RHS: "1"},
	}
	intVars := []string{"a", "b"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := SolveLIA(constraints, intVars)
		if err != nil || !res.Satisfiable || !res.CertificateVerified {
			b.Fatalf("unexpected result: %+v err=%v", res, err)
		}
	}
}
