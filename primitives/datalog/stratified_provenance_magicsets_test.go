package datalog

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestDatalogVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version == \"v0.2.0\", got %q", Version)
	}
}

func TestTarjanSCCStratificationAndNegationCycleRejection(t *testing.T) {
	// 1. 3-predicate SCC cycle containing one negative edge: a -> b -> c -not-> a
	cyclic := NewStratifiedProgram()
	if err := cyclic.LoadProgram(`
		seed("x").
		a(X) :- seed(X), c(X).
		b(X) :- a(X).
		c(X) :- b(X), not a(X).
	`); err != nil {
		t.Fatalf("LoadProgram failed: %v", err)
	}
	if _, err := cyclic.ComputeStrata(); !errors.Is(err, ErrUnstratifiableNegationCycle) {
		t.Fatalf("expected ErrUnstratifiableNegationCycle on 3-node negative SCC, got %v", err)
	}

	// 2. Valid multi-stratum program with mutual recursion in Stratum 1 and stratified negation in Stratum 2.
	valid := NewStratifiedProgram()
	if err := valid.LoadProgram(`
		step("0", "1").
		step("1", "2").
		step("2", "3").
		step("3", "4").
		zero("0").
		banned("2").

		even(X) :- zero(X).
		odd(Y)  :- even(X), step(X, Y).
		even(Y) :- odd(X), step(X, Y).

		allowed_even(X) :- even(X), not banned(X).
	`); err != nil {
		t.Fatalf("LoadProgram valid failed: %v", err)
	}

	strata, err := valid.ComputeStrata()
	if err != nil {
		t.Fatalf("ComputeStrata failed: %v", err)
	}
	if len(strata) < 3 {
		t.Fatalf("expected >= 3 strata (EDB, mutual even/odd SCC, allowed_even), got %d", len(strata))
	}

	res, err := valid.Query(`allowed_even(Who)`)
	if err != nil {
		t.Fatalf("Query allowed_even failed: %v", err)
	}
	// Even nodes are "0", "2", "4"; "2" is banned -> {"0", "4"}.
	if len(res) != 2 || res[0]["Who"] != "0" || res[1]["Who"] != "4" {
		t.Fatalf("expected allowed_even = [0, 4], got %+v", res)
	}
}

func TestSemiNaiveDifferentialAndStratifiedGroupByAggregations(t *testing.T) {
	prog := NewStratifiedProgram()
	// Build a chain 0 -> 1 -> 2 -> ... -> 8 plus department cost/latency records for GROUP BY MIN/MAX/COUNT/SUM.
	src := `
		edge("n0", "n1", "10").
		edge("n1", "n2", "20").
		edge("n2", "n3", "15").
		edge("n0", "n2", "50").
		edge("n2", "n4", "5").
		blocked("n4").

		path(X, Y) :- edge(X, Y, C).
		path(X, Z) :- path(X, Y), path(Y, Z).

		reachable_unblocked(X, Y) :- path(X, Y), not blocked(Y).

		out_count(X, COUNT(Y)) :- reachable_unblocked(X, Y).
		min_direct_cost(X, MIN(C)) :- edge(X, Y, C).
		max_direct_cost(X, MAX(C)) :- edge(X, Y, C).
		sum_direct_cost(X, SUM(C)) :- edge(X, Y, C).
	`
	if err := prog.LoadProgram(src); err != nil {
		t.Fatalf("LoadProgram failed: %v", err)
	}

	stats, err := prog.EvaluateSemiNaive()
	if err != nil {
		t.Fatalf("EvaluateSemiNaive failed: %v", err)
	}
	if stats.DerivedIDBFacts == 0 || stats.StrataCount < 3 {
		t.Fatalf("unexpected SemiNaiveStats: %+v", stats)
	}

	// Verify n0 reaches n1, n2, n3, n4 in path, and n1, n2, n3 in reachable_unblocked -> COUNT = 3.
	cntRes, err := prog.Query(`out_count("n0", Cnt)`)
	if err != nil || len(cntRes) != 1 || cntRes[0]["Cnt"] != "3" {
		t.Fatalf("expected out_count(n0) == 3, got %+v (err=%v)", cntRes, err)
	}

	// For X="n0", direct edge costs are 10 (to n1) and 50 (to n2): MIN=10, MAX=50, SUM=60.
	minRes, _ := prog.Query(`min_direct_cost("n0", V)`)
	maxRes, _ := prog.Query(`max_direct_cost("n0", V)`)
	sumRes, _ := prog.Query(`sum_direct_cost("n0", V)`)
	if len(minRes) != 1 || minRes[0]["V"] != "10" {
		t.Fatalf("expected MIN=10, got %+v", minRes)
	}
	if len(maxRes) != 1 || maxRes[0]["V"] != "50" {
		t.Fatalf("expected MAX=50, got %+v", maxRes)
	}
	if len(sumRes) != 1 || sumRes[0]["V"] != "60" {
		t.Fatalf("expected SUM=60, got %+v", sumRes)
	}
}

func TestGreenKarvounarakisTannenWhyProvenanceSemiring(t *testing.T) {
	prog := NewStratifiedProgram()
	// Tag base EDB facts explicitly as e1..e6:
	//   - Direct shortcut a -> d [e1]
	//   - Two-hop upper branch a -> b [e2], b -> d [e3]   (monomial e2*e3)
	//   - Non-minimal detour via b -> c [e4], c -> d [e5] AND also sharing e1? Let's test:
	//     Suppose redundant path uses e1 AND e6 (`a -> d [e1]`, `d -> d [e6]` self-loop or detour `e2*e3*e6`):
	//     Then N[X] polynomial has `e1 + e2*e3 + e1*e6` while MinimalWitnessSets prunes `{e1, e6}` because `{e1}` is a strict subset!
	//   - Also test self-join `self_pair(X) :- active(X), active(X)` -> monomial `e7^2` in N[X]!
	if err := prog.LoadProgram(`
		[e1] edge("a", "d").
		[e2] edge("a", "b").
		[e3] edge("b", "d").
		[e4] edge("a", "c").
		[e5] edge("c", "d").
		[e6] tax("d").
		[e7] active("a").

		reach(X, Y) :- edge(X, Y).
		reach(X, Z) :- edge(X, Y), reach(Y, Z).
		% Non-minimal extra rule that requires both edge(a,d) [e1] and tax(d) [e6]:
		reach(X, Y) :- edge(X, Y), tax(Y).

		self_pair(X) :- active(X), active(X).
	`); err != nil {
		t.Fatalf("LoadProgram provenance failed: %v", err)
	}

	if _, err := prog.EvaluateSemiNaive(); err != nil {
		t.Fatalf("EvaluateSemiNaive failed: %v", err)
	}

	// 1. Check N[X] polynomial and minimal witness sets for reach("a", "d"):
	//    Derivations of reach("a", "d"):
	//      - base & taxed rules on (a,d): e1 + e1*e6
	//      - join a->b->d where reach(b,d) = e3 + e3*e6: e2*e3 + e2*e3*e6
	//      - join a->c->d where reach(c,d) = e5 + e5*e6: e4*e5 + e4*e5*e6
	//    All three *e6 monomials are strict supersets pruned in MinimalWitnessSets!
	why := prog.ExplainWhyProvenance("reach", []string{"a", "d"})
	if !why.Found {
		t.Fatalf("expected provenance explanation for reach(a, d)")
	}
	if why.PolynomialString != "e1 + e1*e6 + e2*e3 + e2*e3*e6 + e4*e5 + e4*e5*e6" {
		t.Fatalf("expected N[X] polynomial 'e1 + e1*e6 + e2*e3 + e2*e3*e6 + e4*e5 + e4*e5*e6', got %q", why.PolynomialString)
	}
	expectedMinimal := [][]string{
		{"e1"},
		{"e2", "e3"},
		{"e4", "e5"},
	}
	if !reflect.DeepEqual(why.MinimalWitnessSets, expectedMinimal) {
		t.Fatalf("expected minimal witness sets %v, got %v (all=%v)", expectedMinimal, why.MinimalWitnessSets, why.AllWitnessSets)
	}

	// 2. Check self-join exponent in N[X]: active("a") * active("a") = e7^2, minimal witness {"e7"}.
	selfWhy := prog.ExplainWhyProvenance("self_pair", []string{"a"})
	if !selfWhy.Found || selfWhy.PolynomialString != "e7^2" {
		t.Fatalf("expected self_pair(a) polynomial 'e7^2', got %+v", selfWhy)
	}
	if !reflect.DeepEqual(selfWhy.MinimalWitnessSets, [][]string{{"e7"}}) {
		t.Fatalf("expected minimal witness [[e7]], got %v", selfWhy.MinimalWitnessSets)
	}
}

func TestMagicSetsRewritingSIPSAdornmentsAndTupleReduction(t *testing.T) {
	fullProg := NewStratifiedProgram()

	// Create 15 disconnected components, each a 9-node chain c{k}_0 -> c{k}_1 -> ... -> c{k}_8.
	// Full bottom-up transitive closure materializes 15 * (9*8/2) = 540 `anc` tuples!
	// Magic Sets for `anc("c0_0", Target)` (`bf`) or `anc(Source, "c0_8")` (`fb`) only touches component 0!
	for comp := 0; comp < 15; comp++ {
		for step := 0; step < 8; step++ {
			u := fmt.Sprintf("c%d_%d", comp, step)
			v := fmt.Sprintf("c%d_%d", comp, step+1)
			if _, err := fullProg.AddFact("parent", u, v); err != nil {
				t.Fatalf("AddFact failed: %v", err)
			}
		}
	}
	if err := fullProg.LoadProgram(`
		anc(X, Y) :- parent(X, Y).
		anc(X, Z) :- parent(X, Y), anc(Y, Z).
	`); err != nil {
		t.Fatalf("LoadProgram rules failed: %v", err)
	}

	fullStats, err := fullProg.EvaluateSemiNaive()
	if err != nil {
		t.Fatalf("full EvaluateSemiNaive failed: %v", err)
	}

	// 1. Test `bf` adornment: anc("c0_0", Target)
	bfGoal, err := ParseAtom(`anc("c0_0", Target)`)
	if err != nil {
		t.Fatalf("ParseAtom bfGoal failed: %v", err)
	}
	magicBF, err := RewriteMagicSets(fullProg, bfGoal)
	if err != nil {
		t.Fatalf("RewriteMagicSets(bf) failed: %v", err)
	}
	if magicBF.MagicInfo == nil || magicBF.MagicInfo.GoalAdornment != "bf" {
		t.Fatalf("expected 'bf' adornment metadata, got %+v", magicBF.MagicInfo)
	}

	bfStats, err := magicBF.EvaluateSemiNaive()
	if err != nil {
		t.Fatalf("magicBF EvaluateSemiNaive failed: %v", err)
	}
	fullBFAns, _ := fullProg.QueryAtom(bfGoal)
	magicBFAns, _ := magicBF.QueryAtom(bfGoal)
	if !reflect.DeepEqual(fullBFAns, magicBFAns) || len(magicBFAns) != 8 {
		t.Fatalf("bf answer mismatch: full=%v magic=%v", fullBFAns, magicBFAns)
	}
	// Full derives 540 IDB tuples; magicBF derives only 9 magic + 36 anc_bf + 8 projected = 53 (>10x fewer!).
	if bfStats.DerivedIDBFacts*5 >= fullStats.DerivedIDBFacts {
		t.Fatalf("expected dramatic tuple reduction for bf Magic Sets: magic=%d vs full=%d",
			bfStats.DerivedIDBFacts, fullStats.DerivedIDBFacts)
	}

	// 2. Test `fb` adornment: anc(Source, "c0_8")
	fbGoal, err := ParseAtom(`anc(Source, "c0_8")`)
	if err != nil {
		t.Fatalf("ParseAtom fbGoal failed: %v", err)
	}
	magicFB, err := RewriteMagicSets(fullProg, fbGoal)
	if err != nil {
		t.Fatalf("RewriteMagicSets(fb) failed: %v", err)
	}
	if magicFB.MagicInfo == nil || magicFB.MagicInfo.GoalAdornment != "fb" {
		t.Fatalf("expected 'fb' adornment metadata, got %+v", magicFB.MagicInfo)
	}

	fbStats, err := magicFB.EvaluateSemiNaive()
	if err != nil {
		t.Fatalf("magicFB EvaluateSemiNaive failed: %v", err)
	}
	fullFBAns, _ := fullProg.QueryAtom(fbGoal)
	magicFBAns, _ := magicFB.QueryAtom(fbGoal)
	if !reflect.DeepEqual(fullFBAns, magicFBAns) || len(magicFBAns) != 8 {
		t.Fatalf("fb answer mismatch: full=%v magic=%v", fullFBAns, magicFBAns)
	}
	// magicFB derives only 1 seed + 8 anc_fb + 8 projected = 16 IDB tuples vs 540 (>30x fewer!).
	if fbStats.DerivedIDBFacts*10 >= fullStats.DerivedIDBFacts {
		t.Fatalf("expected dramatic tuple reduction for fb Magic Sets: magic=%d vs full=%d",
			fbStats.DerivedIDBFacts, fullStats.DerivedIDBFacts)
	}
}

func BenchmarkDatalogMagicSetsVsFullBottomUp(b *testing.B) {
	baseProg := NewStratifiedProgram()
	for comp := 0; comp < 12; comp++ {
		for step := 0; step < 8; step++ {
			_, _ = baseProg.AddFact("parent", fmt.Sprintf("c%d_%d", comp, step), fmt.Sprintf("c%d_%d", comp, step+1))
		}
	}
	_ = baseProg.LoadProgram(`
		anc(X, Y) :- parent(X, Y).
		anc(X, Z) :- parent(X, Y), anc(Y, Z).
	`)
	goal, _ := ParseAtom(`anc("c0_0", Target)`)

	b.Run("FullBottomUpSemiNaive", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			baseProg.evaluated = false
			if _, err := baseProg.EvaluateSemiNaive(); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("MagicSetsRewrittenSemiNaive", func(b *testing.B) {
		rewritten, err := RewriteMagicSets(baseProg, goal)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rewritten.evaluated = false
			if _, err := rewritten.EvaluateSemiNaive(); err != nil {
				b.Fatal(err)
			}
		}
	})
}
