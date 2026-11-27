package absinterp

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func TestOctagonStrongClosureStrengtheningAndEmptiness(t *testing.T) {
	// 1. Unary-to-binary strengthening: x in [0, 5], y in [2, 8] => x - y in [-8, 3], x + y in [2, 13]
	oct := NewOctagonState([]string{"x", "y", "z"})
	if err := oct.SetInterval("x", NewInterval(0, 5)); err != nil {
		t.Fatal(err)
	}
	if err := oct.SetInterval("y", NewInterval(2, 8)); err != nil {
		t.Fatal(err)
	}
	if !oct.StrongClosure() || oct.IsBottom() {
		t.Fatalf("expected consistent octagon after unary bounds")
	}
	if diffXY := oct.ExtractDiffInterval("x", "y"); !diffXY.Equal(NewInterval(-8, 3)) {
		t.Fatalf("expected unary-strengthened x - y in [-8, 3], got %s", diffXY)
	}
	if sumXY := oct.ExtractSumInterval("x", "y"); !sumXY.Equal(NewInterval(2, 13)) {
		t.Fatalf("expected unary-strengthened x + y in [2, 13], got %s", sumXY)
	}

	// Add z + x <= 10 and z - y >= 1 (-z + y <= -1):
	// Minimum x=0, minimum y=2 => z in [3, 10], AND adding (z + x <= 10) + (-z + y <= -1) tightens x + y <= 9!
	if err := oct.AddSumLeq("z", "x", 10); err != nil {
		t.Fatal(err)
	}
	if err := oct.AddConstraint("z", -1, "y", +1, -1); err != nil {
		t.Fatal(err)
	}
	if !oct.StrongClosure() || oct.IsBottom() {
		t.Fatalf("expected consistent octagon")
	}
	if !oct.IsStronglyClosed() {
		t.Fatalf("expected StrongClosure() to be idempotent and strongly closed")
	}
	if diffXY := oct.ExtractDiffInterval("x", "y"); !diffXY.Equal(NewInterval(-8, 3)) {
		t.Fatalf("expected strengthened x - y in [-8, 3], got %s", diffXY)
	}
	if sumXY := oct.ExtractSumInterval("x", "y"); !sumXY.Equal(NewInterval(2, 9)) {
		t.Fatalf("expected relationally tightened x + y in [2, 9], got %s", sumXY)
	}
	if zIv := oct.ExtractInterval("z"); !zIv.Equal(NewInterval(3, 10)) {
		t.Fatalf("expected transitive z in [3, 10], got %s", zIv)
	}

	// 2. Negative-cycle emptiness detection: x - y <= -1 && y - x <= -1
	badDiff := NewOctagonState([]string{"x", "y"})
	_ = badDiff.AddDiffLeq("x", "y", -1)
	_ = badDiff.AddDiffLeq("y", "x", -1)
	if badDiff.StrongClosure() || !badDiff.IsBottom() {
		t.Fatalf("expected Bottom on x - y <= -1 && y - x <= -1")
	}

	// 3. Negative-cycle emptiness detection on sums: x + y <= 3 && -x - y <= -4 (i.e. x + y >= 4)
	badSum := NewOctagonState([]string{"x", "y"})
	_ = badSum.AddConstraint("x", +1, "y", +1, 3)
	_ = badSum.AddConstraint("x", -1, "y", -1, -4)
	if badSum.StrongClosure() || !badSum.IsBottom() {
		t.Fatalf("expected Bottom on x + y <= 3 && -x - y <= -4")
	}

	// 4. Integer parity emptiness: x == y && x + y == 3 (2x == 3 has no integer solution!)
	badParity := NewOctagonState([]string{"x", "y"})
	_ = badParity.AddDiffLeq("x", "y", 0)
	_ = badParity.AddDiffLeq("y", "x", 0)
	_ = badParity.AddSumEq("x", "y", 3)
	if badParity.StrongClosure() || !badParity.IsBottom() {
		t.Fatalf("expected Bottom on integer parity contradiction x == y && x + y == 3")
	}
}

func TestOctagonTransformersJoinMeetWidenNarrowAndOverflowSafety(t *testing.T) {
	// 1. Invertible & non-invertible octagon assignments
	st := NewOctagonState([]string{"x", "y", "z"})
	_ = st.AssignConst("x", 10)
	_ = st.AssignVarOffset("y", -1, "x", 25) // y := -x + 25 => y == 15 AND x + y == 25!
	if sum := st.ExtractSumInterval("x", "y"); !sum.Equal(ConstInterval(25)) {
		t.Fatalf("expected x + y == 25 after y := -x + 25, got %s", sum)
	}
	// Invertible self-shift on both: x := x - 3, y := y + 3 => x == 7, y == 18, x + y == 25
	_ = st.AssignAddConst("x", -3)
	_ = st.AssignAddConst("y", +3)
	if !st.ExtractInterval("x").Equal(ConstInterval(7)) || !st.ExtractInterval("y").Equal(ConstInterval(18)) {
		t.Fatalf("unexpected intervals x=%s y=%s", st.ExtractInterval("x"), st.ExtractInterval("y"))
	}
	if sum := st.ExtractSumInterval("x", "y"); !sum.Equal(ConstInterval(25)) {
		t.Fatalf("expected x + y == 25 preserved, got %s", sum)
	}
	// Invertible self-reflection: z := 4, then z := -z + 10 => z == 6
	_ = st.AssignConst("z", 4)
	_ = st.AssignVarOffset("z", -1, "z", 10)
	if !st.ExtractInterval("z").Equal(ConstInterval(6)) {
		t.Fatalf("expected z == 6 after z := -z + 10, got %s", st.ExtractInterval("z"))
	}

	// 2. Join preserves strong closure & relational invariants common to both branches
	b1 := NewOctagonState([]string{"a", "b"})
	_ = b1.AssignConst("a", 80)
	_ = b1.AssignConst("b", 20)
	b2 := NewOctagonState([]string{"a", "b"})
	_ = b2.AssignConst("a", 30)
	_ = b2.AssignConst("b", 70)

	joined, err := b1.Join(b2)
	if err != nil {
		t.Fatal(err)
	}
	if !joined.IsStronglyClosed() {
		t.Fatalf("expected Join of closed octagons to be strongly closed")
	}
	if !joined.ExtractInterval("a").Equal(NewInterval(30, 80)) {
		t.Fatalf("expected joined a in [30, 80], got %s", joined.ExtractInterval("a"))
	}
	if !joined.ExtractSumInterval("a", "b").Equal(ConstInterval(100)) {
		t.Fatalf("expected joined relational invariant a + b == 100, got %s", joined.ExtractSumInterval("a", "b"))
	}

	meetEmpty, err := b1.Meet(b2)
	if err != nil || !meetEmpty.IsBottom() {
		t.Fatalf("expected disjoint Meet to be Bottom, got err=%v bottom=%v", err, meetEmpty.IsBottom())
	}

	// 3. Overflow safety on extreme int64 values
	ext := NewOctagonState([]string{"u", "v"})
	_ = ext.AddConstraint("u", +1, "v", -1, math.MaxInt64)
	_ = ext.AddConstraint("u", -1, "v", +1, math.MinInt64)
	if !ext.StrongClosure() {
		t.Fatalf("expected extreme clamped constraints without negative cycle to remain satisfiable")
	}
	if err := ext.AssignConst("missing", 1); !errors.Is(err, ErrOctagonVarNotFound) {
		t.Fatalf("expected ErrOctagonVarNotFound, got %v", err)
	}
}

func TestOctagonConservationLoopVsIntervalSeparation(t *testing.T) {
	// 1. Full dual-account transfer loop (S0 = 100, N = 100, step = 1) — zero thresholds needed!
	repFull, err := VerifyConservationLoopOctagon(100, 100, 1)
	if err != nil {
		t.Fatalf("VerifyConservationLoopOctagon(100, 100, 1) failed: %v", err)
	}
	if !repFull.OctagonConservationCertified || !repFull.OctagonAccountBoundsCertified {
		t.Fatalf("expected Octagon to certify a+b==100 and 0<=a,b<=100, got %+v", repFull)
	}
	if !repFull.OctagonExitA.Equal(ConstInterval(0)) || !repFull.OctagonExitB.Equal(ConstInterval(100)) {
		t.Fatalf("expected exact Octagon exit a=[0,0], b=[100,100], got a=%s b=%s", repFull.OctagonExitA, repFull.OctagonExitB)
	}
	if repFull.IntervalConservationCertified {
		t.Fatalf("expected non-relational Interval analysis to lose a+b==100, got %+v", repFull)
	}

	// 2. Partial transfer loop (S0 = 100, N = 37, step = 1) => a == 63, b == 37, a + b == 100
	repPart, err := VerifyConservationLoopOctagon(100, 37, 1)
	if err != nil {
		t.Fatalf("VerifyConservationLoopOctagon(100, 37, 1) failed: %v", err)
	}
	if !repPart.OctagonConservationCertified || !repPart.OctagonAccountBoundsCertified {
		t.Fatalf("expected Octagon conservation & bounds certified, got %+v", repPart)
	}
	if !repPart.OctagonExitA.Equal(ConstInterval(63)) || !repPart.OctagonExitB.Equal(ConstInterval(37)) {
		t.Fatalf("expected exact Octagon exit a=[63,63], b=[37,37], got a=%s b=%s", repPart.OctagonExitA, repPart.OctagonExitB)
	}
	if repPart.IntervalConservationCertified {
		t.Fatalf("expected Interval domain to lose conservation on partial transfer, got %+v", repPart)
	}

	// 3. Multi-unit transfer loop (S0 = 100, N = 15, step = 5) => a + b == 100 and 0 <= a, b <= 100
	repMulti, err := VerifyConservationLoopOctagon(100, 15, 5)
	if err != nil {
		t.Fatalf("VerifyConservationLoopOctagon(100, 15, 5) failed: %v", err)
	}
	if !repMulti.OctagonConservationCertified || !repMulti.OctagonAccountBoundsCertified {
		t.Fatalf("expected Octagon conservation & bounds certified on step=5, got %+v", repMulti)
	}
	if repMulti.IntervalConservationCertified {
		t.Fatalf("expected Interval domain to lose a+b==100 even with thresholds on step=5, got %+v", repMulti)
	}

	// 4. Two-pointer convergence loop: i = 0; j = 20; while i < j { i = i + 1; j = j - 1 }
	//    Proves relational invariant i + j == 20 AND exact meeting point i == 10, j == 10 at exit!
	initMeet := NewOctagonState([]string{"i", "j"})
	_ = initMeet.AssignConst("i", 0)
	_ = initMeet.AssignConst("j", 20)
	meetRep, err := AnalyzeOctagonLoop(OctagonLoopSpec{
		Initial: initMeet,
		LoopGuards: []OctagonGuard{
			{X: "i", SignX: +1, Y: "j", SignY: -1, Bound: -1}, // i - j <= -1  <=>  i < j
		},
		Body: []OctagonStmt{
			{Kind: OctStmtAssignAddConst, Dst: "i", Const: +1},
			{Kind: OctStmtAssignAddConst, Dst: "j", Const: -1},
		},
	})
	if err != nil || !meetRep.Converged {
		t.Fatalf("AnalyzeOctagonLoop(two-pointer) failed: err=%v rep=%+v", err, meetRep)
	}
	if sumIJ := meetRep.ExitState.ExtractSumInterval("i", "j"); !sumIJ.Equal(ConstInterval(20)) {
		t.Fatalf("expected i + j == 20 at exit, got %s", sumIJ)
	}
	if !meetRep.ExitState.ExtractInterval("i").Equal(ConstInterval(10)) ||
		!meetRep.ExitState.ExtractInterval("j").Equal(ConstInterval(10)) {
		t.Fatalf("expected exact exit i=10, j=10, got i=%s j=%s",
			meetRep.ExitState.ExtractInterval("i"), meetRep.ExitState.ExtractInterval("j"))
	}
}

func TestOctagonConcurrentRaceSafety(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rep, err := VerifyConservationLoopOctagon(100, int64(20+worker*5), 1)
			if err != nil {
				errCh <- err
				return
			}
			if !rep.OctagonConservationCertified || !rep.OctagonAccountBoundsCertified || rep.IntervalConservationCertified {
				errCh <- errors.New("unexpected conservation verification result under concurrency")
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent octagon failure: %v", err)
	}
}

func BenchmarkOctagonStrongClosure(b *testing.B) {
	vars := []string{"x0", "x1", "x2", "x3", "x4", "x5"}
	base := NewOctagonState(vars)
	_ = base.SetInterval("x0", NewInterval(0, 50))
	_ = base.AddDiffLeq("x1", "x0", 5)
	_ = base.AddSumEq("x1", "x2", 100)
	_ = base.AddDiffLeq("x3", "x2", -2)
	_ = base.AddSumLeq("x4", "x3", 80)
	_ = base.AddConstraint("x5", -1, "x4", +1, 10)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st := base.Clone()
		if !st.StrongClosure() {
			b.Fatal("unexpected Bottom in BenchmarkOctagonStrongClosure")
		}
	}
}

func BenchmarkOctagonConservationLoop(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyConservationLoopOctagon(100, 100, 1)
		if err != nil || !rep.OctagonConservationCertified || !rep.OctagonAccountBoundsCertified {
			b.Fatalf("VerifyConservationLoopOctagon failed: err=%v rep=%+v", err, rep)
		}
	}
}
