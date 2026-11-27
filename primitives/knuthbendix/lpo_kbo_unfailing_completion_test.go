package knuthbendix

import (
	"errors"
	"sync"
	"testing"
)

func mustParseTerm(t *testing.T, expr string, vars []string) Term {
	t.Helper()
	tm, err := ParseTerm(expr, defaultVarSet(vars))
	if err != nil {
		t.Fatalf("ParseTerm(%q) failed: %v", expr, err)
	}
	return tm
}

func TestCompareLPOAndKBOMonotonicityAndSubstitutionInvariance(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected knuthbendix Version v0.2.0, got %q", Version)
	}

	vars := []string{"x", "y", "z"}
	prec := []string{"inv", "mul", "s", "e", "c", "b", "a"}

	// 1. Direct LPO checks: distributivity/associativity/commutativity/ground totality
	assocL := mustParseTerm(t, "mul(mul(x, y), z)", vars)
	assocR := mustParseTerm(t, "mul(x, mul(y, z))", vars)
	if got := CompareLPO(assocL, assocR, prec); got != OrderGreater {
		t.Fatalf("expected mul(mul(x,y),z) >_LPO mul(x,mul(y,z)), got %s", got)
	}
	if got := CompareLPO(assocR, assocL, prec); got != OrderLess {
		t.Fatalf("expected mul(x,mul(y,z)) <_LPO mul(mul(x,y),z), got %s", got)
	}

	// Unorientable commutativity on variables vs strict ground orientation!
	commL := mustParseTerm(t, "mul(x, y)", vars)
	commR := mustParseTerm(t, "mul(y, x)", vars)
	if got := CompareLPO(commL, commR, prec); got != OrderIncomparable {
		t.Fatalf("expected mul(x,y) #_LPO mul(y,x), got %s", got)
	}
	groundCommL := mustParseTerm(t, "mul(s(a), a)", vars)
	groundCommR := mustParseTerm(t, "mul(a, s(a))", vars)
	if got := CompareLPO(groundCommL, groundCommR, prec); got != OrderGreater {
		t.Fatalf("expected ground mul(s(a),a) >_LPO mul(a,s(a)), got %s", got)
	}

	// Homomorphism orientation: inv(mul(x, y)) > mul(inv(y), inv(x)) under BOTH LPO and weight-0 KBO!
	homL := mustParseTerm(t, "inv(mul(x, y))", vars)
	homR := mustParseTerm(t, "mul(inv(y), inv(x))", vars)
	if got := CompareLPO(homL, homR, prec); got != OrderGreater {
		t.Fatalf("expected inv(mul(x,y)) >_LPO mul(inv(y),inv(x)), got %s", got)
	}

	kboGroupSpec := KBOSpec{
		Precedence: prec,
		SymbolWeights: map[string]int{
			"inv": 0, // unary maximum-precedence weight-0 operator (Knuth & Bendix 1970)
			"mul": 1,
			"s":   1,
			"e":   1,
			"a":   1,
			"b":   1,
			"c":   1,
		},
		VarWeight: 1,
	}
	gotKBO, err := CompareKBO(homL, homR, kboGroupSpec)
	if err != nil || gotKBO != OrderGreater {
		t.Fatalf("expected inv(mul(x,y)) >_KBO mul(inv(y),inv(x)), got %s (err=%v)", gotKBO, err)
	}

	// Unary chain inv(inv(x)) >_KBO inv(x) >_KBO x when weight(inv) == 0 and inv is top-precedence!
	inv2x := mustParseTerm(t, "inv(inv(x))", vars)
	invx := mustParseTerm(t, "inv(x)", vars)
	varX := mustParseTerm(t, "x", vars)
	if r1, err := CompareKBO(inv2x, invx, kboGroupSpec); err != nil || r1 != OrderGreater {
		t.Fatalf("expected inv(inv(x)) >_KBO inv(x), got %s (%v)", r1, err)
	}
	if r2, err := CompareKBO(invx, varX, kboGroupSpec); err != nil || r2 != OrderGreater {
		t.Fatalf("expected inv(x) >_KBO x, got %s (%v)", r2, err)
	}

	// 2. Machine-checked reduction-ordering laws across open + ground terms & substitutions
	sampleExprs := []string{
		"x", "y", "a", "b", "e",
		"s(a)", "inv(x)", "inv(a)", "inv(b)",
		"mul(x, y)", "mul(y, x)", "mul(e, x)", "mul(a, b)", "mul(b, a)",
		"mul(mul(x, y), z)", "mul(x, mul(y, z))",
		"inv(mul(x, y))", "mul(inv(y), inv(x))",
	}
	terms := make([]Term, len(sampleExprs))
	for i, ex := range sampleExprs {
		terms[i] = mustParseTerm(t, ex, vars)
	}
	subs := []map[string]Term{
		{
			"x": mustParseTerm(t, "mul(a, inv(b))", vars),
			"y": mustParseTerm(t, "s(a)", vars),
			"z": mustParseTerm(t, "e", vars),
		},
		{
			"x": mustParseTerm(t, "inv(mul(y, z))", vars),
			"y": mustParseTerm(t, "mul(x, a)", vars),
			"z": mustParseTerm(t, "inv(b)", vars),
		},
	}

	lpoRep, err := VerifyReductionOrderingLaws("lpo", prec, nil, terms, subs)
	if err != nil {
		t.Fatalf("VerifyReductionOrderingLaws(lpo) failed: %v", err)
	}
	if !lpoRep.IrreflexiveVerified || !lpoRep.AsymmetricVerified || !lpoRep.TransitiveVerified ||
		!lpoRep.SubtermPropertyVerified || !lpoRep.ContextMonotonicityVerified ||
		!lpoRep.SubstitutionInvarianceVerified || !lpoRep.GroundTotalityVerified {
		t.Fatalf("LPO reduction ordering laws failed: %+v", lpoRep)
	}

	kboRep, err := VerifyReductionOrderingLaws("kbo", prec, &kboGroupSpec, terms, subs)
	if err != nil {
		t.Fatalf("VerifyReductionOrderingLaws(kbo) failed: %v", err)
	}
	if !kboRep.IrreflexiveVerified || !kboRep.AsymmetricVerified || !kboRep.TransitiveVerified ||
		!kboRep.SubtermPropertyVerified || !kboRep.ContextMonotonicityVerified ||
		!kboRep.SubstitutionInvarianceVerified || !kboRep.GroundTotalityVerified {
		t.Fatalf("KBO reduction ordering laws failed: %+v", kboRep)
	}

	// 3. Fail-closed KBO admissibility checks
	badConstSpec := KBOSpec{
		Precedence:    []string{"mul", "a"},
		SymbolWeights: map[string]int{"mul": 1, "a": 1},
		VarWeight:     2, // constant "a" has weight 1 < var_weight 2!
	}
	if _, err := CompareKBO(mustParseTerm(t, "a", vars), varX, badConstSpec); !errors.Is(err, ErrInvalidKBOSpec) {
		t.Fatalf("expected ErrInvalidKBOSpec for constant weight < var_weight, got %v", err)
	}
	badBinaryZeroSpec := KBOSpec{
		Precedence:    []string{"mul", "a"},
		SymbolWeights: map[string]int{"mul": 0, "a": 1}, // binary weight-0 forbidden!
		VarWeight:     1,
	}
	if _, err := CompareKBO(commL, commR, badBinaryZeroSpec); !errors.Is(err, ErrInvalidKBOSpec) {
		t.Fatalf("expected ErrInvalidKBOSpec for binary weight-0 symbol, got %v", err)
	}
}

func TestCompleteEquationalTheoryClassicalGroupAxioms(t *testing.T) {
	for _, ordering := range []string{"lpo", "kbo"} {
		res, err := CompleteEquationalTheory(EquationalTheorySpec{
			Name:       "Classical Group (3 axioms -> 10 canonical rules)",
			Ordering:   ordering,
			Precedence: []string{"i", "mul", "e"},
			Variables:  []string{"x", "y", "z"},
			Equations: []Equation{
				{LHS: "mul(e, x)", RHS: "x"},
				{LHS: "mul(i(x), x)", RHS: "e"},
				{LHS: "mul(mul(x, y), z)", RHS: "mul(x, mul(y, z))"},
			},
		})
		if err != nil {
			t.Fatalf("CompleteEquationalTheory(group, %s) failed: %v", ordering, err)
		}
		if res.Mode != "convergent_trs" || len(res.OrderedEquations) != 0 || len(res.Rules) != 10 {
			t.Fatalf("expected 10-rule convergent_trs under %s, got mode=%s rules=%d: %+v",
				ordering, res.Mode, len(res.Rules), res.Rules)
		}
		if !res.TerminationVerified || !res.AxiomsJoinableVerified || !res.InterreducedVerified || !res.ConfluenceVerified {
			t.Fatalf("expected all completion certificates true under %s, got %+v", ordering, res)
		}

		// Explicitly check the 4 flagship derived identities required by specification:
		//  1. x * e = x
		//  2. x * i(x) = e
		//  3. i(i(x)) = x
		//  4. i(x * y) = i(y) * i(x)
		mustEqualPairs := [][2]string{
			{"mul(x, e)", "x"},
			{"mul(x, i(x))", "e"},
			{"i(i(x))", "x"},
			{"i(mul(x, y))", "mul(i(y), i(x))"},
			{"mul(mul(a, b), i(mul(a, b)))", "e"},
			{"mul(a, mul(b, mul(i(b), i(a))))", "e"},
		}
		for _, pq := range mustEqualPairs {
			dec, err := DecideWordProblem(res, pq[0], pq[1])
			if err != nil || !dec.Equal {
				t.Fatalf("[%s] expected %s == %s, got %+v (err=%v)", ordering, pq[0], pq[1], dec, err)
			}
		}

		// Non-abelian group MUST keep x * y != y * x!
		nonComm, err := DecideWordProblem(res, "mul(x, y)", "mul(y, x)")
		if err != nil || nonComm.Equal {
			t.Fatalf("[%s] expected mul(x,y) != mul(y,x) in non-abelian group, got %+v", ordering, nonComm)
		}
	}
}

func TestUnfailingCompletionCommutativityAndAbelianStructures(t *testing.T) {
	// 1. Fail-closed check when ForbidUnfailing == true on x + y = y + x.
	_, err := CompleteEquationalTheory(EquationalTheorySpec{
		Ordering:        "lpo",
		Precedence:      []string{"add", "0"},
		Equations:       []Equation{{LHS: "add(x, y)", RHS: "add(y, x)"}},
		ForbidUnfailing: true,
	})
	if err == nil {
		t.Fatalf("expected error when ForbidUnfailing=true on commutativity")
	}

	// 2. Commutative Monoid under BOTH LPO and KBO via BDP Unfailing Completion!
	for _, ordering := range []string{"lpo", "kbo"} {
		cm, err := CompleteEquationalTheory(EquationalTheorySpec{
			Name:       "Commutative Monoid",
			Ordering:   ordering,
			Precedence: []string{"add", "0"},
			Variables:  []string{"x", "y", "z"},
			Equations: []Equation{
				{LHS: "add(0, x)", RHS: "x"},
				{LHS: "add(add(x, y), z)", RHS: "add(x, add(y, z))"},
				{LHS: "add(x, y)", RHS: "add(y, x)"},
			},
		})
		if err != nil {
			t.Fatalf("Commutative Monoid unfailing completion (%s) failed: %v", ordering, err)
		}
		if cm.Mode != "unfailing_ordered_trs" || len(cm.OrderedEquations) == 0 {
			t.Fatalf("expected unfailing_ordered_trs with ordered commutativity equations, got %+v", cm)
		}
		if !cm.TerminationVerified || !cm.AxiomsJoinableVerified || !cm.InterreducedVerified || !cm.ConfluenceVerified {
			t.Fatalf("Commutative Monoid certificates failed (%s): %+v", ordering, cm)
		}

		eqCases := [][2]string{
			{"add(y, x)", "add(x, y)"},
			{"add(x, 0)", "x"},
			{"add(add(c, 0), add(b, a))", "add(add(a, c), b)"},
			{"add(z, add(y, add(0, x)))", "add(x, add(y, z))"},
		}
		for _, tc := range eqCases {
			dec, err := DecideWordProblem(cm, tc[0], tc[1])
			if err != nil || !dec.Equal || !dec.UsedUnfailing {
				t.Fatalf("[%s] expected %s == %s, got %+v (err=%v)", ordering, tc[0], tc[1], dec, err)
			}
		}
		neqDec, err := DecideWordProblem(cm, "add(x, x)", "x")
		if err != nil || neqDec.Equal {
			t.Fatalf("[%s] expected add(x,x) != x in free commutative monoid, got %+v", ordering, neqDec)
		}
	}

	// 3. Full Abelian Group (0 + x = x, neg(x) + x = 0, (x + y) + z = x + (y + z), x + y = y + x)
	//    under BOTH LPO and KBO!
	for _, ordering := range []string{"lpo", "kbo"} {
		ab, err := CompleteEquationalTheory(EquationalTheorySpec{
			Name:       "Abelian Group",
			Ordering:   ordering,
			Precedence: []string{"neg", "add", "0"},
			Variables:  []string{"x", "y", "z"},
			Equations: []Equation{
				{LHS: "add(0, x)", RHS: "x"},
				{LHS: "add(neg(x), x)", RHS: "0"},
				{LHS: "add(add(x, y), z)", RHS: "add(x, add(y, z))"},
				{LHS: "add(x, y)", RHS: "add(y, x)"},
			},
		})
		if err != nil {
			t.Fatalf("Abelian Group unfailing completion (%s) failed: %v", ordering, err)
		}
		if !ab.TerminationVerified || !ab.AxiomsJoinableVerified || !ab.ConfluenceVerified {
			t.Fatalf("Abelian Group certificates failed (%s): %+v", ordering, ab)
		}

		abEqualities := [][2]string{
			{"add(x, y)", "add(y, x)"},
			{"add(x, neg(x))", "0"},
			{"neg(neg(x))", "x"},
			{"neg(add(x, y))", "add(neg(x), neg(y))"},
			// Crucial non-adjacent cancellation test: b + (c + neg(b)) == c!
			{"add(b, add(c, neg(b)))", "c"},
			{"add(neg(add(a, b)), add(b, add(c, a)))", "c"},
		}
		for _, tc := range abEqualities {
			dec, err := DecideWordProblem(ab, tc[0], tc[1])
			if err != nil || !dec.Equal {
				t.Fatalf("Abelian Group [%s] expected %s == %s, got %+v (err=%v)\nRules=%+v\nEqs=%+v",
					ordering, tc[0], tc[1], dec, err, ab.Rules, ab.OrderedEquations)
			}
		}
		abInequality, err := DecideWordProblem(ab, "add(a, b)", "add(a, c)")
		if err != nil || abInequality.Equal {
			t.Fatalf("Abelian Group [%s] expected a+b != a+c, got %+v", ordering, abInequality)
		}
	}

	// 4. Concurrent goroutine safety check
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ord := "lpo"
			if idx%2 == 1 {
				ord = "kbo"
			}
			res, e := CompleteEquationalTheory(EquationalTheorySpec{
				Ordering:   ord,
				Precedence: []string{"neg", "add", "0"},
				Equations: []Equation{
					{LHS: "add(0, x)", RHS: "x"},
					{LHS: "add(neg(x), x)", RHS: "0"},
					{LHS: "add(add(x, y), z)", RHS: "add(x, add(y, z))"},
					{LHS: "add(x, y)", RHS: "add(y, x)"},
				},
			})
			if e != nil {
				errCh <- e
				return
			}
			dec, e := DecideWordProblem(res, "add(neg(a), add(b, a))", "b")
			if e != nil || !dec.Equal {
				errCh <- errors.New("concurrent DecideWordProblem mismatch")
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent failure: %v", e)
	}
}

func BenchmarkCompareLPOAndKBO(b *testing.B) {
	vars := []string{"x", "y", "z"}
	s, _ := ParseTerm("inv(mul(mul(x, y), z))", defaultVarSet(vars))
	t, _ := ParseTerm("mul(inv(z), mul(inv(y), inv(x)))", defaultVarSet(vars))
	prec := []string{"inv", "mul", "e"}
	kSpec := KBOSpec{
		Precedence:    prec,
		SymbolWeights: map[string]int{"inv": 0, "mul": 1, "e": 1},
		VarWeight:     1,
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if CompareLPO(s, t, prec) != OrderGreater {
			b.Fatal("unexpected LPO result")
		}
		if r, err := CompareKBO(s, t, kSpec); err != nil || r != OrderGreater {
			b.Fatal("unexpected KBO result")
		}
	}
}

func BenchmarkCompleteEquationalTheoryGroup(b *testing.B) {
	spec := EquationalTheorySpec{
		Ordering:   "lpo",
		Precedence: []string{"i", "mul", "e"},
		Variables:  []string{"x", "y", "z"},
		Equations: []Equation{
			{LHS: "mul(e, x)", RHS: "x"},
			{LHS: "mul(i(x), x)", RHS: "e"},
			{LHS: "mul(mul(x, y), z)", RHS: "mul(x, mul(y, z))"},
		},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := CompleteEquationalTheory(spec)
		if err != nil || len(res.Rules) != 10 {
			b.Fatalf("unexpected group completion: %v", err)
		}
	}
}

func BenchmarkCompleteEquationalTheoryUnfailingAbelian(b *testing.B) {
	spec := EquationalTheorySpec{
		Ordering:   "lpo",
		Precedence: []string{"neg", "add", "0"},
		Variables:  []string{"x", "y", "z"},
		Equations: []Equation{
			{LHS: "add(0, x)", RHS: "x"},
			{LHS: "add(neg(x), x)", RHS: "0"},
			{LHS: "add(add(x, y), z)", RHS: "add(x, add(y, z))"},
			{LHS: "add(x, y)", RHS: "add(y, x)"},
		},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := CompleteEquationalTheory(spec)
		if err != nil || !res.ConfluenceVerified {
			b.Fatalf("unexpected abelian completion: %v", err)
		}
	}
}
