package gentzen

import (
	"errors"
	"math/big"
	"reflect"
	"sync"
	"testing"
)

func TestSyntheticHopfFibrationJoinAndFiberTransport(t *testing.T) {
	if Version != "v0.11.0" {
		t.Fatalf("expected gentzen Version v0.11.0, got %q", Version)
	}

	ctx := NewCubicalContext()
	// Verify IntShiftEquiv(-2) and IntShiftEquiv(+3) via full VerifyCubicalEquivalence.
	witnesses := []CubicalTerm{CubicalIntLit(-2), CubicalIntLit(0), CubicalIntLit(2)}
	if err := VerifyCubicalEquivalence(ctx, IntShiftEquiv(3), witnesses, witnesses); err != nil {
		t.Fatalf("IntShiftEquiv(+3) equivalence check failed: %v", err)
	}
	if err := VerifyCubicalEquivalence(ctx, IntShiftEquiv(-2), witnesses, witnesses); err != nil {
		t.Fatalf("IntShiftEquiv(-2) equivalence check failed: %v", err)
	}

	// Verify transport around merid(loop^m) . merid(base)^{-1} shifts winding k -> k + m!
	cases := [][2]int{
		{0, 0},
		{0, 1},
		{0, -1},
		{2, 3},
		{2, -3},
		{-2, 4},
		{-1, -2},
	}
	for _, tc := range cases {
		k, m := tc[0], tc[1]
		res, err := TransportHopfFiberS1(k, m)
		if err != nil {
			t.Fatalf("TransportHopfFiberS1(%d, %d) failed: %v", k, m, err)
		}
		if !res.CubicalVerified || res.TransportedWinding != k+m || res.WindingShift != m || res.TrivialBundleWinding != k {
			t.Fatalf("unexpected Hopf transport for (k=%d, m=%d): %+v", k, m, res)
		}
	}

	// Verify H(\eta^{\circ k}) = k^2 across negative, zero, and positive degrees k,
	// confirming H(\eta) = 1 != 0 and distinguishing S^3 from S^2 x S^1 (H = 0).
	for _, k := range []int{-4, -3, -2, -1, 0, 1, 2, 3, 4} {
		rep, err := EvaluateHopfFibrationS3(HopfFibrationSpec{
			BaseDegreeK:      k,
			InitialFiberWind: 1,
			MeridianSamples:  []int{-2, -1, 0, 1, 2},
		})
		if err != nil {
			t.Fatalf("EvaluateHopfFibrationS3(k=%d) failed: %v", k, err)
		}
		wantH := k * k
		if rep.HopfInvariant != wantH || rep.FiberLinkingNumber != wantH || rep.MappingConeCupSquareCoeff != wantH {
			t.Fatalf("expected H(eta^o%d) = %d, got %+v", k, wantH, rep)
		}
		if !rep.Sphere2AsSuspS1Typechecked || !rep.JoinS1S1PushoutTypechecked || !rep.JoinEquivS3BettiVerified ||
			!reflect.DeepEqual(rep.JoinS1S1Betti, []int{1, 0, 0, 1}) ||
			!rep.MeridianTransportVerified || rep.CanonicalEtaHopfInvariant != 1 ||
			rep.TrivialS2xS1HopfInvariant != 0 || !rep.Pi3S2NontrivialConfirmed || !rep.DistinguishesS3FromS2xS1 {
			t.Fatalf("unexpected Hopf report flags for k=%d: %+v", k, rep)
		}
		for _, m := range []int{-2, -1, 0, 1, 2} {
			if rep.MeridianTransportShifts[m] != m {
				t.Fatalf("expected meridian shift +%d, got %d", m, rep.MeridianTransportShifts[m])
			}
		}
	}

	// Verify trivial bundle S^2 x S^1 -> S^2 has H = 0 and 0 meridian shift everywhere.
	trivRep, err := EvaluateHopfFibrationS3(HopfFibrationSpec{
		BaseDegreeK:      1,
		TrivialBundle:    true,
		InitialFiberWind: 2,
		MeridianSamples:  []int{-2, 0, 3},
	})
	if err != nil {
		t.Fatalf("EvaluateHopfFibrationS3(trivial) failed: %v", err)
	}
	if trivRep.HopfInvariant != 0 || !trivRep.MeridianTransportVerified ||
		trivRep.MeridianTransportShifts[-2] != 0 || trivRep.MeridianTransportShifts[3] != 0 {
		t.Fatalf("expected trivial bundle H=0 and shifts=0, got %+v", trivRep)
	}

	// Fail-closed check on out-of-range specification.
	if _, err := EvaluateHopfFibrationS3(HopfFibrationSpec{BaseDegreeK: 20000}); !errors.Is(err, ErrInvalidHopfFibrationSpec) {
		t.Fatalf("expected ErrInvalidHopfFibrationSpec, got %v", err)
	}
}

func TestJamesReducedProductAndSuspensionSplitting(t *testing.T) {
	// 1. Unit coherence e . w = w = w . e and non-commutativity of free monoid J(A).
	raw := NewJamesWord("a0", "a0", "x", "a0", "y", "", "x", "a0")
	norm := NormalizeJamesWord(raw)
	if !reflect.DeepEqual(norm.Letters, []string{"x", "y", "x"}) || norm.Stage() != 3 {
		t.Fatalf("NormalizeJamesWord mismatch: got %+v (stage %d)", norm, norm.Stage())
	}
	unit := JamesUnit("a0")
	if !ConcatJamesWords(unit, raw).EqualCanonical(norm) || !ConcatJamesWords(raw, unit).EqualCanonical(norm) {
		t.Fatalf("James unit coherence failed")
	}

	// Default basepoint "e" when omitted.
	rawDefault := JamesWord{Letters: []string{"e", "u", "e", "v", "e"}}
	normDefault := NormalizeJamesWord(rawDefault)
	if normDefault.Basepoint != "e" || !reflect.DeepEqual(normDefault.Letters, []string{"u", "v"}) {
		t.Fatalf("default 'e' unit normalization failed: %+v", normDefault)
	}

	// Order matters in J(A): [x, y] != [y, x], and [x, x] has stage 2 (not cancelled).
	xy := NewJamesWord("a0", "x", "y")
	yx := NewJamesWord("a0", "y", "x")
	xx := NewJamesWord("a0", "x", "x")
	if xy.EqualCanonical(yx) || xx.Stage() != 2 {
		t.Fatalf("expected non-commutative free monoid behavior in J(A)")
	}

	// 2. Truncated filtration J_1(S^1) -> ... -> J_6(S^1), \Omega S^2 ≃ J(S^1), and \Sigma J_m(S^1) splitting.
	rep, err := VerifyJamesSuspensionSplitting(6)
	if err != nil {
		t.Fatalf("VerifyJamesSuspensionSplitting(6) failed: %v", err)
	}
	if !rep.UnitCoherenceVerified || !rep.AssociativityVerified || !rep.CubicalOmegaSuspMapVerified ||
		!rep.AllFiltrationInclusionsOK || !rep.AllSuspensionSplittingsOK || !rep.PathLoopSpectralCrossVerified {
		t.Fatalf("unexpected James splitting report: %+v", rep)
	}
	if !reflect.DeepEqual(rep.OmegaS2BettiUpToMaxStage, []int{1, 1, 1, 1, 1, 1, 1}) {
		t.Fatalf("expected H_*(Omega S^2) = [1,1,1,1,1,1,1] through stage 6, got %v", rep.OmegaS2BettiUpToMaxStage)
	}
	if len(rep.Stages) != 6 || !reflect.DeepEqual(rep.Stages[3].BettiSuspJkS1, []int{1, 0, 1, 1, 1, 1}) {
		t.Fatalf("unexpected Sigma J_4(S^1) Betti numbers: %+v", rep.Stages)
	}

	// Fail-closed stage check.
	if _, err := VerifyJamesSuspensionSplitting(0); !errors.Is(err, ErrInvalidJamesStage) {
		t.Fatalf("expected ErrInvalidJamesStage for stage 0, got %v", err)
	}
}

func TestFilteredCochainComplexAndSerreSpectralSequence(t *testing.T) {
	// 1. Sharp separation: Hopf fibration S^1 -> S^3 -> S^2 vs trivial bundle S^1 -> S^2 x S^1 -> S^2!
	hopfSS, err := ComputeSpectralSequence(BuildHopfSerreSpectralModel())
	if err != nil {
		t.Fatalf("ComputeSpectralSequence(Hopf) failed: %v", err)
	}
	trivSS, err := ComputeSpectralSequence(BuildTrivialProductS2xS1SpectralModel())
	if err != nil {
		t.Fatalf("ComputeSpectralSequence(Trivial) failed: %v", err)
	}

	if !hopfSS.TotalDSquaredZero || !hopfSS.FiltrationCompatible || !hopfSS.ConvergedVerified {
		t.Fatalf("Hopf spectral sequence invariants failed: %+v", hopfSS)
	}
	if !trivSS.TotalDSquaredZero || !trivSS.FiltrationCompatible || !trivSS.ConvergedVerified {
		t.Fatalf("Trivial spectral sequence invariants failed: %+v", trivSS)
	}

	// Both have identical E_2 page H^p(S^2; H^q(S^1)) supported at (0,0), (0,1), (2,0), (2,1):
	hopfE2, _ := hopfSS.PageAt(2)
	trivE2, _ := trivSS.PageAt(2)
	for _, pq := range [][2]int{{0, 0}, {0, 1}, {2, 0}, {2, 1}} {
		if hopfE2.RankAt(pq[0], pq[1]) != 1 || trivE2.RankAt(pq[0], pq[1]) != 1 {
			t.Fatalf("expected E_2^{%d,%d} == 1 on both Hopf and trivial bundle", pq[0], pq[1])
		}
	}

	// On E_2: Hopf has transgression d_2 : E_2^{0,1} -> E_2^{2,0} of rank 1, killing (0,1) and (2,0) at E_3 = E_\infty!
	if hopfE2.DiffRankAt(0, 1) != 1 || hopfSS.StabilizedPage != 3 {
		t.Fatalf("expected Hopf d_2^{0,1} rank 1 and StabilizedPage 3, got d2=%d stab=%d",
			hopfE2.DiffRankAt(0, 1), hopfSS.StabilizedPage)
	}
	if hopfSS.EInfinityRankAt(0, 0) != 1 || hopfSS.EInfinityRankAt(0, 1) != 0 ||
		hopfSS.EInfinityRankAt(2, 0) != 0 || hopfSS.EInfinityRankAt(2, 1) != 1 {
		t.Fatalf("unexpected Hopf E_infinity bidegrees: %+v", hopfSS.EInfinityBidegreeRanks)
	}
	if !reflect.DeepEqual(hopfSS.TotalCohomologyBetti, []int{1, 0, 0, 1}) ||
		!reflect.DeepEqual(hopfSS.EInfinityBettiByTotalDeg, []int{1, 0, 0, 1}) ||
		hopfSS.EulerCharacteristic != 0 {
		t.Fatalf("expected S^3 Betti [1, 0, 0, 1], got %+v", hopfSS)
	}

	// Trivial bundle has d_2 == 0, stabilizing immediately with Betti [1, 1, 1, 1] of S^2 x S^1!
	if trivE2.DiffRankAt(0, 1) != 0 || trivSS.StabilizedPage != 0 {
		t.Fatalf("expected trivial bundle d_2 == 0 and StabilizedPage 0, got d2=%d stab=%d",
			trivE2.DiffRankAt(0, 1), trivSS.StabilizedPage)
	}
	if !reflect.DeepEqual(trivSS.TotalCohomologyBetti, []int{1, 1, 1, 1}) ||
		!reflect.DeepEqual(trivSS.EInfinityBettiByTotalDeg, []int{1, 1, 1, 1}) {
		t.Fatalf("expected S^2 x S^1 Betti [1, 1, 1, 1], got %+v", trivSS)
	}

	// 2. Non-minimal filtered complex with exact rational *big.Rat coefficients (3/7, -5/11, 2/9)
	//    exercising non-zero d_0, d_1, AND d_2 simultaneously!
	subdivHopf := &FilteredCochainComplex{
		Name: "Subdivided rational Hopf complex (non-zero d_0, d_1, d_2)",
		Cells: []BidegreeCell{
			{ID: "e_0_0", P: 0, Q: 0},
			{
				ID:         "e_0_1",
				P:          0,
				Q:          1,
				Coboundary: map[string]*big.Rat{"e_2_0": big.NewRat(3, 7)},
			},
			{ID: "e_2_0", P: 2, Q: 0},
			{ID: "e_2_1", P: 2, Q: 1},
			// Acyclic vertical d_0 pair at p=0: u_0_0 -> (-5/11) v_0_1
			{
				ID:         "u_0_0",
				P:          0,
				Q:          0,
				Coboundary: map[string]*big.Rat{"v_0_1": big.NewRat(-5, 11)},
			},
			{ID: "v_0_1", P: 0, Q: 1},
			// Acyclic horizontal d_1 pair at q=0: w_1_0 -> (2/9) z_2_0
			{
				ID:         "w_1_0",
				P:          1,
				Q:          0,
				Coboundary: map[string]*big.Rat{"z_2_0": big.NewRat(2, 9)},
			},
			{ID: "z_2_0", P: 2, Q: 0},
		},
	}
	subSS, err := ComputeSpectralSequence(subdivHopf)
	if err != nil {
		t.Fatalf("subdivided rational Hopf spectral sequence failed: %v", err)
	}
	e0Sub, _ := subSS.PageAt(0)
	e1Sub, _ := subSS.PageAt(1)
	e2Sub, _ := subSS.PageAt(2)
	if e0Sub.RankAt(0, 0) != 2 || e0Sub.DiffRankAt(0, 0) != 1 {
		t.Fatalf("expected E_0^{0,0}=2 and rank(d_0^{0,0})=1, got %+v", e0Sub)
	}
	if e1Sub.RankAt(1, 0) != 1 || e1Sub.DiffRankAt(1, 0) != 1 {
		t.Fatalf("expected E_1^{1,0}=1 and rank(d_1^{1,0})=1, got %+v", e1Sub)
	}
	if e2Sub.RankAt(0, 1) != 1 || e2Sub.RankAt(2, 0) != 1 || e2Sub.DiffRankAt(0, 1) != 1 {
		t.Fatalf("expected E_2 transgression iso on subdivided Hopf, got %+v", e2Sub)
	}
	if subSS.StabilizedPage != 3 || !subSS.ConvergedVerified || !reflect.DeepEqual(subSS.TotalCohomologyBetti, []int{1, 0, 0, 1}) {
		t.Fatalf("unexpected subdivided Hopf convergence: %+v", subSS)
	}

	// 3. Higher-page differential d_4 on Quaternionic Hopf fibration S^3 -> S^7 -> S^4!
	quatSS, err := ComputeSpectralSequence(BuildQuaternionicHopfS7SpectralModel())
	if err != nil {
		t.Fatalf("Quaternionic Hopf S^7 spectral sequence failed: %v", err)
	}
	e4Quat, _ := quatSS.PageAt(4)
	if e4Quat.DiffRankAt(0, 3) != 1 || quatSS.StabilizedPage != 5 ||
		!quatSS.ConvergedVerified || !reflect.DeepEqual(quatSS.TotalCohomologyBetti, []int{1, 0, 0, 0, 0, 0, 0, 1}) {
		t.Fatalf("unexpected Quaternionic Hopf S^7 spectral sequence: %+v", quatSS)
	}

	// 4. Fail-closed checks: d^2 != 0 and filtration violation d(F^2) -> F^1!
	badD2 := &FilteredCochainComplex{
		Name: "bad_d_squared",
		Cells: []BidegreeCell{
			{ID: "c0", P: 0, Q: 0, Coboundary: map[string]*big.Rat{"c1": big.NewRat(1, 2)}},
			{ID: "c1", P: 1, Q: 0, Coboundary: map[string]*big.Rat{"c2": big.NewRat(2, 3)}},
			{ID: "c2", P: 2, Q: 0},
		},
	}
	if _, err := ComputeSpectralSequence(badD2); !errors.Is(err, ErrInvalidFilteredCochainComplex) {
		t.Fatalf("expected ErrInvalidFilteredCochainComplex on d^2 != 0, got %v", err)
	}

	badFilt := &FilteredCochainComplex{
		Name: "filtration_violation",
		Cells: []BidegreeCell{
			{ID: "high_p", P: 2, Q: 0, Coboundary: map[string]*big.Rat{"low_p": big.NewRat(1, 1)}},
			{ID: "low_p", P: 1, Q: 2},
		},
	}
	if _, err := ComputeSpectralSequence(badFilt); !errors.Is(err, ErrInvalidFilteredCochainComplex) {
		t.Fatalf("expected ErrInvalidFilteredCochainComplex on d(F^2) -> F^1, got %v", err)
	}
}

func TestVerifyHopfJamesSpectralSuiteAndConcurrentSafety(t *testing.T) {
	rep, err := VerifyHopfJamesSpectralSuite()
	if err != nil {
		t.Fatalf("VerifyHopfJamesSpectralSuite failed: %v", err)
	}
	if rep.Version != "v0.11.0" || !rep.AllChecksPassed || !rep.HopfVsTrivialBundleSeparated {
		t.Fatalf("unexpected v0.10.0 suite report: %+v", rep)
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := VerifyHopfJamesSpectralSuite()
			if e != nil {
				errCh <- e
				return
			}
			if !r.AllChecksPassed || !reflect.DeepEqual(r.HopfSerreTotalBetti, []int{1, 0, 0, 1}) {
				errCh <- errors.New("concurrent Hopf/Spectral report mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent race failure: %v", e)
	}
}

func BenchmarkEvaluateHopfFibrationS3(b *testing.B) {
	spec := HopfFibrationSpec{
		BaseDegreeK:      2,
		InitialFiberWind: 1,
		MeridianSamples:  []int{-1, 0, 1, 2},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := EvaluateHopfFibrationS3(spec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeSpectralSequence(b *testing.B) {
	hopf := BuildHopfSerreSpectralModel()
	triv := BuildTrivialProductS2xS1SpectralModel()
	quat := BuildQuaternionicHopfS7SpectralModel()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeSpectralSequence(hopf); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeSpectralSequence(triv); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeSpectralSequence(quat); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyJamesSuspensionSplitting(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyJamesSuspensionSplitting(5); err != nil {
			b.Fatal(err)
		}
	}
}
