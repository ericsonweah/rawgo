package gentzen

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

func TestCapProductLeibnizAndOrientablePoincareDuality(t *testing.T) {
	if Version != "v0.11.0" {
		t.Fatalf("expected gentzen Version v0.11.0, got %q", Version)
	}

	// 1. Explicit Alexander-Whitney Cap-Product & Leibniz verification on 2-Torus Delta-complex and 7-vertex triangulation:
	torusDelta, err := BuildTorusDeltaDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildTorusDeltaDiagonalSpec failed: %v", err)
	}
	chain2 := map[string]int{"L": 3, "U": -2}
	coch1 := map[string]int{"a": 5, "b": -4, "c": 2}
	okLeib, err := VerifyCapProductLeibniz(torusDelta, chain2, 2, coch1, 1)
	if err != nil || !okLeib {
		t.Fatalf("VerifyCapProductLeibniz failed on T^2 Delta-complex: ok=%v err=%v", okLeib, err)
	}

	pdTorusDelta, err := CertifyPoincareDuality(torusDelta)
	if err != nil {
		t.Fatalf("CertifyPoincareDuality(T^2 Delta) failed: %v", err)
	}
	if !pdTorusDelta.OrientableZ || !pdTorusDelta.IntegralPoincareDualityHolds || !pdTorusDelta.Mod2PoincareDualityHolds ||
		!reflect.DeepEqual(pdTorusDelta.IntegralCohomologyBetti, []int{1, 2, 1}) ||
		pdTorusDelta.MiddleIntersectionDetAbs != 1 {
		t.Fatalf("unexpected T^2 Delta Poincare Duality report: %+v", pdTorusDelta)
	}

	// 2. Spheres S^1, S^2, S^3:
	expectedSphereBetti := map[int][]int{
		1: {1, 1},
		2: {1, 0, 1},
		3: {1, 0, 0, 1},
	}
	for dim := 1; dim <= 3; dim++ {
		snSpec, err := BuildSphereSimplicialDiagonalSpec(dim)
		if err != nil {
			t.Fatalf("BuildSphereSimplicialDiagonalSpec(%d) failed: %v", dim, err)
		}
		pd, err := CertifyPoincareDuality(snSpec)
		if err != nil {
			t.Fatalf("CertifyPoincareDuality(S^%d) failed: %v", dim, err)
		}
		if !pd.OrientableZ || !pd.IntegralPoincareDualityHolds || !pd.Mod2PoincareDualityHolds || !pd.CapLeibnizVerified {
			t.Fatalf("S^%d failed Poincare Duality certification: %+v", dim, pd)
		}
		if !reflect.DeepEqual(pd.IntegralCohomologyBetti, expectedSphereBetti[dim]) ||
			!reflect.DeepEqual(pd.IntegralBetti, expectedSphereBetti[dim]) {
			t.Fatalf("S^%d Betti mismatch: got H^*=%v H_*=%v, want %v",
				dim, pd.IntegralCohomologyBetti, pd.IntegralBetti, expectedSphereBetti[dim])
		}
		if len(pd.FundamentalCycleZ) != dim+2 {
			t.Fatalf("expected %d top simplices in fundamental class of S^%d, got %d",
				dim+2, dim, len(pd.FundamentalCycleZ))
		}
	}

	// 3. 7-vertex Mobius triangulation of T^2 (H^* = Z, Z^2, Z) and 11-vertex genus-2 surface \Sigma_2 (H^* = Z, Z^4, Z):
	t2Simp, err := BuildTorusSimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildTorusSimplicialDiagonalSpec failed: %v", err)
	}
	pdT2, err := CertifyPoincareDuality(t2Simp)
	if err != nil {
		t.Fatalf("CertifyPoincareDuality(T^2 7-vertex) failed: %v", err)
	}
	if !pdT2.OrientableZ || !pdT2.IntegralPoincareDualityHolds || !pdT2.Mod2PoincareDualityHolds ||
		!reflect.DeepEqual(pdT2.IntegralCohomologyBetti, []int{1, 2, 1}) ||
		pdT2.EulerCharacteristic != 0 || pdT2.MiddleIntersectionDetAbs != 1 {
		t.Fatalf("unexpected 7-vertex T^2 Poincare Duality report: %+v", pdT2)
	}

	sigma2, err := BuildGenus2SurfaceSimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildGenus2SurfaceSimplicialDiagonalSpec failed: %v", err)
	}
	pdSigma2, err := CertifyPoincareDuality(sigma2)
	if err != nil {
		t.Fatalf("CertifyPoincareDuality(Sigma_2) failed: %v", err)
	}
	if !pdSigma2.OrientableZ || !pdSigma2.IntegralPoincareDualityHolds || !pdSigma2.Mod2PoincareDualityHolds ||
		!reflect.DeepEqual(pdSigma2.IntegralCohomologyBetti, []int{1, 4, 1}) ||
		pdSigma2.EulerCharacteristic != -2 || pdSigma2.MiddleIntersectionDetAbs != 1 {
		t.Fatalf("unexpected Sigma_2 Poincare Duality report: %+v", pdSigma2)
	}

	// 4. 9-vertex Kühnel minimal triangulation of CP^2:
	//    f-vector (9, 36, 84, 90, 36), H^*(CP^2; Z) = (Z, 0, Z, 0, Z), and <\alpha \smile \alpha, [CP^2]> = \pm 1!
	cp2_9, err := BuildCP2KuehnelSimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildCP2KuehnelSimplicialDiagonalSpec failed: %v", err)
	}
	pdCP2, err := CertifyPoincareDuality(cp2_9)
	if err != nil {
		t.Fatalf("CertifyPoincareDuality(CP^2_9) failed: %v", err)
	}
	if pdCP2.NumTopSimplices != 36 || !pdCP2.OrientableZ ||
		!pdCP2.IntegralPoincareDualityHolds || !pdCP2.Mod2PoincareDualityHolds ||
		!reflect.DeepEqual(pdCP2.IntegralCohomologyBetti, []int{1, 0, 1, 0, 1}) ||
		len(pdCP2.IntegralHomologyTorsion) != 0 || len(pdCP2.IntegralCohomologyTorsion) != 0 {
		t.Fatalf("unexpected Kühnel CP^2_9 Poincare Duality report: %+v", pdCP2)
	}
	if len(pdCP2.MiddleIntersectionMatrix) != 1 || len(pdCP2.MiddleIntersectionMatrix[0]) != 1 ||
		absInt(pdCP2.MiddleIntersectionMatrix[0][0]) != 1 || pdCP2.MiddleIntersectionDetAbs != 1 {
		t.Fatalf("expected <alpha cup alpha, [CP^2_9]> == +/-1, got matrix=%v detAbs=%d",
			pdCP2.MiddleIntersectionMatrix, pdCP2.MiddleIntersectionDetAbs)
	}
	// Cross-check CP^2_9 cup-product ring directly via ComputeCupProductRing:
	cp2Ring, err := ComputeCupProductRing(cp2_9)
	if err != nil {
		t.Fatalf("ComputeCupProductRing(CP^2_9) failed: %v", err)
	}
	if absInt(cp2Ring.FreeProductCoord("g_2", "g_2")) != 1 {
		t.Fatalf("expected g_2 cup g_2 == +/-1 * g_4 in H^4(CP^2_9; Z), got %d",
			cp2Ring.FreeProductCoord("g_2", "g_2"))
	}
}

func TestNonOrientableManifoldsRP2AndKleinBottlePoincareDuality(t *testing.T) {
	// 1. Real Projective Plane RP^2 (6-vertex minimal triangulation):
	//    H_*(RP^2; Z) = (Z, Z/2Z, 0) => non-orientable (Z-Poincare Duality rejected!),
	//    while F_2-Poincare Duality H^k(RP^2; F_2) ≅ F_2 ≅ H_{2-k}(RP^2; F_2) holds!
	rp2, err := BuildRP2SimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildRP2SimplicialDiagonalSpec failed: %v", err)
	}
	pdRP2, err := CertifyPoincareDuality(rp2)
	if err != nil {
		t.Fatalf("CertifyPoincareDuality(RP^2) failed: %v", err)
	}
	if pdRP2.OrientableZ || pdRP2.IntegralPoincareDualityHolds {
		t.Fatalf("expected RP^2 to be rejected as Z-non-orientable, got %+v", pdRP2)
	}
	if !pdRP2.PseudomanifoldClosedOK || !pdRP2.Mod2PoincareDualityHolds || !pdRP2.CapLeibnizVerified ||
		!reflect.DeepEqual(pdRP2.Mod2Betti, []int{1, 1, 1}) ||
		!reflect.DeepEqual(pdRP2.IntegralBetti, []int{1, 0, 0}) ||
		!reflect.DeepEqual(pdRP2.IntegralHomologyTorsion[1], []int{2}) ||
		!reflect.DeepEqual(pdRP2.IntegralCohomologyTorsion[2], []int{2}) {
		t.Fatalf("unexpected RP^2 Poincare Duality report: %+v", pdRP2)
	}

	// 2. Klein Bottle K (9-vertex triangulation):
	//    H_*(K; Z) = (Z, Z (+) Z/2Z, 0), H^*(K; Z) = (Z, Z, Z/2Z) => Z-non-orientable,
	//    while F_2-Poincare Duality holds with H^*(K; F_2) = (F_2, F_2^2, F_2)!
	klein, err := BuildKleinBottleSimplicialDiagonalSpec()
	if err != nil {
		t.Fatalf("BuildKleinBottleSimplicialDiagonalSpec failed: %v", err)
	}
	pdKlein, err := CertifyPoincareDuality(klein)
	if err != nil {
		t.Fatalf("CertifyPoincareDuality(Klein) failed: %v", err)
	}
	if pdKlein.OrientableZ || pdKlein.IntegralPoincareDualityHolds {
		t.Fatalf("expected Klein bottle K to be rejected as Z-non-orientable, got %+v", pdKlein)
	}
	if !pdKlein.PseudomanifoldClosedOK || !pdKlein.Mod2PoincareDualityHolds || !pdKlein.CapLeibnizVerified ||
		!reflect.DeepEqual(pdKlein.Mod2Betti, []int{1, 2, 1}) ||
		!reflect.DeepEqual(pdKlein.IntegralBetti, []int{1, 1, 0}) ||
		!reflect.DeepEqual(pdKlein.IntegralCohomologyBetti, []int{1, 1, 0}) ||
		!reflect.DeepEqual(pdKlein.IntegralHomologyTorsion[1], []int{2}) ||
		!reflect.DeepEqual(pdKlein.IntegralCohomologyTorsion[2], []int{2}) {
		t.Fatalf("unexpected Klein bottle Poincare Duality report: %+v", pdKlein)
	}
}

func TestConstructPostnikovTowerAndKInvariants(t *testing.T) {
	// 1. P_3(S^2) vs split product K(Z, 2) x K(Z, 3):
	p3S2, err := ConstructPostnikovTower(NewSphere2PostnikovSpec(4))
	if err != nil {
		t.Fatalf("ConstructPostnikovTower(S^2) failed: %v", err)
	}
	splitProd, err := ConstructPostnikovTower(NewSplitKZ2xKZ3PostnikovSpec())
	if err != nil {
		t.Fatalf("ConstructPostnikovTower(K(Z,2)xK(Z,3)) failed: %v", err)
	}
	if !p3S2.HasNonTrivialKInvariant || !p3S2.NonSplitFromEMProduct || !p3S2.AllFiberSequencesExact ||
		!p3S2.TruncationInvariantsVerified {
		t.Fatalf("unexpected P_4(S^2) report: %+v", p3S2)
	}
	st3S2 := p3S2.Stages[2]
	st3Split := splitProd.Stages[2]
	if st3S2.IsSplitProductStage || !st3S2.SerreTransgressionVerified ||
		!reflect.DeepEqual(st3S2.RationalBettiThroughNPlus1, []int{1, 0, 1, 0, 0}) {
		t.Fatalf("expected P_3(S^2) transgression d_4(u_3)=iota_2^2 to yield [1,0,1,0,0], got %+v", st3S2)
	}
	if !st3Split.IsSplitProductStage || !st3Split.SerreTransgressionVerified ||
		!reflect.DeepEqual(st3Split.RationalBettiThroughNPlus1, []int{1, 0, 1, 1, 1}) {
		t.Fatalf("expected split K(Z,2)xK(Z,3) to have d_4=0 and Betti [1,0,1,1,1], got %+v", st3Split)
	}

	// 2. Concrete k = Sq^2 \iota_2 in H^4(K(Z, 2); Z/2Z) and S^3 stage P_4(S^3) (Sq^2 \iota_3 in H^5(K(Z,3); Z/2Z)):
	sq2Tower, err := ConstructPostnikovTower(NewTwistedSq2PostnikovSpec())
	if err != nil {
		t.Fatalf("ConstructPostnikovTower(TwistedSq2) failed: %v", err)
	}
	if !sq2Tower.HasNonTrivialKInvariant || sq2Tower.Stages[2].KInvariant.ElementOrder != 2 ||
		!sq2Tower.Stages[2].SerreTransgressionVerified {
		t.Fatalf("unexpected TwistedSq2 Postnikov report: %+v", sq2Tower)
	}

	s3Tower, err := ConstructPostnikovTower(NewSphere3PostnikovSpec(4))
	if err != nil {
		t.Fatalf("ConstructPostnikovTower(S^3) failed: %v", err)
	}
	if !s3Tower.HasNonTrivialKInvariant || !s3Tower.AllFiberSequencesExact ||
		s3Tower.Stages[3].KInvariantDegree != 5 || s3Tower.Stages[3].KInvariant.ElementOrder != 2 ||
		!s3Tower.Stages[3].SerreTransgressionVerified {
		t.Fatalf("unexpected P_4(S^3) Postnikov report: %+v", s3Tower)
	}

	// 3. Eilenberg-MacLane K(Z, 2) tower has all zero k-invariants, and invalid non-abelian higher stage fails closed:
	emTower, err := ConstructPostnikovTower(NewEMSpacePostnikovSpec(GroupZ(), 2, 4))
	if err != nil || emTower.HasNonTrivialKInvariant || !emTower.AllFiberSequencesExact {
		t.Fatalf("unexpected K(Z,2) Postnikov report: rep=%+v err=%v", emTower, err)
	}
	badSpec := PostnikovTowerSpec{
		SpaceName:     "InvalidNonAbelianStage2",
		TruncationDim: 2,
		SimpleSpace:   true,
		Stages: []PostnikovStageInput{
			{Dim: 2, HomotopyGroup: AbelianGroupSpec{Name: "F_2", NonAbelian: true}},
		},
	}
	if _, err := ConstructPostnikovTower(badSpec); !errors.Is(err, ErrInvalidPostnikovSpec) {
		t.Fatalf("expected ErrInvalidPostnikovSpec on non-abelian stage 2, got %v", err)
	}
}

func TestVerifyWhiteheadEquivalenceAndMappingConeTorsion(t *testing.T) {
	// 1. Degree +1 and -1 maps S^n -> S^n (n = 2, 3) are genuine integral homotopy equivalences:
	for _, tc := range [][2]int{{2, 1}, {2, -1}, {3, 1}, {4, -1}} {
		rep, err := VerifyWhiteheadEquivalence(NewSphereCellularMapSpec(tc[0], tc[1]))
		if err != nil {
			t.Fatalf("VerifyWhiteheadEquivalence(S^%d, deg=%d) failed: %v", tc[0], tc[1], err)
		}
		if !rep.IsIntegralHomotopyEquivalence || rep.IsRationalOnlyEquivalence ||
			!rep.MappingConeAcyclicIntegral || !rep.ConeLESConsistencyVerified {
			t.Fatalf("expected deg=%d on S^%d to be certified integral homotopy equivalence, got %+v",
				tc[1], tc[0], rep)
		}
	}

	// 2. Degree 2 map S^2 -> S^2 is a rational isomorphism (\tilde{H}_*(Cone; Q) == 0)
	//    but NOT an integral homotopy equivalence because H_2(Cone(f); Z) ≅ Z/2Z != 0!
	repDeg2, err := VerifyWhiteheadEquivalence(NewSphereCellularMapSpec(2, 2))
	if err != nil {
		t.Fatalf("VerifyWhiteheadEquivalence(S^2, deg=2) failed: %v", err)
	}
	if repDeg2.IsIntegralHomotopyEquivalence || !repDeg2.IsRationalOnlyEquivalence ||
		repDeg2.MappingConeAcyclicIntegral || !repDeg2.MappingConeAcyclicRational ||
		!repDeg2.ConeLESConsistencyVerified {
		t.Fatalf("expected deg=2 on S^2 to be rational-only equivalence, got %+v", repDeg2)
	}
	if !abelianGroupsIsomorphic(repDeg2.DegreeReports[2].MappingConeHomology, GroupZMod(2)) {
		t.Fatalf("expected H_2(Cone(deg_2)) ≅ Z/2Z, got %+v", repDeg2.DegreeReports[2].MappingConeHomology)
	}

	// 3. Simply-connected Moore space M(Z/2Z, 2) = S^2 U_2 e^3:
	//    - Identity map M -> M is certified as an integral homotopy equivalence (torsion isomorphism Z/2Z ->~ Z/2Z!)
	//    - Collapse map M -> * is rational-only (since H_*(M; Q) == H_*(*; Q)), rejected integrally!
	moore := &CellularComplex{
		Name: "M(Z/2Z, 2)",
		Cells: []CellularCell{
			{ID: "v0", Dim: 0},
			{ID: "e2", Dim: 2},
			{ID: "e3", Dim: 3, Boundary: map[string]int{"e2": 2}},
		},
	}
	pt := &CellularComplex{
		Name:  "pt",
		Cells: []CellularCell{{ID: "p0", Dim: 0}},
	}
	repMooreID, err := VerifyWhiteheadEquivalence(WhiteheadMapSpec{
		Name:   "id_Moore",
		Source: moore,
		Target: moore,
		ChainMap: map[string]map[string]int{
			"v0": {"v0": 1},
			"e2": {"e2": 1},
			"e3": {"e3": 1},
		},
	})
	if err != nil || !repMooreID.IsIntegralHomotopyEquivalence {
		t.Fatalf("expected id on M(Z/2Z, 2) to be integral homotopy equivalence: rep=%+v err=%v", repMooreID, err)
	}

	repMooreCollapse, err := VerifyWhiteheadEquivalence(WhiteheadMapSpec{
		Name:   "collapse_Moore",
		Source: moore,
		Target: pt,
		ChainMap: map[string]map[string]int{
			"v0": {"p0": 1},
		},
	})
	if err != nil {
		t.Fatalf("VerifyWhiteheadEquivalence(collapse_Moore) failed: %v", err)
	}
	if repMooreCollapse.IsIntegralHomotopyEquivalence || !repMooreCollapse.IsRationalOnlyEquivalence {
		t.Fatalf("expected collapse M(Z/2Z, 2) -> pt to be rejected integrally (rational-only), got %+v", repMooreCollapse)
	}

	// 4. Non-simply-connected space S^1 fails closed with ErrWhiteheadNotSimplyConnected:
	if _, err := VerifyWhiteheadEquivalence(NewSphereCellularMapSpec(1, 1)); !errors.Is(err, ErrWhiteheadNotSimplyConnected) {
		t.Fatalf("expected ErrWhiteheadNotSimplyConnected on S^1, got %v", err)
	}
}

func TestVerifyPostnikovWhiteheadPoincareSuiteAndConcurrentSafety(t *testing.T) {
	rep, err := VerifyPostnikovWhiteheadPoincareSuite()
	if err != nil {
		t.Fatalf("VerifyPostnikovWhiteheadPoincareSuite failed: %v", err)
	}
	if rep.Version != "v0.11.0" || !rep.AllChecksPassed || rep.CP2Kuehnel9VertexIntersectionAbs != 1 {
		t.Fatalf("unexpected v0.11.0 flagship suite report: %+v", rep)
	}

	const workers = 6
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := VerifyPostnikovWhiteheadPoincareSuite()
			if e != nil {
				errCh <- e
				return
			}
			if !r.AllChecksPassed || r.CP2Kuehnel9VertexIntersectionAbs != 1 {
				errCh <- errors.New("concurrent v0.11.0 suite mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent error: %v", e)
	}
}

func BenchmarkCertifyPoincareDualityTorus(b *testing.B) {
	t2, err := BuildTorusSimplicialDiagonalSpec()
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := CertifyPoincareDuality(t2)
		if err != nil || !rep.IntegralPoincareDualityHolds {
			b.Fatalf("unexpected error/result: %v", err)
		}
	}
}

func BenchmarkCertifyPoincareDualityCP2Kuehnel(b *testing.B) {
	cp2, err := BuildCP2KuehnelSimplicialDiagonalSpec()
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := CertifyPoincareDuality(cp2)
		if err != nil || !rep.IntegralPoincareDualityHolds {
			b.Fatalf("unexpected error/result: %v", err)
		}
	}
}

func BenchmarkConstructPostnikovTowerAndWhitehead(b *testing.B) {
	pSpec := NewSphere2PostnikovSpec(4)
	wSpec := NewSphereCellularMapSpec(3, 2)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ConstructPostnikovTower(pSpec); err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyWhiteheadEquivalence(wSpec); err != nil {
			b.Fatal(err)
		}
	}
}
