package fem

import (
	"math"
	"testing"
)

func TestDECCochainComplexAndHodgeAdjointness(t *testing.T) {
	planar, err := BuildPlanarGridComplex2D(8, 8)
	if err != nil {
		t.Fatalf("BuildPlanarGridComplex2D: %v", err)
	}
	if planar.Betti0 != 1 || planar.Betti1 != 0 || planar.EulerCharacteristic != 1 {
		t.Fatalf("expected planar grid Betti0=1 Betti1=0 chi=1, got b0=%d b1=%d chi=%d",
			planar.Betti0, planar.Betti1, planar.EulerCharacteristic)
	}

	annulus, err := BuildPuncturedAnnulusComplex2D(5, 16)
	if err != nil {
		t.Fatalf("BuildPuncturedAnnulusComplex2D: %v", err)
	}
	if annulus.Betti0 != 1 || annulus.Betti1 != 1 || annulus.EulerCharacteristic != 0 {
		t.Fatalf("expected punctured annulus Betti0=1 Betti1=1 chi=0, got b0=%d b1=%d chi=%d",
			annulus.Betti0, annulus.Betti1, annulus.EulerCharacteristic)
	}

	// Verify strict positivity of Hodge stars including obtuse triangle fallback
	obtuseVerts := [][2]float64{
		{0, 0}, {2, 0}, {1, 0.12}, {1, -0.10},
	}
	obtuseTris := [][3]int{{0, 1, 2}, {0, 3, 1}}
	obtuseSC, err := NewSimplicialComplex2D(obtuseVerts, nil, obtuseTris)
	if err != nil {
		t.Fatalf("NewSimplicialComplex2D obtuse: %v", err)
	}

	for _, sc := range []*SimplicialComplex2D{planar, annulus, obtuseSC} {
		for i, s0 := range sc.Star0 {
			if s0 <= 0 || math.IsNaN(s0) {
				t.Fatalf("Star0[%d] not strictly positive: %v", i, s0)
			}
		}
		for i, s1 := range sc.Star1 {
			if s1 <= 0 || math.IsNaN(s1) {
				t.Fatalf("Star1[%d] not strictly positive: %v", i, s1)
			}
		}
		for i, s2 := range sc.Star2 {
			if s2 <= 0 || math.IsNaN(s2) {
				t.Fatalf("Star2[%d] not strictly positive: %v", i, s2)
			}
		}

		// Exact algebraic cochain complex identity D1 * D0 == 0
		if mErr := sc.MatrixD1D0MaxAbs(); mErr != 0 {
			t.Fatalf("expected exact MatrixD1D0MaxAbs == 0, got %e", mErr)
		}

		// Basis 0-cochains e_v and dyadic 0-cochain must satisfy ||d1(d0 f)||_inf == 0 bitwise
		basisF := make([]float64, len(sc.Vertices))
		dyadicF := make([]float64, len(sc.Vertices))
		for v := range sc.Vertices {
			basisF[v] = 1.0
			d0e, err := sc.ApplyD0(basisF)
			if err != nil {
				t.Fatalf("ApplyD0: %v", err)
			}
			d1d0e, err := sc.ApplyD1(d0e)
			if err != nil {
				t.Fatalf("ApplyD1: %v", err)
			}
			for ti, val := range d1d0e {
				if val != 0 {
					t.Fatalf("basis vertex %d tri %d: expected exact 0, got %e", v, ti, val)
				}
			}
			basisF[v] = 0.0
			dyadicF[v] = float64((v*7+3)%19-9) * 0.25
		}
		d0Dyad, _ := sc.ApplyD0(dyadicF)
		d1d0Dyad, _ := sc.ApplyD1(d0Dyad)
		for ti, val := range d1d0Dyad {
			if val != 0 {
				t.Fatalf("dyadic 0-cochain tri %d: expected exact 0, got %e", ti, val)
			}
		}

		// Verify discrete codifferential adjointness:
		//   <d0 f, omega>_{star1} == <f, delta1 omega>_{star0}
		//   <d1 omega, beta>_{star2} == <omega, delta2 beta>_{star1}
		fSmooth := make([]float64, len(sc.Vertices))
		for v, p := range sc.Vertices {
			fSmooth[v] = math.Sin(1.7*p[0]+0.3) * math.Cos(2.1*p[1]-0.4)
		}
		omegaTest := make([]float64, len(sc.Edges))
		for eIdx, e := range sc.Edges {
			p0, p1 := sc.Vertices[e[0]], sc.Vertices[e[1]]
			omegaTest[eIdx] = 0.6*(p1[0]-p0[0])*math.Sin(p0[1]+p1[1]) - 0.9*(p1[1]-p0[1])*math.Cos(p0[0])
		}
		betaTest := make([]float64, len(sc.Triangles))
		for ti := range sc.Triangles {
			betaTest[ti] = math.Cos(float64(ti)*0.37 + 0.5) * sc.TriangleAreas[ti]
		}

		d0f, _ := sc.ApplyD0(fSmooth)
		del1w, _ := sc.ApplyDelta1(omegaTest)
		lhs01 := sc.InnerProduct1(d0f, omegaTest)
		rhs01 := sc.InnerProduct0(fSmooth, del1w)
		if math.Abs(lhs01-rhs01) > 1e-12 {
			t.Fatalf("delta1 adjoint mismatch: <d0 f, w>=%.15e vs <f, delta1 w>=%.15e", lhs01, rhs01)
		}

		d1w, _ := sc.ApplyD1(omegaTest)
		del2b, _ := sc.ApplyDelta2(betaTest)
		lhs12 := sc.InnerProduct2(d1w, betaTest)
		rhs12 := sc.InnerProduct1(omegaTest, del2b)
		if math.Abs(lhs12-rhs12) > 1e-12 {
			t.Fatalf("delta2 adjoint mismatch: <d1 w, b>=%.15e vs <w, delta2 b>=%.15e", lhs12, rhs12)
		}
	}
}

func TestHodgeHelmholtzDecompositionSimplyConnectedVsPuncturedAnnulus(t *testing.T) {
	// 1. Simply connected planar grid [0,1]^2 (Betti1 = 0): rotational vortex has gamma == 0!
	planar, err := BuildPlanarGridComplex2D(8, 8)
	if err != nil {
		t.Fatalf("BuildPlanarGridComplex2D: %v", err)
	}
	omegaPlanar := make([]float64, len(planar.Edges))
	for eIdx, e := range planar.Edges {
		p0, p1 := planar.Vertices[e[0]], planar.Vertices[e[1]]
		mx, my := 0.5*(p0[0]+p1[0]), 0.5*(p0[1]+p1[1])
		dx, dy := p1[0]-p0[0], p1[1]-p0[1]
		// Rotational vortex F = (-(y - 0.5), x - 0.5) + gradient grad(0.3*x^2 - 0.2*y)
		fx := -(my - 0.5) + 0.6*mx
		fy := (mx - 0.5) - 0.2
		omegaPlanar[eIdx] = fx*dx + fy*dy
	}
	resPlanar, err := DecomposeHodge1Form(planar, omegaPlanar)
	if err != nil {
		t.Fatalf("DecomposeHodge1Form planar: %v", err)
	}
	if !resPlanar.CertifiedOrthogonal {
		t.Fatalf("planar decomposition failed certification: %+v", resPlanar)
	}
	if resPlanar.EnergyCoexactSq < 1e-3 || resPlanar.EnergyHarmonicSq > 1e-22 {
		t.Fatalf("expected non-zero coexact curl and zero harmonic form on simply connected mesh, got E_co=%.6e E_harm=%.6e",
			resPlanar.EnergyCoexactSq, resPlanar.EnergyHarmonicSq)
	}

	// Verify gauge sum_i alpha_i == 0
	var sumAlpha float64
	for _, a := range resPlanar.ScalarPotential0 {
		sumAlpha += a
	}
	if math.Abs(sumAlpha) > 1e-12 {
		t.Fatalf("expected zero-mean potential gauge, got sum=%.3e", sumAlpha)
	}

	// 2. Punctured annulus (Betti1 = 1): closed irrotational vortex d(theta) around central hole!
	nRad, nAng := 5, 18
	annulus, err := BuildPuncturedAnnulusComplex2D(nRad, nAng)
	if err != nil {
		t.Fatalf("BuildPuncturedAnnulusComplex2D: %v", err)
	}

	omegaVortex := make([]float64, len(annulus.Edges))
	for eIdx, e := range annulus.Edges {
		p0, p1 := annulus.Vertices[e[0]], annulus.Vertices[e[1]]
		// Exact subtended angle around origin (0,0): d1(omegaVortex) == 0 on every triangle!
		omegaVortex[eIdx] = math.Atan2(p0[0]*p1[1]-p0[1]*p1[0], p0[0]*p1[0]+p0[1]*p1[1])
	}

	resVortex, err := DecomposeHodge1Form(annulus, omegaVortex)
	if err != nil {
		t.Fatalf("DecomposeHodge1Form annulus vortex: %v", err)
	}
	if !resVortex.CertifiedOrthogonal {
		t.Fatalf("annulus vortex decomposition failed certification: %+v", resVortex)
	}
	if resVortex.EnergyCoexactSq > 1e-24 {
		t.Fatalf("expected zero coexact curl for locally closed d(theta) vortex, got %.3e", resVortex.EnergyCoexactSq)
	}
	if resVortex.EnergyHarmonicSq < 1.0 {
		t.Fatalf("expected non-trivial harmonic 1-form energy around hole, got %.6f", resVortex.EnergyHarmonicSq)
	}
	if resVortex.HarmonicD1MaxErr >= 1e-10 || resVortex.HarmonicDelta1MaxErr >= 1e-10 || resVortex.ReconstructionMaxErr >= 1e-11 {
		t.Fatalf("harmonic bounds violated: d1=%.3e delta1=%.3e recon=%.3e",
			resVortex.HarmonicD1MaxErr, resVortex.HarmonicDelta1MaxErr, resVortex.ReconstructionMaxErr)
	}

	// Check circulation around the inner boundary ring [0, 1, ..., nAng-1] equals 2*pi for both omega and gamma!
	innerLoop := make([]int, nAng)
	for j := 0; j < nAng; j++ {
		innerLoop[j] = j
	}
	circOmega, err := annulus.CycleCirculation(innerLoop, omegaVortex)
	if err != nil {
		t.Fatalf("CycleCirculation omega: %v", err)
	}
	circHarm, err := annulus.CycleCirculation(innerLoop, resVortex.Harmonic)
	if err != nil {
		t.Fatalf("CycleCirculation harmonic: %v", err)
	}
	if math.Abs(circOmega-2*math.Pi) > 1e-12 || math.Abs(circHarm-2*math.Pi) > 1e-11 {
		t.Fatalf("expected inner loop circulation 2*pi=%.12f, got omega=%.12f gamma=%.12f",
			2*math.Pi, circOmega, circHarm)
	}

	// 3. Full 3-component mixed 1-form (exact + coexact + harmonic) on punctured annulus
	omegaMixed := make([]float64, len(annulus.Edges))
	for eIdx, e := range annulus.Edges {
		p0, p1 := annulus.Vertices[e[0]], annulus.Vertices[e[1]]
		dx, dy := p1[0]-p0[0], p1[1]-p0[1]
		mx, my := 0.5*(p0[0]+p1[0]), 0.5*(p0[1]+p1[1])
		// Harmonic vortex + non-conservative curl y^2 dx - x^2 dy + exact gradient
		omegaMixed[eIdx] = 0.8*omegaVortex[eIdx] + (my*my*dx - mx*mx*dy) + (math.Sin(p1[0]) - math.Sin(p0[0]))
	}
	resMixed, err := DecomposeHodge1Form(annulus, omegaMixed)
	if err != nil {
		t.Fatalf("DecomposeHodge1Form mixed: %v", err)
	}
	if !resMixed.CertifiedOrthogonal ||
		resMixed.EnergyExactSq < 1e-3 ||
		resMixed.EnergyCoexactSq < 1e-3 ||
		resMixed.EnergyHarmonicSq < 1e-2 {
		t.Fatalf("expected all three orthogonal Hodge components active and certified, got %+v", resMixed)
	}
	if math.Abs(resMixed.InnerExactCoexact) >= 1e-10 ||
		math.Abs(resMixed.InnerExactHarmonic) >= 1e-10 ||
		math.Abs(resMixed.InnerCoexactHarmonic) >= 1e-10 ||
		resMixed.PythagoreanEnergyErr >= 1e-10 {
		t.Fatalf("orthogonality/Pythagorean tolerances violated: %+v", resMixed)
	}
}

func TestAnalyzeFXTopologicalArbitrage(t *testing.T) {
	// 6-currency market:
	// Inner 4-currency ring 0:USD, 1:EUR, 2:GBP, 3:CHF has NO diagonal USD-GBP or EUR-CHF cross quotes (topological hole!).
	// Outer satellites 4:JPY (forming liquid 3-clique {USD, EUR, JPY}) and 5:CAD (forming liquid 3-clique {GBP, CHF, CAD}).
	currencies := []string{"USD", "EUR", "GBP", "CHF", "JPY", "CAD"}
	coords := [][2]float64{
		{-0.5, -0.5}, // 0: USD
		{0.5, -0.5},  // 1: EUR
		{0.5, 0.5},   // 2: GBP
		{-0.5, 0.5},  // 3: CHF
		{0.0, -1.2},  // 4: JPY
		{0.0, 1.2},   // 5: CAD
	}
	truePot := []float64{0.0, 0.08, 0.22, -0.05, -4.70, -0.31}
	const loopArb = 0.024 // +2.4% non-local 4-cycle arbitrage around USD->EUR->GBP->CHF->USD!

	// Construct rates so BOTH liquid triangles {0,1,4} and {2,3,5} have ZERO triangular arbitrage (d_1 omega == 0),
	// while the unquoted 4-currency hole [0, 1, 2, 3] carries +loopArb harmonic circulation!
	ratesHoleOnly := map[[2]int]float64{
		{0, 1}: (truePot[1] - truePot[0]) + 0.25*loopArb,
		{1, 2}: (truePot[2] - truePot[1]) + 0.25*loopArb,
		{2, 3}: (truePot[3] - truePot[2]) + 0.25*loopArb,
		{3, 0}: (truePot[0] - truePot[3]) + 0.25*loopArb,
		// Satellite JPY consistent with perturbed (0,1) edge so triangle (0,1,4) is curl-free:
		{0, 4}: truePot[4] - truePot[0],
		{4, 1}: (truePot[1] - truePot[4]) + 0.25*loopArb,
		// Satellite CAD consistent with perturbed (2,3) edge so triangle (2,3,5) is curl-free:
		{2, 5}: truePot[5] - truePot[2],
		{5, 3}: (truePot[3] - truePot[5]) + 0.25*loopArb,
	}
	liquidTris := [][3]int{
		{0, 1, 4}, // {USD, EUR, JPY}
		{2, 3, 5}, // {GBP, CHF, CAD}
	}

	rep, err := AnalyzeFXTopologicalArbitrage(currencies, coords, ratesHoleOnly, liquidTris)
	if err != nil {
		t.Fatalf("AnalyzeFXTopologicalArbitrage: %v", err)
	}
	if rep.Betti1 != 1 {
		t.Fatalf("expected Betti1 == 1 for 1 central 4-currency hole, got %d", rep.Betti1)
	}
	if rep.HasLocalTriangularArbitrage || rep.LocalTriangularCurlL2 > 1e-12 || rep.MaxTriangularDiscrepancy > 1e-14 {
		t.Fatalf("expected zero local triangular arbitrage when liquid 3-cliques are consistent, got %+v", rep)
	}
	if !rep.HasGlobalTopologicalArbitrage || rep.GlobalHarmonicArbitrageL2 < 1e-3 {
		t.Fatalf("expected global topological harmonic arbitrage around 4-currency hole, got %+v", rep)
	}
	if !rep.Decomposition.CertifiedOrthogonal {
		t.Fatalf("expected certified Hodge decomposition on FX complex")
	}

	// Verify that harmonic 1-form gamma preserves the EXACT 4-currency loop arbitrage circulation!
	holeCycle := []int{0, 1, 2, 3}
	circIn, err := rep.Complex.CycleCirculation(holeCycle, rep.Input1Form)
	if err != nil {
		t.Fatalf("CycleCirculation input: %v", err)
	}
	circGamma, err := rep.Complex.CycleCirculation(holeCycle, rep.Decomposition.Harmonic)
	if err != nil {
		t.Fatalf("CycleCirculation harmonic: %v", err)
	}
	if math.Abs(circIn-loopArb) > 1e-14 || math.Abs(circGamma-loopArb) > 1e-12 {
		t.Fatalf("expected 4-currency loop arbitrage %.6f isolated in gamma, got input=%.12f gamma=%.12f",
			loopArb, circIn, circGamma)
	}

	// Inject local triangular arbitrage on {USD, EUR, JPY} and verify coexact component activates cleanly
	ratesWithTriArb := make(map[[2]int]float64, len(ratesHoleOnly))
	for k, v := range ratesHoleOnly {
		ratesWithTriArb[k] = v
	}
	ratesWithTriArb[[2]int{0, 4}] += 0.015 // +1.5% triangular mispricing on {USD, EUR, JPY}
	repBoth, err := AnalyzeFXTopologicalArbitrage(currencies, coords, ratesWithTriArb, liquidTris)
	if err != nil {
		t.Fatalf("AnalyzeFXTopologicalArbitrage both: %v", err)
	}
	if !repBoth.HasLocalTriangularArbitrage || !repBoth.HasGlobalTopologicalArbitrage || !repBoth.Decomposition.CertifiedOrthogonal {
		t.Fatalf("expected both local coexact and global harmonic arbitrage certified, got %+v", repBoth)
	}
}

func BenchmarkDiscreteExteriorCalculusHodge1Form(b *testing.B) {
	sc, err := BuildPuncturedAnnulusComplex2D(6, 20)
	if err != nil {
		b.Fatal(err)
	}
	omega := make([]float64, len(sc.Edges))
	for eIdx, e := range sc.Edges {
		p0, p1 := sc.Vertices[e[0]], sc.Vertices[e[1]]
		dTheta := math.Atan2(p0[0]*p1[1]-p0[1]*p1[0], p0[0]*p1[0]+p0[1]*p1[1])
		dx, dy := p1[0]-p0[0], p1[1]-p0[1]
		mx, my := 0.5*(p0[0]+p1[0]), 0.5*(p0[1]+p1[1])
		omega[eIdx] = dTheta + 0.5*(my*dx-mx*dy) + (p1[0]*p1[0] - p0[0]*p0[0])
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := DecomposeHodge1Form(sc, omega)
		if err != nil || !res.CertifiedOrthogonal {
			b.Fatalf("DecomposeHodge1Form failed: err=%v cert=%v", err, res.CertifiedOrthogonal)
		}
	}
}
