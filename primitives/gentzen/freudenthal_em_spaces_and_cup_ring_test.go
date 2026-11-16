package gentzen

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func TestSyntheticFreudenthalSuspensionAndStableSphereRange(t *testing.T) {
	if Version != "v0.11.0" {
		t.Fatalf("expected gentzen Version v0.11.0, got %q", Version)
	}

	ctx := NewCubicalContext()

	// 1. Direct CCHM cubical check of \sigma : (true =_{Bool} false) / (true =_{Bool} true) on S^0 = Bool
	//    and loop^2 on S^1 -> meridian 2-path on S^2 = \Sigma S^1!
	sigmaReflTrue, err := FreudenthalMeridianMap(ctx, CubicalBool(), CubicalTrue(), CubicalTrue(), CubicalRefl(CubicalTrue()))
	if err != nil {
		t.Fatalf("FreudenthalMeridianMap(Bool, refl) failed: %v", err)
	}
	if !CubicalDefEq(ctx, sigmaReflTrue, CubicalRefl(Merid(CubicalTrue(), CubicalBool()))) {
		t.Fatalf("expected judgmental sigma(refl) === refl(merid(true))")
	}

	sigmaLoop2, err := FreudenthalMeridianMap(ctx, CubicalS1Type(), CubicalS1Base(), CubicalS1Base(), S1LoopPower(2))
	if err != nil {
		t.Fatalf("FreudenthalMeridianMap(S^1, loop^2) failed: %v", err)
	}
	// Endpoint checks at 0 and 1 must both equal Merid(base, S^1)!
	ep0 := CubicalNormalize(ctx, CubicalPathApp(sigmaLoop2, IntervalZero()))
	ep1 := CubicalNormalize(ctx, CubicalPathApp(sigmaLoop2, IntervalOne()))
	wantMeridBase := CubicalNormalize(ctx, Merid(CubicalS1Base(), CubicalS1Type()))
	if !CubicalDefEq(ctx, ep0, wantMeridBase) || !CubicalDefEq(ctx, ep1, wantMeridBase) {
		t.Fatalf("unexpected endpoints on sigma(loop^2)")
	}

	// 2. Verify stable sphere range n = 1..6: \pi_n(S^n) ≅ Z, Degree(id)=1, Degree(susp(f))=Degree(f),
	//    [\eta] infinite order in \pi_3(S^2) ≅ Z, and \pi_4(S^3) ≅ Z/2Z with 2*[\Sigma\eta] = 0!
	stableRep, err := VerifyStableHomotopySphereRange(6)
	if err != nil {
		t.Fatalf("VerifyStableHomotopySphereRange(6) failed: %v", err)
	}
	if !stableRep.PinSnIsomorphicToZVerified ||
		!stableRep.DegreeIdentityOneVerified ||
		!stableRep.DegreeSuspensionInvariantOK ||
		!stableRep.EtaInfiniteOrderInPi3S2Verified ||
		stableRep.WhiteheadSquareCoeffOnS2xS2 != 2 ||
		!stableRep.TwoTimesSigmaEtaIsZeroVerified ||
		!stableRep.SigmaEtaNonZeroMod2Verified ||
		!stableRep.StableFirstStemZMod2Verified {
		t.Fatalf("unexpected stable homotopy sphere report: %+v", stableRep)
	}
	if stableRep.Pi3S2Group.FreeRank != 1 || !stableRep.Pi3S2Group.InfiniteOrder ||
		stableRep.Pi4S3Group.ElementOrder != 2 || !reflect.DeepEqual(stableRep.Pi4S3Group.TorsionOrders, []int{2}) {
		t.Fatalf("unexpected pi_3(S^2) vs pi_4(S^3) summary: pi3=%+v pi4=%+v",
			stableRep.Pi3S2Group, stableRep.Pi4S3Group)
	}

	// Check explicit degree functoriality across negative, zero, and positive degrees on S^4:
	for _, d := range []int{-5, -1, 0, 1, 3} {
		fRep, err := FreudenthalSuspensionEquiv(FreudenthalSpec{
			SphereDimN:   4,
			QueryDegreeK: 4,
			SampleDegree: d,
		})
		if err != nil {
			t.Fatalf("FreudenthalSuspensionEquiv(n=4, d=%d) failed: %v", d, err)
		}
		wantD := d
		if d == 0 {
			wantD = 2 // default when 0 is omitted; check computeCellularSphereMapDegree(4, 0) directly
		}
		if fRep.DegreeIdentity != 1 || fRep.DegreeSampleBeforeSusp != wantD || fRep.DegreeSampleAfterSusp != wantD {
			t.Fatalf("degree suspension mismatch for d=%d: %+v", d, fRep)
		}
	}
	degZero, err := computeCellularSphereMapDegree(4, 0)
	if err != nil || degZero != 0 {
		t.Fatalf("expected Degree(const) == 0, got %d (%v)", degZero, err)
	}

	// Fail-closed parameter validation
	if _, err := FreudenthalSuspensionEquiv(FreudenthalSpec{SphereDimN: 0, QueryDegreeK: 1}); !errors.Is(err, ErrInvalidFreudenthalSpec) {
		t.Fatalf("expected ErrInvalidFreudenthalSpec for n=0, got %v", err)
	}
}

func TestEilenbergMacLaneSpacesAndCohomologyRepresentability(t *testing.T) {
	// 1. Eckmann-Hilton enforcement: non-abelian G allowed at n=1 (BG = K(G,1)), forbidden at n >= 2!
	nonAbF2 := AbelianGroupSpec{Name: "F_2", NonAbelian: true}
	if k1NonAb, err := NewEilenbergMacLaneSpace(nonAbF2, 1); err != nil || k1NonAb.Dim != 1 {
		t.Fatalf("expected K(F_2, 1) classifying space to succeed at n=1, got %v", err)
	}
	for _, n := range []int{2, 3, 4} {
		if _, err := NewEilenbergMacLaneSpace(nonAbF2, n); !errors.Is(err, ErrEMNonAbelianHigherDim) {
			t.Fatalf("expected ErrEMNonAbelianHigherDim for non-abelian K(F_2, %d), got %v", n, err)
		}
	}

	// 2. Iterated delooping chain: \Omega K(G, 3) ≃ K(G, 2), \Omega K(G, 2) ≃ K(G, 1), \Omega K(G, 1) ≃ G!
	gMixed := NewAbelianGroup(1, 2, 3) // Z (+) Z/2Z (+) Z/3Z
	em3, err := NewEilenbergMacLaneSpace(gMixed, 3)
	if err != nil {
		t.Fatalf("NewEilenbergMacLaneSpace(3) failed: %v", err)
	}
	if em3.Connectivity != 2 || em3.TruncationLevel != 3 {
		t.Fatalf("unexpected connectivity/truncation on K(G, 3): %+v", em3)
	}
	em2, err := em3.LoopSpace()
	if err != nil || em2.Dim != 2 || em2.Connectivity != 1 {
		t.Fatalf("LoopSpace K(G,3)->K(G,2) failed: %+v (%v)", em2, err)
	}
	em1, err := em2.LoopSpace()
	if err != nil || em1.Dim != 1 || em1.Connectivity != 0 {
		t.Fatalf("LoopSpace K(G,2)->K(G,1) failed: %+v (%v)", em1, err)
	}
	em0, err := em1.LoopSpace()
	if err != nil || em0.Dim != 0 {
		t.Fatalf("LoopSpace K(G,1)->K(G,0) failed: %+v (%v)", em0, err)
	}

	// 3. Cohomology representability [X, K(G, n)]_* ≅ H^n(X; G) across T^2, RP^2, and CP^2!
	torusSpec, err := BuildTorusDeltaDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildTorusDeltaDiagonalSpec failed: %v", err)
	}
	kz1, _ := NewEilenbergMacLaneSpace(GroupZ(), 1)
	kz2, _ := NewEilenbergMacLaneSpace(GroupZ(), 2)
	kzMod2_1, _ := NewEilenbergMacLaneSpace(GroupZMod(2), 1)
	kzMod2_2, _ := NewEilenbergMacLaneSpace(GroupZMod(2), 2)

	// [T^2, K(Z, 1)]_* ≅ H^1(T^2; Z) ≅ Z^2
	repT2H1, err := VerifyEMRepresentability(torusSpec.Complex, kz1)
	if err != nil {
		t.Fatalf("VerifyEMRepresentability(T^2, K(Z,1)) failed: %v", err)
	}
	if !repT2H1.HomotopyBijectionVerified || !repT2H1.UCTCrossCheckVerified || repT2H1.CohomologyGroupHnXG.FreeRank != 2 {
		t.Fatalf("expected [T^2, K(Z,1)]_* ≅ Z^2, got %+v", repT2H1)
	}

	// RP^2 torsion shift witness: H_2(RP^2; Z) == 0, H_1(RP^2; Z) == Z/2Z,
	// yet [RP^2, K(Z, 2)]_* ≅ H^2(RP^2; Z) ≅ Z/2Z (2 pointed homotopy classes!)
	// AND [RP^2, K(Z/2Z, 1)]_* ≅ H^1(RP^2; Z/2Z) ≅ Z/2Z AND [RP^2, K(Z/2Z, 2)]_* ≅ H^2(RP^2; Z/2Z) ≅ Z/2Z!
	rp2Spec, err := BuildRP2SimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildRP2SimplicialDiagonalSpec failed: %v", err)
	}
	repRP2_Z2, err := VerifyEMRepresentability(rp2Spec.Complex, kz2)
	if err != nil {
		t.Fatalf("VerifyEMRepresentability(RP^2, K(Z,2)) failed: %v", err)
	}
	if !repRP2_Z2.HomotopyBijectionVerified || !repRP2_Z2.UCTCrossCheckVerified ||
		repRP2_Z2.IntegralHomologyN.FreeRank != 0 || len(repRP2_Z2.IntegralHomologyN.TorsionOrders) != 0 ||
		repRP2_Z2.FiniteClassCount != 2 || !reflect.DeepEqual(repRP2_Z2.CohomologyGroupHnXG.TorsionOrders, []int{2}) {
		t.Fatalf("expected H_2(RP^2;Z)=0 and [RP^2, K(Z,2)]_* ≅ Z/2Z, got %+v", repRP2_Z2)
	}

	repRP2_Mod2_1, err := VerifyEMRepresentability(rp2Spec.Complex, kzMod2_1)
	if err != nil || !repRP2_Mod2_1.HomotopyBijectionVerified || repRP2_Mod2_1.FiniteClassCount != 2 {
		t.Fatalf("expected [RP^2, K(Z/2Z,1)]_* ≅ Z/2Z, got %+v (%v)", repRP2_Mod2_1, err)
	}
	repRP2_Mod2_2, err := VerifyEMRepresentability(rp2Spec.Complex, kzMod2_2)
	if err != nil || !repRP2_Mod2_2.HomotopyBijectionVerified || repRP2_Mod2_2.FiniteClassCount != 2 {
		t.Fatalf("expected [RP^2, K(Z/2Z,2)]_* ≅ Z/2Z, got %+v (%v)", repRP2_Mod2_2, err)
	}
}

func TestGradedCupProductRingCP2VsWedgeS2S4AndTorusExteriorAlgebra(t *testing.T) {
	// 1. FLAGSHIP THEOREM WITNESS: CP^2 vs S^2 \vee S^4!
	//    Both have identical integral cohomology groups [Z, 0, Z, 0, Z] (Betti [1, 0, 1, 0, 1], no torsion),
	//    yet H^*(CP^2; Z) ≅ Z[x]/(x^3) has x \smile x = y whereas H^*(S^2 \vee S^4; Z) has x \smile x = 0!
	cp2Spec := BuildCP2DiagonalSpec()
	wedgeCWSpec := BuildWedgeS2S4DiagonalSpec()

	distCW, err := DistinguishSpacesByCupRing(cp2Spec, wedgeCWSpec)
	if err != nil {
		t.Fatalf("DistinguishSpacesByCupRing(CP^2, S^2 v S^4) failed: %v", err)
	}
	if !distCW.IdenticalBettiNumbers || !distCW.IdenticalIntegralGroups ||
		!reflect.DeepEqual(distCW.RingA.Betti, []int{1, 0, 1, 0, 1}) ||
		!reflect.DeepEqual(distCW.RingB.Betti, []int{1, 0, 1, 0, 1}) {
		t.Fatalf("expected identical integral cohomology groups [1,0,1,0,1], got %+v", distCW)
	}
	if distCW.IsomorphicCupRings || !distCW.DistinguishedByCupProduct || distCW.HomotopyEquivalentPossible {
		t.Fatalf("expected CP^2 and S^2 v S^4 to be separated by cup product, got %+v", distCW)
	}
	if distCW.RingA.FreeProductCoord("g_2", "g_2") != 1 || distCW.RingB.FreeProductCoord("g_2", "g_2") != 0 {
		t.Fatalf("expected x^2 = 1*y in CP^2 and x^2 = 0 in S^2 v S^4, got CP2=%d Wedge=%d",
			distCW.RingA.FreeProductCoord("g_2", "g_2"), distCW.RingB.FreeProductCoord("g_2", "g_2"))
	}

	// Cross-check against a pure simplicial triangulation of S^2 \vee S^4 = \partial\Delta^3 \vee \partial\Delta^5
	// using genuine simplicial Alexander-Whitney front/back-face diagonals!
	simplicialS2, err := NewSimplicialComplexDiagonal("Simplicial S^2 = dDelta^3", [][]int{
		{0, 1, 2}, {0, 1, 3}, {0, 2, 3}, {1, 2, 3},
	})
	if err != nil {
		t.Fatalf("Simplicial S^2 failed: %v", err)
	}
	simplicialS4, err := NewSimplicialComplexDiagonal("Simplicial S^4 = dDelta^5", [][]int{
		{0, 1, 2, 3, 4},
		{0, 1, 2, 3, 5},
		{0, 1, 2, 4, 5},
		{0, 1, 3, 4, 5},
		{0, 2, 3, 4, 5},
		{1, 2, 3, 4, 5},
	})
	if err != nil {
		t.Fatalf("Simplicial S^4 failed: %v", err)
	}
	simplicialWedgeS2S4, err := WedgeDiagonalSpecs("Simplicial (S^2 vee S^4)", simplicialS2, simplicialS4)
	if err != nil {
		t.Fatalf("WedgeDiagonalSpecs(Simplicial S^2, Simplicial S^4) failed: %v", err)
	}
	distSimplicial, err := DistinguishSpacesByCupRing(cp2Spec, simplicialWedgeS2S4)
	if err != nil {
		t.Fatalf("DistinguishSpacesByCupRing(CP^2, Simplicial S^2 v S^4) failed: %v", err)
	}
	if !distSimplicial.IdenticalIntegralGroups || !distSimplicial.DistinguishedByCupProduct ||
		distSimplicial.HomotopyEquivalentPossible {
		t.Fatalf("expected CP^2 to separate from simplicial S^2 v S^4, got %+v", distSimplicial)
	}
	// Meanwhile, CW(S^2 v S^4) and Simplicial(S^2 v S^4) HAVE isomorphic cup rings!
	sameWedge, err := DistinguishSpacesByCupRing(wedgeCWSpec, simplicialWedgeS2S4)
	if err != nil || !sameWedge.IsomorphicCupRings {
		t.Fatalf("expected CW and Simplicial S^2 v S^4 to have isomorphic cup rings, got %+v (%v)", sameWedge, err)
	}

	// 2. 2-Torus Exterior Algebra H^*(T^2; Z) ≅ \Lambda_Z(\alpha, \beta) via BOTH \Delta-complex AW diagonal
	//    AND Cartesian Product S^1 x S^1 diagonal, plus separation from S^1 \vee S^1 \vee S^2!
	torusDelta, err := BuildTorusDeltaDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildTorusDeltaDiagonalSpec failed: %v", err)
	}
	torusRing, err := ComputeCupProductRing(torusDelta)
	if err != nil {
		t.Fatalf("ComputeCupProductRing(T^2) failed: %v", err)
	}
	if !reflect.DeepEqual(torusRing.Betti, []int{1, 2, 1}) ||
		!torusRing.DiagonalChainMapVerified || !torusRing.LeibnizCoboundaryVerified ||
		!torusRing.UnitAxiomVerified || !torusRing.AssociativityVerified || !torusRing.GradedCommutativityVerified {
		t.Fatalf("T^2 cup ring verification flags failed: %+v", torusRing)
	}
	if torusRing.FreeProductCoord("g_1_1", "g_1_1") != 0 ||
		torusRing.FreeProductCoord("g_1_2", "g_1_2") != 0 ||
		torusRing.FreeProductCoord("g_1_1", "g_1_2") != 1 ||
		torusRing.FreeProductCoord("g_1_2", "g_1_1") != -1 {
		t.Fatalf("expected exterior algebra alpha^2=0, beta^2=0, alpha u beta = 1 = -(beta u alpha), got table %+v",
			torusRing.MultiplicationTable)
	}

	// Separate T^2 from S^1 \vee S^1 \vee S^2 (which ALSO has Betti [1, 2, 1]!):
	s1Spec := BuildSphereCWDiagonalSpec(1)
	w11, _ := WedgeDiagonalSpecs("S^1 v S^1", s1Spec, s1Spec)
	w112, _ := WedgeDiagonalSpecs("S^1 v S^1 v S^2", w11, BuildSphereCWDiagonalSpec(2))
	t2VsWedge, err := DistinguishSpacesByCupRing(torusDelta, w112)
	if err != nil {
		t.Fatalf("DistinguishSpacesByCupRing(T^2, S^1 v S^1 v S^2) failed: %v", err)
	}
	if !t2VsWedge.IdenticalIntegralGroups || !t2VsWedge.DistinguishedByCupProduct || t2VsWedge.HomotopyEquivalentPossible {
		t.Fatalf("expected T^2 and S^1 v S^1 v S^2 to be separated by cup product, got %+v", t2VsWedge)
	}

	// 3. Torsion cohomology ring check on 6-vertex minimal triangulation of RP^2: H^2(RP^2; Z) ≅ Z/2Z!
	rp2Spec, err := BuildRP2SimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildRP2SimplicialDiagonalSpec failed: %v", err)
	}
	rp2Ring, err := ComputeCupProductRing(rp2Spec)
	if err != nil {
		t.Fatalf("ComputeCupProductRing(RP^2) failed: %v", err)
	}
	if !reflect.DeepEqual(rp2Ring.Betti, []int{1, 0, 0}) ||
		!reflect.DeepEqual(rp2Ring.TorsionByDegree[2], []int{2}) ||
		!rp2Ring.UnitAxiomVerified || !rp2Ring.GradedCommutativityVerified {
		t.Fatalf("expected H^*(RP^2; Z) = (Z, 0, Z/2Z), got betti=%v torsion=%v",
			rp2Ring.Betti, rp2Ring.TorsionByDegree)
	}

	// 4. Fail-closed check: broken diagonal violating \partial_\otimes o \Delta == \Delta o \partial!
	badDiag := &CellularDiagonalSpec{
		Complex: &CellularComplex{
			Name: "bad_interval_diagonal",
			Cells: []CellularCell{
				{ID: "v0", Dim: 0},
				{ID: "v1", Dim: 0},
				{ID: "e", Dim: 1, Boundary: map[string]int{"v1": 1, "v0": -1}},
			},
		},
		Diagonal: map[string][]DiagonalTensorTerm{
			"v0": {{LeftID: "v0", RightID: "v0", Coeff: 1}},
			"v1": {{LeftID: "v1", RightID: "v1", Coeff: 1}},
			// Wrong endpoints: v0 (x) e + e (x) v0 instead of v0 (x) e + e (x) v1!
			"e": {
				{LeftID: "v0", RightID: "e", Coeff: 1},
				{LeftID: "e", RightID: "v0", Coeff: 1},
			},
		},
	}
	if _, err := ComputeCupProductRing(badDiag); !errors.Is(err, ErrInvalidCupDiagonalSpec) {
		t.Fatalf("expected ErrInvalidCupDiagonalSpec on broken chain-map diagonal, got %v", err)
	}
}

func TestVerifyFreudenthalAndCupRingSuiteAndConcurrentSafety(t *testing.T) {
	rep, err := VerifyFreudenthalAndCupRingSuite()
	if err != nil {
		t.Fatalf("VerifyFreudenthalAndCupRingSuite failed: %v", err)
	}
	if rep.Version != "v0.11.0" || !rep.AllChecksPassed ||
		!rep.CP2VsWedgeS2S4SeparatedByCupRing || !rep.TorusExteriorAlgebraVerified ||
		rep.CP2CupSquareCoeff != 1 || rep.WedgeS2S4CupSquareCoeff != 0 ||
		rep.TorusAlphaCupBeta != 1 || rep.TorusBetaCupAlpha != -1 {
		t.Fatalf("unexpected v0.10.0 flagship suite report: %+v", rep)
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := VerifyFreudenthalAndCupRingSuite()
			if e != nil {
				errCh <- e
				return
			}
			if !r.AllChecksPassed || !r.CP2VsWedgeS2S4SeparatedByCupRing {
				errCh <- errors.New("concurrent v0.10.0 suite verification mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent race failure: %v", e)
	}
}

func BenchmarkFreudenthalAndStableSpheres(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyStableHomotopySphereRange(5); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyEMRepresentability(b *testing.B) {
	rp2, _ := BuildRP2SimplicialDiagonalSpec()
	kz2, _ := NewEilenbergMacLaneSpace(GroupZ(), 2)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := VerifyEMRepresentability(rp2.Complex, kz2); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeAndDistinguishCupProductRings(b *testing.B) {
	cp2 := BuildCP2DiagonalSpec()
	wedge := BuildWedgeS2S4DiagonalSpec()
	torus, _ := BuildTorusDeltaDiagonalSpec()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := DistinguishSpacesByCupRing(cp2, wedge); err != nil {
			b.Fatal(err)
		}
		if _, err := ComputeCupProductRing(torus); err != nil {
			b.Fatal(err)
		}
	}
}
