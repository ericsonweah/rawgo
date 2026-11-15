package fem

import (
	"math"
	"testing"
)

func TestDEC3DCochainNilpotenceHodgeStarsAndConstantL2Consistency(t *testing.T) {
	cube, err := BuildCubeTetrahedralComplex3D(3, 3, 3)
	if err != nil {
		t.Fatalf("BuildCubeTetrahedralComplex3D: %v", err)
	}
	torusEven, err := BuildSolidTorusComplex3D(8, 2)
	if err != nil {
		t.Fatalf("BuildSolidTorusComplex3D(8,2): %v", err)
	}
	torusOdd, err := BuildSolidTorusComplex3D(7, 1)
	if err != nil {
		t.Fatalf("BuildSolidTorusComplex3D(7,1): %v", err)
	}
	shell, err := BuildHollowCavityShellComplex3D(3)
	if err != nil {
		t.Fatalf("BuildHollowCavityShellComplex3D(3): %v", err)
	}

	// Deliberately obtuse/non-acute sheared mesh + inverted tetrahedra auto-orientation test
	shearedVerts := make([][3]float64, len(cube.Vertices))
	for i, p := range cube.Vertices {
		shearedVerts[i] = [3]float64{
			1.25*p[0] + 0.22*p[1] - 0.15*p[2],
			0.92*p[1] + 0.18*p[2],
			0.85 * p[2],
		}
	}
	invertedTets := make([][4]int, len(cube.Tetrahedra))
	for i, tet := range cube.Tetrahedra {
		if i%2 == 0 {
			// Invert orientation deliberately by swapping last two vertices
			invertedTets[i] = [4]int{tet[0], tet[1], tet[3], tet[2]}
		} else {
			invertedTets[i] = tet
		}
	}
	sheared, err := NewSimplicialComplex3D(shearedVerts, invertedTets)
	if err != nil {
		t.Fatalf("NewSimplicialComplex3D sheared/inverted: %v", err)
	}

	meshes := []*SimplicialComplex3D{cube, torusEven, torusOdd, shell, sheared}
	for mIdx, sc := range meshes {
		// 1. Every tetrahedron must be positively oriented det[v1-v0, v2-v0, v3-v0] > 0
		for ti, tet := range sc.Tetrahedra {
			det := tetOrientDet3D(sc.Vertices[tet[0]], sc.Vertices[tet[1]], sc.Vertices[tet[2]], sc.Vertices[tet[3]])
			if det <= 0 {
				t.Fatalf("mesh %d tet %d not positively oriented: det=%e", mIdx, ti, det)
			}
		}

		// 2. Strictly positive diagonal Hodge stars Star0, Star1, Star2, Star3 > 0
		for i, v := range sc.Star0 {
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("mesh %d Star0[%d] invalid: %v", mIdx, i, v)
			}
		}
		for i, v := range sc.Star1 {
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("mesh %d Star1[%d] invalid: %v", mIdx, i, v)
			}
		}
		for i, v := range sc.Star2 {
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("mesh %d Star2[%d] invalid: %v", mIdx, i, v)
			}
		}
		for i, v := range sc.Star3 {
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("mesh %d Star3[%d] invalid: %v", mIdx, i, v)
			}
		}

		// 3. Exact algebraic cochain nilpotence ||d_1 o d_0||_inf == 0 AND ||d_2 o d_1||_inf == 0 bitwise!
		if err10 := sc.MatrixD1D0MaxAbs(); err10 != 0 {
			t.Fatalf("mesh %d MatrixD1D0MaxAbs = %e, want exact 0", mIdx, err10)
		}
		if err21 := sc.MatrixD2D1MaxAbs(); err21 != 0 {
			t.Fatalf("mesh %d MatrixD2D1MaxAbs = %e, want exact 0", mIdx, err21)
		}

		// Also verify dyadic cochains give exact bitwise 0 under ApplyD1(ApplyD0) and ApplyD2(ApplyD1)
		dyad0 := make([]float64, len(sc.Vertices))
		for i := range dyad0 {
			dyad0[i] = float64((i*11+5)%17-8) * 0.125
		}
		d0f, _ := sc.ApplyD0(dyad0)
		d1d0f, _ := sc.ApplyD1(d0f)
		for fi, val := range d1d0f {
			if val != 0 {
				t.Fatalf("mesh %d face %d d1(d0(dyad0)) = %e, want exact 0", mIdx, fi, val)
			}
		}
		dyad1 := make([]float64, len(sc.Edges))
		for i := range dyad1 {
			dyad1[i] = float64((i*7+3)%23-11) * 0.25
		}
		d1w, _ := sc.ApplyD1(dyad1)
		d2d1w, _ := sc.ApplyD2(d1w)
		for ti, val := range d2d1w {
			if val != 0 {
				t.Fatalf("mesh %d tet %d d2(d1(dyad1)) = %e, want exact 0", mIdx, ti, val)
			}
		}

		// 4. Exact Constant-Field L^2(Omega) Inner Products across ALL k = 0, 1, 2, 3!
		vol := sc.TotalVolume
		cA, cB := 1.75, -0.65
		fA := make([]float64, len(sc.Vertices))
		fB := make([]float64, len(sc.Vertices))
		for i := range fA {
			fA[i], fB[i] = cA, cB
		}
		if err0 := math.Abs(sc.InnerProduct0(fA, fB) - cA*cB*vol); err0 > 1e-12*vol {
			t.Fatalf("mesh %d Star0 constant L2 inner product err=%e", mIdx, err0)
		}

		uVec := [3]float64{1.3, -0.7, 2.1}
		vVec := [3]float64{-0.4, 1.9, 0.8}
		wantVecIP := dot3(uVec, vVec) * vol

		wU := make([]float64, len(sc.Edges))
		wV := make([]float64, len(sc.Edges))
		for ei, e := range sc.Edges {
			ev := sub3(sc.Vertices[e[1]], sc.Vertices[e[0]])
			wU[ei] = dot3(uVec, ev)
			wV[ei] = dot3(vVec, ev)
		}
		if err1 := math.Abs(sc.InnerProduct1(wU, wV) - wantVecIP); err1 > 1e-11*vol {
			t.Fatalf("mesh %d Star1 constant 1-form L2 inner product got=%.14f want=%.14f err=%e",
				mIdx, sc.InnerProduct1(wU, wV), wantVecIP, err1)
		}

		phiU := make([]float64, len(sc.Faces))
		phiV := make([]float64, len(sc.Faces))
		for fi := range sc.Faces {
			av := sc.FaceAreaVectors[fi]
			phiU[fi] = dot3(uVec, av)
			phiV[fi] = dot3(vVec, av)
		}
		if err2 := math.Abs(sc.InnerProduct2(phiU, phiV) - wantVecIP); err2 > 1e-11*vol {
			t.Fatalf("mesh %d Star2 constant 2-form L2 inner product got=%.14f want=%.14f err=%e",
				mIdx, sc.InnerProduct2(phiU, phiV), wantVecIP, err2)
		}

		rhoA := make([]float64, len(sc.Tetrahedra))
		rhoB := make([]float64, len(sc.Tetrahedra))
		for ti, tv := range sc.TetVolumes {
			rhoA[ti] = cA * tv
			rhoB[ti] = cB * tv
		}
		if err3 := math.Abs(sc.InnerProduct3(rhoA, rhoB) - cA*cB*vol); err3 > 1e-12*vol {
			t.Fatalf("mesh %d Star3 constant 3-form L2 inner product err=%e", mIdx, err3)
		}

		// 5. Exact Codifferential Hilbert-Space Adjointness & Nilpotence delta_1 o delta_2 = 0, delta_2 o delta_3 = 0
		fTest := make([]float64, len(sc.Vertices))
		for i, p := range sc.Vertices {
			fTest[i] = math.Sin(1.3*p[0]+0.2) * math.Cos(0.9*p[1]-0.4*p[2])
		}
		wTest := make([]float64, len(sc.Edges))
		for ei, e := range sc.Edges {
			p0, p1 := sc.Vertices[e[0]], sc.Vertices[e[1]]
			wTest[ei] = (p1[0]-p0[0])*math.Cos(p0[1]+p0[2]) - 0.7*(p1[2]-p0[2])*math.Sin(p0[0])
		}
		phiTest := make([]float64, len(sc.Faces))
		for fi := range sc.Faces {
			phiTest[fi] = math.Sin(float64(fi)*0.31+0.4) * sc.FaceAreas[fi]
		}
		psiTest := make([]float64, len(sc.Tetrahedra))
		for ti := range sc.Tetrahedra {
			psiTest[ti] = math.Cos(float64(ti)*0.23-0.2) * sc.TetVolumes[ti]
		}

		d0T, _ := sc.ApplyD0(fTest)
		del1T, _ := sc.ApplyDelta1(wTest)
		if math.Abs(sc.InnerProduct1(d0T, wTest)-sc.InnerProduct0(fTest, del1T)) > 1e-11 {
			t.Fatalf("mesh %d <d0 f, w> != <f, delta1 w>", mIdx)
		}

		d1T, _ := sc.ApplyD1(wTest)
		del2T, _ := sc.ApplyDelta2(phiTest)
		if math.Abs(sc.InnerProduct2(d1T, phiTest)-sc.InnerProduct1(wTest, del2T)) > 1e-11 {
			t.Fatalf("mesh %d <d1 w, Phi> != <w, delta2 Phi>", mIdx)
		}

		d2T, _ := sc.ApplyD2(phiTest)
		del3T, _ := sc.ApplyDelta3(psiTest)
		if math.Abs(sc.InnerProduct3(d2T, psiTest)-sc.InnerProduct2(phiTest, del3T)) > 1e-11 {
			t.Fatalf("mesh %d <d2 Phi, psi> != <Phi, delta3 psi>", mIdx)
		}

		del1del2, _ := sc.ApplyDelta1(del2T)
		if sliceMaxAbs3D(del1del2) > 1e-11 {
			t.Fatalf("mesh %d ||delta1(delta2 Phi)||_inf = %e", mIdx, sliceMaxAbs3D(del1del2))
		}
		del2del3, _ := sc.ApplyDelta2(del3T)
		if sliceMaxAbs3D(del2del3) > 1e-11 {
			t.Fatalf("mesh %d ||delta2(delta3 psi)||_inf = %e", mIdx, sliceMaxAbs3D(del2del3))
		}
	}
}

func TestDEC3DCanonicalTopologiesStokesAndHodgeMaxwellDecomposition(t *testing.T) {
	// ========================================================================
	// 1. Contractible 3D Cube [0, 1]^3: Betti = (1, 0, 0, 0), chi = 1
	// ========================================================================
	cube, err := BuildCubeTetrahedralComplex3D(3, 3, 3)
	if err != nil {
		t.Fatalf("BuildCubeTetrahedralComplex3D: %v", err)
	}
	if cube.Betti0 != 1 || cube.Betti1 != 0 || cube.Betti2 != 0 || cube.Betti3 != 0 || cube.EulerCharacteristic != 1 {
		t.Fatalf("cube topology mismatch: Betti=(%d,%d,%d,%d) chi=%d, want (1,0,0,0) chi=1",
			cube.Betti0, cube.Betti1, cube.Betti2, cube.Betti3, cube.EulerCharacteristic)
	}
	if math.Abs(cube.TotalVolume-1.0) > 1e-14 {
		t.Fatalf("expected unit cube volume 1.0, got %.15f", cube.TotalVolume)
	}

	// Test exact 3D Discrete Gauss-Stokes Theorem: int_{d(Omega)} Phi == sum_T (d_2 Phi)_T
	// on an affine vector field F(x,y,z) = (2.1*x + 0.3*y, -0.7*y + 0.5*z, 1.4*z - 0.2*x), div(F) = 2.1 - 0.7 + 1.4 = 2.8!
	fluxAffine := make([]float64, len(cube.Faces))
	for fi, f := range cube.Faces {
		p0, p1, p2 := cube.Vertices[f[0]], cube.Vertices[f[1]], cube.Vertices[f[2]]
		// Exact midpoint/centroid integral for linear vector field over flat triangle: F(centroid) . areaVec
		cx := (p0[0] + p1[0] + p2[0]) / 3.0
		cy := (p0[1] + p1[1] + p2[1]) / 3.0
		cz := (p0[2] + p1[2] + p2[2]) / 3.0
		field := [3]float64{2.1*cx + 0.3*cy, -0.7*cy + 0.5*cz, 1.4*cz - 0.2*cx}
		fluxAffine[fi] = dot3(field, cube.FaceAreaVectors[fi])
	}
	d2Affine, _ := cube.ApplyD2(fluxAffine)
	var sumDivTets float64
	for ti, divT := range d2Affine {
		sumDivTets += divT
		// Per-tetrahedron exact divergence: (d_2 Phi)_T == 2.8 * |T|!
		wantTetFlux := 2.8 * cube.TetVolumes[ti]
		if math.Abs(divT-wantTetFlux) > 1e-14 {
			t.Fatalf("tet %d Stokes mismatch: got %.15f want %.15f", ti, divT, wantTetFlux)
		}
	}
	bndFlux, err := cube.BoundaryFlux(fluxAffine)
	if err != nil {
		t.Fatalf("BoundaryFlux: %v", err)
	}
	if math.Abs(bndFlux-sumDivTets) > 1e-13 || math.Abs(bndFlux-2.8) > 1e-13 {
		t.Fatalf("global 3D Stokes mismatch: bnd=%.15f sumDiv=%.15f want=2.8", bndFlux, sumDivTets)
	}

	// Test exact Kelvin-Stokes Curl Theorem on faces: int_{dF} omega == (d_1 omega)_F
	// for A(x,y,z) = (-0.5*y, 0.5*x, 0.3*x) -> curl(A) = (0, -0.3, 1.0)
	omegaCurl := make([]float64, len(cube.Edges))
	for ei, e := range cube.Edges {
		p0, p1 := cube.Vertices[e[0]], cube.Vertices[e[1]]
		mx, my := 0.5*(p0[0]+p1[0]), 0.5*(p0[1]+p1[1])
		ev := sub3(p1, p0)
		aMid := [3]float64{-0.5 * my, 0.5 * mx, 0.3 * mx}
		omegaCurl[ei] = dot3(aMid, ev)
	}
	d1Curl, _ := cube.ApplyD1(omegaCurl)
	wantCurlVec := [3]float64{0, -0.3, 1.0}
	for fi, f := range cube.Faces {
		circFace, err := cube.CycleCirculation([]int{f[0], f[1], f[2]}, omegaCurl)
		if err != nil {
			t.Fatalf("CycleCirculation face %d: %v", fi, err)
		}
		wantCirc := dot3(wantCurlVec, cube.FaceAreaVectors[fi])
		if math.Abs(circFace-d1Curl[fi]) > 1e-15 || math.Abs(d1Curl[fi]-wantCirc) > 1e-14 {
			t.Fatalf("face %d Kelvin-Stokes mismatch: circ=%.15f d1=%.15f want=%.15f", fi, circFace, d1Curl[fi], wantCirc)
		}
	}

	// Verify both Decompose3D1Form and Decompose3D2Form on contractible cube have ZERO harmonic cohomology!
	omegaCubeMix := make([]float64, len(cube.Edges))
	for ei, e := range cube.Edges {
		p0, p1 := cube.Vertices[e[0]], cube.Vertices[e[1]]
		omegaCubeMix[ei] = omegaCurl[ei] + (math.Exp(0.5*p1[0]-0.3*p1[2]) - math.Exp(0.5*p0[0]-0.3*p0[2]))
	}
	resCube1, err := cube.Decompose3D1Form(omegaCubeMix)
	if err != nil || !resCube1.CertifiedOrthogonal {
		t.Fatalf("cube Decompose3D1Form failed: err=%v res=%+v", err, resCube1)
	}
	if resCube1.EnergyHarmonicSq > 1e-22 || resCube1.EnergyExactSq < 1e-4 || resCube1.EnergyCoexactSq < 1e-4 {
		t.Fatalf("cube 1-form expected trivial H^1=0 and active exact+coexact, got %+v", resCube1)
	}

	fluxCubeMix := make([]float64, len(cube.Faces))
	for fi := range cube.Faces {
		fluxCubeMix[fi] = fluxAffine[fi] + d1Curl[fi]
	}
	resCube2, err := cube.Decompose3D2Form(fluxCubeMix)
	if err != nil || !resCube2.CertifiedOrthogonal {
		t.Fatalf("cube Decompose3D2Form failed: err=%v res=%+v", err, resCube2)
	}
	if resCube2.EnergyHarmonicSq > 1e-22 || resCube2.EnergyExactSq < 1e-4 || resCube2.EnergyCoexactSq < 1e-3 {
		t.Fatalf("cube 2-form expected trivial H^2=0 and active curl+div, got %+v", resCube2)
	}

	// ========================================================================
	// 2. 3D Solid Torus S^1 x D^2: Betti = (1, 1, 0, 0), chi = 0
	// ========================================================================
	nTor, nCr := 8, 2
	torus, err := BuildSolidTorusComplex3D(nTor, nCr)
	if err != nil {
		t.Fatalf("BuildSolidTorusComplex3D: %v", err)
	}
	if torus.Betti0 != 1 || torus.Betti1 != 1 || torus.Betti2 != 0 || torus.Betti3 != 0 || torus.EulerCharacteristic != 0 {
		t.Fatalf("torus topology mismatch: Betti=(%d,%d,%d,%d) chi=%d, want (1,1,0,0) chi=0",
			torus.Betti0, torus.Betti1, torus.Betti2, torus.Betti3, torus.EulerCharacteristic)
	}

	azim1, err := Azimuthal1Form3D(torus)
	if err != nil {
		t.Fatalf("Azimuthal1Form3D: %v", err)
	}
	omegaTorus := make([]float64, len(torus.Edges))
	for ei, e := range torus.Edges {
		p0, p1 := torus.Vertices[e[0]], torus.Vertices[e[1]]
		ev := sub3(p1, p0)
		mz := 0.5 * (p0[2] + p1[2])
		mx := 0.5 * (p0[0] + p1[0])
		// Azimuthal harmonic d(theta) + poloidal non-conservative curl (z dx - x dz) + exact potential d(sin(x+y+z))
		omegaTorus[ei] = 1.25*azim1[ei] + 0.4*(mz*ev[0]-mx*ev[2]) +
			(math.Sin(p1[0]+p1[1]+p1[2]) - math.Sin(p0[0]+p0[1]+p0[2]))
	}

	resTorus1, err := torus.Decompose3D1Form(omegaTorus)
	if err != nil || !resTorus1.CertifiedOrthogonal {
		t.Fatalf("torus Decompose3D1Form failed: err=%v res=%+v", err, resTorus1)
	}
	if resTorus1.ReconstructionMaxErr >= 1e-9 ||
		math.Abs(resTorus1.InnerExactCoexact) >= 1e-9 ||
		math.Abs(resTorus1.InnerExactHarmonic) >= 1e-9 ||
		math.Abs(resTorus1.InnerCoexactHarmonic) >= 1e-9 {
		t.Fatalf("torus 1-form orthogonality/reconstruction bounds violated: %+v", resTorus1)
	}
	if resTorus1.EnergyHarmonicSq < 1.0 || resTorus1.EnergyExactSq < 1e-2 || resTorus1.EnergyCoexactSq < 1e-3 {
		t.Fatalf("expected non-trivial azimuthal harmonic 1-form + exact + coexact on solid torus, got %+v", resTorus1)
	}

	// Verify pure d(theta) on Solid Torus has exact 2*pi circulation around S^1 preserved in gamma!
	resPureAzim, err := torus.Decompose3D1Form(azim1)
	if err != nil || !resPureAzim.CertifiedOrthogonal {
		t.Fatalf("torus pure azimuthal failed: err=%v res=%+v", err, resPureAzim)
	}
	stride := (nCr + 1) * (nCr + 1)
	torLoop := make([]int, nTor)
	for i := 0; i < nTor; i++ {
		torLoop[i] = i * stride
	}
	circGamma, err := torus.CycleCirculation(torLoop, resPureAzim.Harmonic)
	if err != nil {
		t.Fatalf("CycleCirculation torus: %v", err)
	}
	if math.Abs(circGamma-2.0*math.Pi) > 1e-9 {
		t.Fatalf("expected azimuthal harmonic circulation 2*pi=%.12f, got %.12f", 2.0*math.Pi, circGamma)
	}

	// ========================================================================
	// 3. 3D Hollow Cavitation Shell (S^2 x [0, 1]): Betti = (1, 0, 1, 0), chi = 2
	// ========================================================================
	shell, err := BuildHollowCavityShellComplex3D(3)
	if err != nil {
		t.Fatalf("BuildHollowCavityShellComplex3D(3): %v", err)
	}
	if shell.Betti0 != 1 || shell.Betti1 != 0 || shell.Betti2 != 1 || shell.Betti3 != 0 || shell.EulerCharacteristic != 2 {
		t.Fatalf("hollow shell topology mismatch: Betti=(%d,%d,%d,%d) chi=%d, want (1,0,1,0) chi=2",
			shell.Betti0, shell.Betti1, shell.Betti2, shell.Betti3, shell.EulerCharacteristic)
	}

	// Also verify 4x4x4 shell with excised 2x2x2 interior cavity (where central cavity vertex is absent!)
	shell4, err := BuildHollowCavityShellComplex3D(4)
	if err != nil {
		t.Fatalf("BuildHollowCavityShellComplex3D(4): %v", err)
	}
	if shell4.Betti0 != 1 || shell4.Betti1 != 0 || shell4.Betti2 != 1 || shell4.Betti3 != 0 || shell4.EulerCharacteristic != 2 {
		t.Fatalf("hollow shell4 topology mismatch: Betti=(%d,%d,%d,%d) chi=%d",
			shell4.Betti0, shell4.Betti1, shell4.Betti2, shell4.Betti3, shell4.EulerCharacteristic)
	}

	// Construct Van Oosterom-Strackee monopole solid-angle 2-form around cavity origin (0,0,0)
	monopole2, err := SolidAngle2Form3D(shell, [3]float64{0, 0, 0})
	if err != nil {
		t.Fatalf("SolidAngle2Form3D: %v", err)
	}
	// Verify monopole is divergence-free (d_2 monopole == 0) on every shell tetrahedron!
	d2Mono, _ := shell.ApplyD2(monopole2)
	if sliceMaxAbs3D(d2Mono) > 1e-12 {
		t.Fatalf("expected monopole solid-angle 2-form d_2 == 0 outside origin, got %e", sliceMaxAbs3D(d2Mono))
	}

	// Decompose pure monopole first to verify exact 4*pi trapped harmonic 2-form flux!
	resMono, err := shell.Decompose3D2Form(monopole2)
	if err != nil || !resMono.CertifiedOrthogonal {
		t.Fatalf("shell Decompose3D2Form monopole failed: err=%v res=%+v", err, resMono)
	}
	if resMono.EnergyCoexactSq > 1e-22 || resMono.EnergyHarmonicSq < 1.0 {
		t.Fatalf("expected non-trivial harmonic 2-form h_2 != 0 and zero coexact div, got %+v", resMono)
	}
	innerFluxH2, err := InnerCavitySurfaceFlux3D(shell, resMono.Harmonic, 1.0)
	if err != nil {
		t.Fatalf("InnerCavitySurfaceFlux3D: %v", err)
	}
	if math.Abs(innerFluxH2-4.0*math.Pi) > 1e-9 {
		t.Fatalf("expected trapped cavity harmonic 2-form Gauss flux 4*pi=%.12f, got %.12f", 4.0*math.Pi, innerFluxH2)
	}

	// Now mix all 3 components on the Hollow Cavitation Shell: monopole + exact curl d_1(A) + divergence source!
	aShell := make([]float64, len(shell.Edges))
	for ei, e := range shell.Edges {
		p0, p1 := shell.Vertices[e[0]], shell.Vertices[e[1]]
		aShell[ei] = math.Cos(p0[1]+p1[2]) * (p1[0] - p0[0])
	}
	d1AShell, _ := shell.ApplyD1(aShell)
	fluxShellMix := make([]float64, len(shell.Faces))
	for fi, f := range shell.Faces {
		p0, p1, p2 := shell.Vertices[f[0]], shell.Vertices[f[1]], shell.Vertices[f[2]]
		cx := (p0[0] + p1[0] + p2[0]) / 3.0
		cy := (p0[1] + p1[1] + p2[1]) / 3.0
		cz := (p0[2] + p1[2] + p2[2]) / 3.0
		// Radial divergence field 0.6 * (x, y, z) has constant div = 1.8 != 0!
		divPart := 0.6 * dot3([3]float64{cx, cy, cz}, shell.FaceAreaVectors[fi])
		fluxShellMix[fi] = 0.75*monopole2[fi] + d1AShell[fi] + divPart
	}
	resShellMix, err := shell.Decompose3D2Form(fluxShellMix)
	if err != nil || !resShellMix.CertifiedOrthogonal {
		t.Fatalf("shell mixed Decompose3D2Form failed: err=%v res=%+v", err, resShellMix)
	}
	if resShellMix.ReconstructionMaxErr >= 1e-9 ||
		math.Abs(resShellMix.InnerExactCoexact) >= 1e-9 ||
		math.Abs(resShellMix.InnerExactHarmonic) >= 1e-9 ||
		math.Abs(resShellMix.InnerCoexactHarmonic) >= 1e-9 ||
		resShellMix.EnergyExactSq < 1e-2 ||
		resShellMix.EnergyCoexactSq < 1e-2 ||
		resShellMix.EnergyHarmonicSq < 0.5 {
		t.Fatalf("expected all 3 Maxwell 2-form components active & certified orthogonal, got %+v", resShellMix)
	}
}

func TestAnalyze3DCrossTenorArbitrageCube(t *testing.T) {
	currencies := []string{"USD", "EUR", "GBP", "JPY"}
	tenors := []float64{1.0, 5.0, 10.0}
	creditTiers := []string{"OIS", "IG_CREDIT"}

	sc, err := BuildCrossTenorToroidalLattice3D(currencies, tenors, creditTiers)
	if err != nil {
		t.Fatalf("BuildCrossTenorToroidalLattice3D: %v", err)
	}
	if sc.Betti0 != 1 || sc.Betti1 != 1 || sc.Betti2 != 0 || sc.Betti3 != 0 {
		t.Fatalf("expected toroidal arbitrage cube Betti=(1,1,0,0), got (%d,%d,%d,%d)",
			sc.Betti0, sc.Betti1, sc.Betti2, sc.Betti3)
	}

	azim, err := Azimuthal1Form3D(sc)
	if err != nil {
		t.Fatalf("Azimuthal1Form3D: %v", err)
	}
	// Scale azimuthal 1-form so total ring circulation around USD->EUR->GBP->JPY->USD is +0.035 (+350 bps)
	const targetRingArb = 0.035
	scale := targetRingArb / (2.0 * math.Pi)

	// True node log-discount potentials across (Currency x Tenor x Credit-Tier)
	truePot := make([]float64, len(sc.Vertices))
	for c := range currencies {
		for ti, tau := range tenors {
			for k := range creditTiers {
				idx := NodeIndex3DCube(c, ti, k, len(tenors), len(creditTiers))
				baseRate := 0.02 + 0.008*float64(c) + 0.0045*float64(k)
				truePot[idx] = -baseRate * tau
			}
		}
	}

	// 1. Locally consistent swap desks (d_1 omega == 0 everywhere!) with non-local cross-currency/tenor ring arbitrage
	spreadsPureRing := make(map[[2]int]float64, len(sc.Edges))
	for ei, e := range sc.Edges {
		spreadsPureRing[e] = (truePot[e[1]] - truePot[e[0]]) + scale*azim[ei]
	}

	repRing, err := Analyze3DCrossTenorArbitrageCube(CrossTenorCubeConfig{
		Currencies:  currencies,
		Tenors:      tenors,
		CreditTiers: creditTiers,
		Complex:     sc,
		EdgeSpreads: spreadsPureRing,
	})
	if err != nil {
		t.Fatalf("Analyze3DCrossTenorArbitrageCube pure ring: %v", err)
	}
	if !repRing.Decomposition.CertifiedOrthogonal {
		t.Fatalf("arbitrage cube decomposition not certified: %+v", repRing.Decomposition)
	}
	if repRing.HasLocalButterflyArbitrage || repRing.LocalButterflyCurlL2 > 1e-11 || repRing.MaxLocalTriangleDiscrepancy > 1e-12 {
		t.Fatalf("expected zero local butterfly curl when desks are locally consistent, got %+v", repRing)
	}
	if !repRing.HasStructuralHarmonicArbitrage || math.Abs(repRing.PrimaryCurrencyRingCirculation-targetRingArb) > 1e-9 {
		t.Fatalf("expected structural harmonic ring circulation %.6f, got %.12f (L2=%.6e)",
			targetRingArb, repRing.PrimaryCurrencyRingCirculation, repRing.StructuralHarmonicArbitrageL2)
	}

	// 2. Inject local cross-tenor credit butterfly mispricing on one USD-EUR desk edge
	spreadsBoth := make(map[[2]int]float64, len(spreadsPureRing))
	for k, v := range spreadsPureRing {
		spreadsBoth[k] = v
	}
	u0 := NodeIndex3DCube(0, 0, 0, len(tenors), len(creditTiers))
	u1 := NodeIndex3DCube(0, 1, 1, len(tenors), len(creditTiers))
	if u0 > u1 {
		u0, u1 = u1, u0
	}
	spreadsBoth[[2]int{u0, u1}] += 0.012 // +120 bps butterfly desk dislocation

	repBoth, err := Analyze3DCrossTenorArbitrageCube(CrossTenorCubeConfig{
		Currencies:  currencies,
		Tenors:      tenors,
		CreditTiers: creditTiers,
		Complex:     sc,
		EdgeSpreads: spreadsBoth,
	})
	if err != nil {
		t.Fatalf("Analyze3DCrossTenorArbitrageCube both: %v", err)
	}
	if !repBoth.HasLocalButterflyArbitrage || !repBoth.HasStructuralHarmonicArbitrage || !repBoth.Decomposition.CertifiedOrthogonal {
		t.Fatalf("expected both local butterfly curl and structural harmonic arbitrage certified, got %+v", repBoth)
	}
}

func BenchmarkDEC3DTetrahedralHodge(b *testing.B) {
	torus, err := BuildSolidTorusComplex3D(8, 2)
	if err != nil {
		b.Fatal(err)
	}
	azim, _ := Azimuthal1Form3D(torus)
	omega := make([]float64, len(torus.Edges))
	for ei, e := range torus.Edges {
		p0, p1 := torus.Vertices[e[0]], torus.Vertices[e[1]]
		omega[ei] = azim[ei] + 0.3*(p0[2]*(p1[0]-p0[0])) + (p1[0]*p1[0] - p0[0]*p0[0])
	}
	flux := make([]float64, len(torus.Faces))
	for fi, f := range torus.Faces {
		p0 := torus.Vertices[f[0]]
		flux[fi] = dot3([3]float64{p0[0], -0.5 * p0[1], 1.2 * p0[2]}, torus.FaceAreaVectors[fi])
	}
	// Warm up lazy Cholesky factors once before steady-state benchmark loop
	if _, err := torus.Decompose3D1Form(omega); err != nil {
		b.Fatal(err)
	}
	if _, err := torus.Decompose3D2Form(flux); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r1, err := torus.Decompose3D1Form(omega)
		if err != nil || !r1.CertifiedOrthogonal {
			b.Fatalf("Decompose3D1Form failed: err=%v", err)
		}
		r2, err := torus.Decompose3D2Form(flux)
		if err != nil || !r2.CertifiedOrthogonal {
			b.Fatalf("Decompose3D2Form failed: err=%v", err)
		}
	}
}
