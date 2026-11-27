package gentzen

import (
	"errors"
	"sync"
	"testing"
)

func TestDirectedSimplicialHoTTSuite(t *testing.T) {
	rep, err := VerifyDirectedHoTTSuite()
	if err != nil {
		t.Fatalf("VerifyDirectedHoTTSuite failed: %v", err)
	}
	if !rep.AllChecksPassed {
		t.Fatalf("expected all v0.7.0 Directed HoTT checks to pass, got %+v", rep)
	}
	if !rep.DirectedIntervalLatticeVerified || !rep.PathReversalRejected || rep.PathReversalError == "" {
		t.Fatalf("expected directed interval lattice & path reversal rejection verified, got %+v", rep)
	}
	if !rep.CosimplicialIdentitiesVerified || !rep.SegalInnerHornBijectionVerified || rep.Delta3AssociativityWitnessCount == 0 {
		t.Fatalf("expected cosimplicial identities, Segal inner horns, and Delta^3 witnesses verified, got %+v", rep)
	}
	if !rep.DirectedNonInvertibilityVerified || !rep.ReversibleCoreKanGroupoidVerified || rep.ReversibleCoreMorphismCount != 6 {
		t.Fatalf("expected directed non-invertibility and 6-morphism reversible core verified, got %+v", rep)
	}
	if !rep.CovariantFibrationVerified || !rep.DirectedYonedaPosetAndCategoryOK || !rep.RepresentableYonedaEmbeddingChecked {
		t.Fatalf("expected covariant fibration & Directed Yoneda verified, got %+v", rep)
	}
}

func TestDirectedIntervalMonotonicityAndSimplicialHorns(t *testing.T) {
	st, err := BuildSettlementSegalType()
	if err != nil {
		t.Fatalf("BuildSettlementSegalType failed: %v", err)
	}
	settleM, ok := st.MorphismByID("settle")
	if !ok {
		t.Fatal("missing settle morphism")
	}

	// Monotone endpoint & identity pullbacks succeed:
	d0, err := PullbackDirectedMorphism(st, settleM, "t", IntervalZero())
	if err != nil || d0.ID != "id_Pending" {
		t.Fatalf("expected pullback along 0 to yield id_Pending, got %+v (err=%v)", d0, err)
	}
	d1, err := PullbackDirectedMorphism(st, settleM, "t", IntervalOne())
	if err != nil || d1.ID != "id_Settled" {
		t.Fatalf("expected pullback along 1 to yield id_Settled, got %+v (err=%v)", d1, err)
	}
	dId, err := PullbackDirectedMorphism(st, settleM, "t", IntervalVar("t"))
	if err != nil || dId.ID != "settle" {
		t.Fatalf("expected pullback along t to yield settle, got %+v (err=%v)", dId, err)
	}

	// Non-monotone expressions with 1 - t fail closed with ErrNonMonotoneDirectedMap:
	badExprs := []IntervalExpr{
		IntervalNeg(IntervalVar("t")),
		IntervalMeet(IntervalVar("t"), IntervalNeg(IntervalVar("t"))),
		IntervalNeg(IntervalNeg(IntervalVar("t"))),
	}
	for idx, bad := range badExprs {
		if _, err := PullbackDirectedMorphism(st, settleM, "t", bad); !errors.Is(err, ErrNonMonotoneDirectedMap) {
			t.Fatalf("case %d: expected ErrNonMonotoneDirectedMap, got %v", idx, err)
		}
		if _, err := CanonicalDirectedIntervalString(bad); !errors.Is(err, ErrNonMonotoneDirectedMap) {
			t.Fatalf("case %d: expected CanonicalDirectedIntervalString to fail with ErrNonMonotoneDirectedMap, got %v", idx, err)
		}
	}

	// Non-monotone 2-cube truth table (XOR: (1,0)->1 but (1,1)->0) must fail closed:
	xorErr := ValidateMonotoneTruthTableMap(2, func(bits []int) int {
		return bits[0] ^ bits[1]
	})
	if !errors.Is(xorErr, ErrNonMonotoneDirectedMap) {
		t.Fatalf("expected XOR cube map to fail with ErrNonMonotoneDirectedMap, got %v", xorErr)
	}

	// Monotone AND/OR 2-cube truth tables succeed:
	if err := ValidateMonotoneTruthTableMap(2, func(bits []int) int { return bits[0] & bits[1] }); err != nil {
		t.Fatalf("expected AND cube map to be monotone, got %v", err)
	}
}

func TestSegalInnerHornUniquenessVsKanGroupoidSeparation(t *testing.T) {
	// 1. Genuine Z_2 groupoid (Pending <-> OnHold) IS a Kan groupoid where all outer horns fill uniquely:
	z2, err := NewSegalTypeFromCategory(DirectedCategorySpec{
		Name:    "Z2Groupoid",
		Objects: []string{"A", "B"},
		Morphisms: []DirectedMorphism{
			{ID: "id_A", Src: "A", Dst: "A"},
			{ID: "id_B", Src: "B", Dst: "B"},
			{ID: "ab", Src: "A", Dst: "B"},
			{ID: "ba", Src: "B", Dst: "A"},
		},
		Identities: map[string]string{"A": "id_A", "B": "id_B"},
		Composition: map[string]map[string]string{
			"ab": {"ba": "id_A"},
			"ba": {"ab": "id_B"},
		},
	})
	if err != nil {
		t.Fatalf("NewSegalTypeFromCategory(Z2Groupoid) failed: %v", err)
	}
	isKan, err := IsKanGroupoid(z2)
	if err != nil || !isKan {
		t.Fatalf("expected Z2Groupoid to be a Kan groupoid, got isKan=%v err=%v", isKan, err)
	}

	// 2. Broken simplicial set missing an inner horn filler or having duplicate fillers MUST fail VerifySegalCondition:
	st, err := BuildParallelRailSegalType()
	if err != nil {
		t.Fatalf("BuildParallelRailSegalType failed: %v", err)
	}
	missingFiller := *st
	missingFiller.TwoSimplices = append([]TwoSimplex(nil), st.TwoSimplices[:len(st.TwoSimplices)-1]...)
	if err := VerifySegalCondition(&missingFiller); !errors.Is(err, ErrSegalConditionViolated) {
		t.Fatalf("expected missing inner-horn filler to fail with ErrSegalConditionViolated, got %v", err)
	}

	duplicateFiller := *st
	duplicateFiller.TwoSimplices = append(append([]TwoSimplex(nil), st.TwoSimplices...), st.TwoSimplices[0])
	if err := VerifySegalCondition(&duplicateFiller); !errors.Is(err, ErrSegalConditionViolated) {
		t.Fatalf("expected duplicate inner-horn filler to fail with ErrSegalConditionViolated, got %v", err)
	}
}

func TestCovariantFibrationFunctorialityAndDirectedYoneda(t *testing.T) {
	railST, err := BuildParallelRailSegalType()
	if err != nil {
		t.Fatalf("BuildParallelRailSegalType failed: %v", err)
	}
	repSub, err := RepresentableCovariantFibration(railST, "Submitted")
	if err != nil {
		t.Fatalf("RepresentableCovariantFibration failed: %v", err)
	}

	// Break functoriality on fast_booked != finalize o fast_rail and verify fail-closed rejection:
	brokenFib := &CovariantFibration{
		Name:      "BrokenFunctoriality",
		Fibers:    repSub.Fibers,
		Transport: make(map[string]map[string]string, len(repSub.Transport)),
	}
	for k, m := range repSub.Transport {
		cp := make(map[string]string, len(m))
		for u, v := range m {
			cp[u] = v
		}
		brokenFib.Transport[k] = cp
	}
	brokenFib.Transport["fast_booked"]["id_Submitted"] = "batch_booked"
	if err := VerifyCovariantFibration(railST, brokenFib); !errors.Is(err, ErrCovariantFunctorialityViolated) {
		t.Fatalf("expected ErrCovariantFunctorialityViolated on non-functorial transport, got %v", err)
	}

	// Non-natural family of maps Hom(Submitted, x) -> Hom(Submitted, x) that swaps fast_rail/batch_rail at Cleared
	// WITHOUT swapping fast_booked/batch_booked at Booked MUST fail VerifyDirectedNaturality!
	badNat := DirectedNatTrans{
		Anchor: "Submitted",
		Components: map[string]map[string]string{
			"Submitted": {"id_Submitted": "id_Submitted"},
			"Cleared":   {"fast_rail": "batch_rail", "batch_rail": "fast_rail"},
			"Booked":    {"fast_booked": "fast_booked", "batch_booked": "batch_booked"},
		},
	}
	if err := VerifyDirectedNaturality(railST, repSub, badNat); !errors.Is(err, ErrDirectedYonedaMismatch) {
		t.Fatalf("expected ErrDirectedYonedaMismatch on non-natural transformation, got %v", err)
	}

	// Verify Directed Yoneda for Hom_A(Cleared, -) evaluated at anchor = Submitted has cardinality |Hom(Cleared, Submitted)| == 0,
	// whereas Hom_A(Submitted, -) evaluated at anchor = Cleared has cardinality |Hom(Submitted, Cleared)| == 2!
	repCleared, err := RepresentableCovariantFibration(railST, "Cleared")
	if err != nil {
		t.Fatalf("RepresentableCovariantFibration(Cleared) failed: %v", err)
	}
	yrZero, err := VerifyDirectedYoneda(railST, repCleared, "Submitted")
	if err != nil || yrZero.EnumeratedNatTransCount != 0 {
		t.Fatalf("expected 0 natural transformations Hom(Submitted,-)=>Hom(Cleared,-), got %+v (err=%v)", yrZero, err)
	}
	yrTwo, err := VerifyDirectedYoneda(railST, repSub, "Cleared")
	if err != nil || yrTwo.EnumeratedNatTransCount != 2 {
		t.Fatalf("expected 2 natural transformations Hom(Cleared,-)=>Hom(Submitted,-), got %+v (err=%v)", yrTwo, err)
	}
}

func TestDirectedHoTTConcurrentRaceSafety(t *testing.T) {
	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, err := VerifyDirectedHoTTSuite()
			if err != nil {
				errCh <- err
				return
			}
			if !rep.AllChecksPassed {
				errCh <- errors.New("VerifyDirectedHoTTSuite failed under concurrency")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent VerifyDirectedHoTTSuite failure: %v", err)
	}
}

func BenchmarkDirectedSimplicialHoTTSuite(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		rep, err := VerifyDirectedHoTTSuite()
		if err != nil || !rep.AllChecksPassed {
			b.Fatalf("VerifyDirectedHoTTSuite failed: err=%v rep=%+v", err, rep)
		}
	}
}

func BenchmarkDirectedYonedaParallelRail(b *testing.B) {
	railST, err := BuildParallelRailSegalType()
	if err != nil {
		b.Fatal(err)
	}
	repSub, err := RepresentableCovariantFibration(railST, "Submitted")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		yr, err := VerifyDirectedYoneda(railST, repSub, "Cleared")
		if err != nil || !yr.BijectionVerified || yr.EnumeratedNatTransCount != 2 {
			b.Fatalf("VerifyDirectedYoneda failed: err=%v yr=%+v", err, yr)
		}
	}
}
