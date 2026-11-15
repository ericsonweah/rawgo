package tda

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func denseMatMul(a, b [][]float64) [][]float64 {
	if len(a) == 0 {
		return [][]float64{}
	}
	m := len(a)
	kDim := len(a[0])
	n := 0
	if len(b) > 0 {
		n = len(b[0])
	}
	out := allocDenseMatrix(m, n)
	for i := 0; i < m; i++ {
		for k := 0; k < kDim; k++ {
			aik := a[i][k]
			if aik == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				out[i][j] += aik * b[k][j]
			}
		}
	}
	return out
}

func denseTranspose(a [][]float64, colsIfEmpty int) [][]float64 {
	if len(a) == 0 {
		return allocDenseMatrix(colsIfEmpty, 0)
	}
	m := len(a)
	n := len(a[0])
	out := allocDenseMatrix(n, m)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			out[j][i] = a[i][j]
		}
	}
	return out
}

func assertOrthonormalBasis(t *testing.T, basis [][]float64, expectedDim int, label string) {
	t.Helper()
	for i, u := range basis {
		if len(u) != expectedDim {
			t.Fatalf("%s[%d]: expected vector length %d, got %d", label, i, expectedDim, len(u))
		}
		for j := i; j < len(basis); j++ {
			var ip float64
			for k := 0; k < expectedDim; k++ {
				ip += u[k] * basis[j][k]
			}
			want := 0.0
			if i == j {
				want = 1.0
			}
			if math.Abs(ip-want) > 1e-11 {
				t.Fatalf("%s orthonormality failed at (%d,%d): got %.14f, want %.1f", label, i, j, ip, want)
			}
		}
	}
}

func TestConstantSheafCycleAndFilledSimplicialComplex(t *testing.T) {
	// 1. Constant sheaf R on unfilled 4-cycle C_4: DimH0 == 1, DimH1 == 1, SpectralGap0 == 2.0
	c4Edges := [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}}
	c4, err := NewConstantSheaf(4, 1, c4Edges, nil)
	if err != nil {
		t.Fatalf("NewConstantSheaf C_4 failed: %v", err)
	}

	d0, err := c4.AssembleCoboundary0()
	if err != nil {
		t.Fatalf("AssembleCoboundary0 failed: %v", err)
	}
	l0, err := c4.AssembleSheafLaplacian0()
	if err != nil {
		t.Fatalf("AssembleSheafLaplacian0 failed: %v", err)
	}
	l1, err := c4.AssembleHodgeSheafLaplacian1()
	if err != nil {
		t.Fatalf("AssembleHodgeSheafLaplacian1 failed: %v", err)
	}

	// Verify L_F^0 == (delta^0)^T delta^0 and L_F^1 == delta^0 (delta^0)^T (since D_2 == 0)
	d0T := denseTranspose(d0, 4)
	wantL0 := denseMatMul(d0T, d0)
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			if math.Abs(l0[i][j]-wantL0[i][j]) > 1e-14 {
				t.Fatalf("L_F^0 mismatch at (%d,%d): got %g, want %g", i, j, l0[i][j], wantL0[i][j])
			}
		}
	}
	wantL1 := denseMatMul(d0, d0T)
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			if math.Abs(l1[i][j]-wantL1[i][j]) > 1e-14 {
				t.Fatalf("L_F^1 mismatch at (%d,%d): got %g, want %g", i, j, l1[i][j], wantL1[i][j])
			}
		}
	}

	repUnfilled, err := ComputeSheafCohomology(c4, 1e-10)
	if err != nil {
		t.Fatalf("ComputeSheafCohomology C_4 failed: %v", err)
	}
	if repUnfilled.DimH0 != 1 || repUnfilled.DimH1 != 1 {
		t.Fatalf("expected unfilled C_4 constant sheaf (DimH0=1, DimH1=1), got (DimH0=%d, DimH1=%d)", repUnfilled.DimH0, repUnfilled.DimH1)
	}
	if math.Abs(repUnfilled.SpectralGap0-2.0) > 1e-11 {
		t.Fatalf("expected C_4 Laplacian spectral gap 2.0, got %.12f", repUnfilled.SpectralGap0)
	}
	if !repUnfilled.ChainComplexExact || repUnfilled.MaxDelta1Delta0Norm != 0 {
		t.Fatalf("expected exact chain complex on C_4, got %+v", repUnfilled)
	}
	assertOrthonormalBasis(t, repUnfilled.GlobalSectionBasis, 4, "C4 GlobalSectionBasis")
	assertOrthonormalBasis(t, repUnfilled.HarmonicObstruction1Basis, 4, "C4 HarmonicObstruction1Basis")

	// 2. Fill C_4 with two 2-simplices (0,1,2) and (0,2,3): kills H^1 loop => DimH0 == 1, DimH1 == 0!
	triangles := [][3]int{{0, 1, 2}, {0, 2, 3}}
	filledC4, err := NewConstantSheaf(4, 1, c4Edges, triangles)
	if err != nil {
		t.Fatalf("NewConstantSheaf filled C_4 failed: %v", err)
	}
	comm, err := filledC4.VerifySheafCommutativity(1e-11)
	if err != nil {
		t.Fatalf("VerifySheafCommutativity failed: %v", err)
	}
	if !comm.Commutative || comm.MaxChainComplexResidual >= 1e-11 {
		t.Fatalf("expected delta^1 o delta^0 = 0 (< 1e-11), got %+v", comm)
	}

	// Verify L_F^1 == delta^0 (delta^0)^T + (delta^1)^T delta^1 with 2-cells present
	fd0, _ := filledC4.AssembleCoboundary0()
	fd1, _ := filledC4.AssembleCoboundary1()
	fl1, _ := filledC4.AssembleHodgeSheafLaplacian1()
	fd0T := denseTranspose(fd0, filledC4.TotalDim0())
	fd1T := denseTranspose(fd1, filledC4.TotalDim1())
	down1 := denseMatMul(fd0, fd0T)
	up1 := denseMatMul(fd1T, fd1)
	for i := range fl1 {
		for j := range fl1[i] {
			want := down1[i][j] + up1[i][j]
			if math.Abs(fl1[i][j]-want) > 1e-14 {
				t.Fatalf("filled Hodge L_F^1 mismatch at (%d,%d): got %g, want %g", i, j, fl1[i][j], want)
			}
		}
	}

	repFilled, err := ComputeSheafCohomology(filledC4, 1e-10)
	if err != nil {
		t.Fatalf("ComputeSheafCohomology filled C_4 failed: %v", err)
	}
	if repFilled.DimH0 != 1 || repFilled.DimH1 != 0 {
		t.Fatalf("expected filled C_4 constant sheaf (DimH0=1, DimH1=0), got (DimH0=%d, DimH1=%d)", repFilled.DimH0, repFilled.DimH1)
	}
	if !repFilled.ChainComplexExact || repFilled.MaxDelta1Delta0Norm >= 1e-11 {
		t.Fatalf("expected exact chain complex on filled C_4, got %+v", repFilled)
	}

	// 3. Vector-valued constant sheaf R^3 over unfilled vs filled C_4
	vecUnfilled, err := NewConstantSheaf(4, 3, c4Edges, nil)
	if err != nil {
		t.Fatalf("NewConstantSheaf R^3 failed: %v", err)
	}
	repVecU, err := ComputeSheafCohomology(vecUnfilled, 1e-10)
	if err != nil || repVecU.DimH0 != 3 || repVecU.DimH1 != 3 {
		t.Fatalf("expected R^3 C_4 (DimH0=3, DimH1=3), got (%d, %d) err=%v", repVecU.DimH0, repVecU.DimH1, err)
	}
	vecFilled, err := NewConstantSheaf(4, 3, [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 0}, {0, 2}}, triangles)
	if err != nil {
		t.Fatalf("NewConstantSheaf R^3 filled failed: %v", err)
	}
	repVecF, err := ComputeSheafCohomology(vecFilled, 1e-10)
	if err != nil || repVecF.DimH0 != 3 || repVecF.DimH1 != 0 {
		t.Fatalf("expected R^3 filled C_4 (DimH0=3, DimH1=0), got (%d, %d) err=%v", repVecF.DimH0, repVecF.DimH1, err)
	}
}

func TestMobiusTwistedSignCycleSheafCohomologyAndFrustration(t *testing.T) {
	// Discrete Mobius bundle on C_4: 3 edges with +1, 1 edge with -1.
	// Every 3-edge open path admits a consistent local section, yet globally DimH0 == 0 AND DimH1 == 0!
	mobius, err := NewTwistedSignCycleSheaf(4, 3)
	if err != nil {
		t.Fatalf("NewTwistedSignCycleSheaf failed: %v", err)
	}

	rep, err := ComputeSheafCohomology(mobius, 1e-10)
	if err != nil {
		t.Fatalf("ComputeSheafCohomology Mobius C_4 failed: %v", err)
	}
	if rep.DimH0 != 0 || rep.DimH1 != 0 {
		t.Fatalf("expected Mobius twisted sign sheaf on C_4 to have (DimH0=0, DimH1=0), got (DimH0=%d, DimH1=%d)", rep.DimH0, rep.DimH1)
	}

	// Analytical anti-periodic eigenvalues on C_4: 2 - sqrt(2) (mult 2) and 2 + sqrt(2) (mult 2)
	wantMinEig := 2.0 - math.Sqrt2
	wantMaxEig := 2.0 + math.Sqrt2
	if math.Abs(rep.SmallestEigenvalue0-wantMinEig) > 1e-11 || math.Abs(rep.SpectralGap0-wantMinEig) > 1e-11 {
		t.Fatalf("expected Mobius C_4 smallest eigenvalue / spectral gap %.12f, got smallest=%.12f gap=%.12f",
			wantMinEig, rep.SmallestEigenvalue0, rep.SpectralGap0)
	}
	if math.Abs(rep.Eigenvalues0[3]-wantMaxEig) > 1e-11 {
		t.Fatalf("expected Mobius C_4 largest eigenvalue %.12f, got %.12f", wantMaxEig, rep.Eigenvalues0[3])
	}

	// Verify every 3-edge open path obtained by deleting ANY single edge of Mobius C_4 is globally consistent!
	for omit := 0; omit < 4; omit++ {
		openPath := &CellularSheaf{
			VertexStalkDims: []int{1, 1, 1, 1},
		}
		for eIdx, e := range mobius.Edges {
			if eIdx != omit {
				openPath.Edges = append(openPath.Edges, e)
			}
		}
		openRep, err := ComputeSheafCohomology(openPath, 1e-10)
		if err != nil {
			t.Fatalf("open path omit=%d cohomology failed: %v", omit, err)
		}
		if openRep.DimH0 != 1 || openRep.DimH1 != 0 {
			t.Fatalf("open 3-edge path (omit=%d) expected (DimH0=1, DimH1=0), got (%d, %d)", omit, openRep.DimH0, openRep.DimH1)
		}
		extOpen, err := SolveSheafHarmonicExtension(openPath, map[int][]float64{0: {1.0}})
		if err != nil {
			t.Fatalf("open path harmonic extension failed: %v", err)
		}
		if !extOpen.GloballyConsistent || extOpen.TotalDisagreementEnergy > 1e-22 {
			t.Fatalf("expected zero-energy local section on 3-edge open path (omit=%d), got energy=%g", omit, extOpen.TotalDisagreementEnergy)
		}
	}

	// On the closed Mobius C_4 with x_0 = 1 clamped, analytical minimum Dirichlet energy is 0.5
	// distributed equally as 0.125 across each of the 4 edges: x* = [1, 0.5, 0, -0.5].
	extClosed, err := SolveSheafHarmonicExtension(mobius, map[int][]float64{0: {1.0}})
	if err != nil {
		t.Fatalf("closed Mobius harmonic extension failed: %v", err)
	}
	if extClosed.GloballyConsistent {
		t.Fatalf("expected GloballyConsistent=false on closed Mobius C_4 with x_0=1")
	}
	if math.Abs(extClosed.TotalDisagreementEnergy-0.5) > 1e-11 {
		t.Fatalf("expected Mobius C_4 Dirichlet energy 0.5, got %.12f", extClosed.TotalDisagreementEnergy)
	}
	for eIdx, ef := range extClosed.EdgeFrustrations {
		if math.Abs(ef-0.125) > 1e-11 {
			t.Fatalf("expected uniform edge frustration 0.125 on edge %d, got %.12f", eIdx, ef)
		}
	}
}

func TestOrthogonalSyncSO2HolonomyAnd2DCommutativity(t *testing.T) {
	// 1. Zero holonomy on triangle C_3: theta_01 + theta_12 - theta_02 = 0 => DimH0 == 2
	th01 := math.Pi / 5.0
	th12 := math.Pi / 7.0
	th02 := th01 + th12
	flatSO2, err := NewOrthogonalSyncSheaf2D(3, map[[2]int]float64{
		{0, 1}: th01,
		{1, 2}: th12,
		{0, 2}: th02,
	})
	if err != nil {
		t.Fatalf("NewOrthogonalSyncSheaf2D zero-holonomy failed: %v", err)
	}
	repFlat, err := ComputeSheafCohomology(flatSO2, 1e-10)
	if err != nil {
		t.Fatalf("ComputeSheafCohomology flat SO(2) failed: %v", err)
	}
	if repFlat.DimH0 != 2 || repFlat.DimH1 != 2 {
		t.Fatalf("expected zero-holonomy SO(2) C_3 (DimH0=2, DimH1=2), got (DimH0=%d, DimH1=%d)", repFlat.DimH0, repFlat.DimH1)
	}
	assertOrthonormalBasis(t, repFlat.GlobalSectionBasis, 6, "SO(2) flat GlobalSectionBasis")

	extFlat, err := SolveSheafHarmonicExtension(flatSO2, map[int][]float64{0: {1.0, 0.0}})
	if err != nil {
		t.Fatalf("SolveSheafHarmonicExtension flat SO(2) failed: %v", err)
	}
	if !extFlat.GloballyConsistent || extFlat.TotalDisagreementEnergy > 1e-22 {
		t.Fatalf("expected exact parallel transport on zero-holonomy SO(2), got energy=%g", extFlat.TotalDisagreementEnergy)
	}
	if math.Abs(extFlat.VertexStalks[1][0]-math.Cos(th01)) > 1e-11 ||
		math.Abs(extFlat.VertexStalks[1][1]-math.Sin(th01)) > 1e-11 ||
		math.Abs(extFlat.VertexStalks[2][0]-math.Cos(th02)) > 1e-11 ||
		math.Abs(extFlat.VertexStalks[2][1]-math.Sin(th02)) > 1e-11 {
		t.Fatalf("unexpected parallel-transported stalks: %+v", extFlat.VertexStalks)
	}

	// 2. Frustrated holonomy theta = pi/3 on triangle C_3:
	//    theta_01 = pi/9, theta_12 = pi/9, theta_02 = -pi/9 => theta_01 + theta_12 - theta_02 = pi/3!
	//    Smallest eigenvalue of L_F^0 is 2 - 2*cos(pi/9) > 0, and DimH0 == 0!
	phi := math.Pi / 9.0
	frustratedSO2, err := NewOrthogonalSyncSheaf2D(3, map[[2]int]float64{
		{0, 1}: phi,
		{1, 2}: phi,
		{0, 2}: -phi,
	})
	if err != nil {
		t.Fatalf("NewOrthogonalSyncSheaf2D frustrated failed: %v", err)
	}
	repFrust, err := ComputeSheafCohomology(frustratedSO2, 1e-10)
	if err != nil {
		t.Fatalf("ComputeSheafCohomology frustrated SO(2) failed: %v", err)
	}
	if repFrust.DimH0 != 0 || repFrust.DimH1 != 0 {
		t.Fatalf("expected frustrated SO(2) C_3 (DimH0=0, DimH1=0), got (DimH0=%d, DimH1=%d)", repFrust.DimH0, repFrust.DimH1)
	}
	wantLambda1 := 2.0 - 2.0*math.Cos(phi)
	if repFrust.SmallestEigenvalue0 <= 0 || math.Abs(repFrust.SmallestEigenvalue0-wantLambda1) > 1e-11 {
		t.Fatalf("expected frustrated SO(2) lambda_1 = %.12f > 0, got %.12f", wantLambda1, repFrust.SmallestEigenvalue0)
	}
	if math.Abs(repFrust.SpectralGap0-wantLambda1) > 1e-11 {
		t.Fatalf("expected SpectralGap0 = %.12f, got %.12f", wantLambda1, repFrust.SpectralGap0)
	}

	// 3. Non-constant 2D SO(2) sheaf over triangulated C_3 (with 2-cell):
	//    Since (delta^0 x)_{01} = x_1 - R(th01)x_0, (delta^0 x)_{12} = x_2 - R(th12)x_1,
	//    and (delta^0 x)_{02} = x_2 - R(th01+th12)x_0, applying R(th12) to edge (0,1), I_2 to (1,2),
	//    and I_2 to (0,2) satisfies:
	//      R(th12)(x_1 - R(th01)x_0) + (x_2 - R(th12)x_1) - (x_2 - R(th01+th12)x_0) == 0!
	rot12 := [][]float64{
		{math.Cos(th12), -math.Sin(th12)},
		{math.Sin(th12), math.Cos(th12)},
	}
	id2 := identityMatrix(2)
	if err := flatSO2.AddTriangle(0, 1, 2, 2, rot12, id2, id2); err != nil {
		t.Fatalf("AddTriangle on flatSO2 failed: %v", err)
	}
	comm2D, err := flatSO2.VerifySheafCommutativity(1e-11)
	if err != nil || !comm2D.Commutative || comm2D.MaxChainComplexResidual >= 1e-11 {
		t.Fatalf("expected non-constant 2D SO(2) sheaf commutativity (< 1e-11), got %+v err=%v", comm2D, err)
	}
	rep2DSO2, err := ComputeSheafCohomology(flatSO2, 1e-10)
	if err != nil || rep2DSO2.DimH0 != 2 || rep2DSO2.DimH1 != 0 {
		t.Fatalf("expected filled 2D SO(2) sheaf (DimH0=2, DimH1=0), got (%d, %d) err=%v", rep2DSO2.DimH0, rep2DSO2.DimH1, err)
	}

	// Corrupting 2-cell restriction breaks delta^1 o delta^0 = 0 and is caught by VerifySheafCommutativity
	badSheaf := &CellularSheaf{
		VertexStalkDims: flatSO2.VertexStalkDims,
		Edges:           flatSO2.Edges,
	}
	_ = badSheaf.AddTriangle(0, 1, 2, 2, id2, id2, id2)
	badComm, err := badSheaf.VerifySheafCommutativity(1e-11)
	if err != nil || badComm.Commutative || badComm.MaxChainComplexResidual < 0.1 {
		t.Fatalf("expected non-commutative 2-cell to fail VerifySheafCommutativity, got %+v err=%v", badComm, err)
	}
}

func TestSheafHeatDiffusionMonotonicityAndH0Projection(t *testing.T) {
	// 1. Zero-holonomy SO(2) sheaf over 4-cycle C_4 (DimH0 == 2):
	//    Sheaf diffusion dx/dt = -L_F^0 x must monotonically decrease ||delta^0 x(t)||_2^2
	//    and converge to the exact orthogonal projection P_{H^0}(x0)!
	angles := map[[2]int]float64{
		{0, 1}: 0.4,
		{1, 2}: -0.25,
		{2, 3}: 0.7,
		{0, 3}: 0.85, // 0.4 - 0.25 + 0.7 = 0.85 => zero cycle holonomy!
	}
	sheaf, err := NewOrthogonalSyncSheaf2D(4, angles)
	if err != nil {
		t.Fatalf("NewOrthogonalSyncSheaf2D C_4 failed: %v", err)
	}
	cohom, err := ComputeSheafCohomology(sheaf, 1e-10)
	if err != nil || cohom.DimH0 != 2 {
		t.Fatalf("expected DimH0=2 on zero-holonomy C_4 SO(2) sheaf, got %d err=%v", cohom.DimH0, err)
	}

	x0 := []float64{2.5, -1.2, 0.3, 3.1, -1.8, 0.9, 1.4, -2.7}
	diff, err := SimulateSheafDiffusion(sheaf, x0, 0.8, 60)
	if err != nil {
		t.Fatalf("SimulateSheafDiffusion failed: %v", err)
	}
	if !diff.MonotoneNonIncreasing {
		t.Fatalf("expected monotone non-increasing coboundary energy history")
	}
	for k := 0; k < len(diff.DisagreementEnergyHistory)-1; k++ {
		if diff.DisagreementEnergyHistory[k+1] > diff.DisagreementEnergyHistory[k]+1e-13 {
			t.Fatalf("non-monotone step %d -> %d: %.15g > %.15g",
				k, k+1, diff.DisagreementEnergyHistory[k+1], diff.DisagreementEnergyHistory[k])
		}
	}
	if diff.InitialDisagreementNormSq < 5.0 || diff.FinalDisagreementNormSq > 1e-14 {
		t.Fatalf("expected strong decay of ||delta^0 x||_2^2, got init=%g final=%g",
			diff.InitialDisagreementNormSq, diff.FinalDisagreementNormSq)
	}
	if diff.ProjectionResidualL2 > 1e-8 {
		t.Fatalf("expected FinalState to match orthogonal projection onto H^0 within 1e-8, got %.12g", diff.ProjectionResidualL2)
	}

	// Verify H^0 component is conserved at intermediate steps along the trajectory
	midStep := diff.Trajectory[15]
	for bIdx, u := range cohom.GlobalSectionBasis {
		var ip0, ipMid float64
		for i := range x0 {
			ip0 += u[i] * x0[i]
			ipMid += u[i] * midStep[i]
		}
		if math.Abs(ip0-ipMid) > 1e-12 {
			t.Fatalf("global section mode %d not conserved during diffusion: init=%.14f mid=%.14f", bIdx, ip0, ipMid)
		}
	}

	// 2. Frustrated Mobius sheaf (DimH0 == 0): orthogonal projection onto H^0 is 0, so x(t) -> 0
	mobius, _ := NewTwistedSignCycleSheaf(4, 1)
	diffMobius, err := SimulateSheafDiffusion(mobius, []float64{3.0, -2.0, 1.5, 4.0}, 1.2, 50)
	if err != nil {
		t.Fatalf("SimulateSheafDiffusion Mobius failed: %v", err)
	}
	if !diffMobius.MonotoneNonIncreasing || diffMobius.ProjectionResidualL2 > 1e-8 {
		t.Fatalf("expected Mobius diffusion convergence to 0, got residual=%g", diffMobius.ProjectionResidualL2)
	}
	for i, v := range diffMobius.ProjectedH0State {
		if v != 0 {
			t.Fatalf("expected zero H^0 projection at %d on frustrated sheaf, got %g", i, v)
		}
	}

	// 3. Disconnected sheaf with an unclamped component exercises spectral pseudoinverse fallback cleanly
	discSheaf, err := NewConstantSheaf(4, 1, [][2]int{{0, 1}, {2, 3}}, nil)
	if err != nil {
		t.Fatalf("disconnected sheaf failed: %v", err)
	}
	discExt, err := SolveSheafHarmonicExtension(discSheaf, map[int][]float64{0: {3.5}})
	if err != nil {
		t.Fatalf("disconnected harmonic extension failed: %v", err)
	}
	if !discExt.GloballyConsistent || math.Abs(discExt.HarmonicCochain[1]-3.5) > 1e-11 ||
		math.Abs(discExt.HarmonicCochain[2]) > 1e-11 || math.Abs(discExt.HarmonicCochain[3]) > 1e-11 {
		t.Fatalf("unexpected minimum-norm extension on disconnected sheaf: %+v", discExt)
	}
}

func TestCrossVenueBasisMultiOracleConsensusAndRaceSafety(t *testing.T) {
	venues := []string{"NYSE-FX", "CME", "LMAX", "EBS"}

	// 1. Gauge-inversion invariance of NewCrossVenueBasisSheaf: reversing quote direction with 1/r preserves L_F^0
	sForward, err := NewCrossVenueBasisSheaf(venues[:2], []SheafQuoteEdge{
		{SourceVenue: "NYSE-FX", TargetVenue: "CME", RateRatio: 1.085, Weight: 2.0},
	})
	if err != nil {
		t.Fatalf("NewCrossVenueBasisSheaf forward failed: %v", err)
	}
	sReverse, err := NewCrossVenueBasisSheaf(venues[:2], []SheafQuoteEdge{
		{SourceVenue: "CME", TargetVenue: "NYSE-FX", RateRatio: 1.0 / 1.085, Weight: 2.0},
	})
	if err != nil {
		t.Fatalf("NewCrossVenueBasisSheaf reverse failed: %v", err)
	}
	lFwd, _ := sForward.AssembleSheafLaplacian0()
	lRev, _ := sReverse.AssembleSheafLaplacian0()
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			if math.Abs(lFwd[i][j]-lRev[i][j]) > 1e-14 {
				t.Fatalf("quote-inversion gauge symmetry broken at (%d,%d): %g vs %g", i, j, lFwd[i][j], lRev[i][j])
			}
		}
	}

	// 2. Consistent 4-venue cross-basis network: DimH0 == 1, GloballyConsistent == true
	consistentQuotes := []SheafQuoteEdge{
		{SourceVenue: "NYSE-FX", TargetVenue: "CME", LogBasis: 0.0010},
		{SourceVenue: "CME", TargetVenue: "LMAX", LogBasis: -0.0004},
		{SourceVenue: "LMAX", TargetVenue: "EBS", LogBasis: 0.0007},
		{SourceVenue: "NYSE-FX", TargetVenue: "EBS", LogBasis: 0.0013},  // 0.0010 - 0.0004 + 0.0007 = 0.0013
		{SourceVenue: "NYSE-FX", TargetVenue: "LMAX", LogBasis: 0.0006}, // 0.0010 - 0.0004 = 0.0006
	}
	repOK, err := AnalyzeMultiOracleConsensusSheaf(MultiOracleSheafSpec{
		Venues: venues,
		Quotes: consistentQuotes,
	})
	if err != nil {
		t.Fatalf("AnalyzeMultiOracleConsensusSheaf consistent failed: %v", err)
	}
	if repOK.DimH0 != 1 || repOK.DimH1 != 2 || !repOK.GloballyConsistent || repOK.TotalDisagreementEnergy > 1e-20 {
		t.Fatalf("expected consistent 4-venue sheaf (DimH0=1, DimH1=2, energy~0), got %+v", repOK)
	}

	// 3. Inject cross-venue basis dislocation on edge 2 ("LMAX" -> "EBS"):
	//    kills global section (DimH0 == 0) and pinpoints edge 2 as maximally frustrated!
	dislocatedQuotes := make([]SheafQuoteEdge, len(consistentQuotes))
	copy(dislocatedQuotes, consistentQuotes)
	dislocatedQuotes[2].LogBasis = 0.0350 // +350 bps anomalous quote on LMAX -> EBS

	repBad, err := AnalyzeMultiOracleConsensusSheaf(MultiOracleSheafSpec{
		Venues: venues,
		Quotes: dislocatedQuotes,
	})
	if err != nil {
		t.Fatalf("AnalyzeMultiOracleConsensusSheaf dislocated failed: %v", err)
	}
	if repBad.DimH0 != 0 || repBad.GloballyConsistent || repBad.TotalDisagreementEnergy <= 1e-5 {
		t.Fatalf("expected consensus obstruction (DimH0=0, GloballyConsistent=false), got %+v", repBad)
	}
	if repBad.MaxFrustratedEdgeIdx != 2 || repBad.MaxFrustratedSource != "LMAX" || repBad.MaxFrustratedTarget != "EBS" {
		t.Fatalf("expected dislocated edge 2 (LMAX->EBS) pinpointed, got idx=%d (%s->%s)",
			repBad.MaxFrustratedEdgeIdx, repBad.MaxFrustratedSource, repBad.MaxFrustratedTarget)
	}

	// 4. Multi-oracle star hub with conflicting clamped oracle observations pinpoints rogue oracle
	starRep, err := AnalyzeMultiOracleConsensusSheaf(MultiOracleSheafSpec{
		Venues: []string{"Aggregator", "OracleA", "OracleB", "OracleC", "RogueOracle"},
		Quotes: []SheafQuoteEdge{
			{SourceVenue: "Aggregator", TargetVenue: "OracleA", RateRatio: 1.0},
			{SourceVenue: "Aggregator", TargetVenue: "OracleB", RateRatio: 1.0},
			{SourceVenue: "Aggregator", TargetVenue: "OracleC", RateRatio: 1.0},
			{SourceVenue: "Aggregator", TargetVenue: "RogueOracle", RateRatio: 1.0},
		},
		ClampedOracles: map[string]float64{
			"OracleA":     100.0,
			"OracleB":     100.1,
			"OracleC":     99.9,
			"RogueOracle": 112.0,
		},
	})
	if err != nil {
		t.Fatalf("star multi-oracle analysis failed: %v", err)
	}
	if starRep.GloballyConsistent || starRep.MaxFrustratedEdgeIdx != 3 || starRep.MaxFrustratedTarget != "RogueOracle" {
		t.Fatalf("expected RogueOracle edge pinpointed, got %+v", starRep)
	}

	// 5. Validation error coverage
	if _, err := NewConstantSheaf(0, 1, nil, nil); !errors.Is(err, ErrInvalidSheafSpec) {
		t.Fatalf("expected ErrInvalidSheafSpec, got %v", err)
	}
	if _, err := SolveSheafHarmonicExtension(sForward, nil); !errors.Is(err, ErrInvalidStalkClamp) {
		t.Fatalf("expected ErrInvalidStalkClamp, got %v", err)
	}
	if _, err := SimulateSheafDiffusion(sForward, []float64{1.0}, 0.1, 5); !errors.Is(err, ErrInvalidDiffusionSpec) {
		t.Fatalf("expected ErrInvalidDiffusionSpec, got %v", err)
	}

	// 6. Concurrent -race stress across shared CellularSheaf instances
	sharedSheaf, err := NewOrthogonalSyncSheaf2D(6, map[[2]int]float64{
		{0, 1}: 0.2, {1, 2}: 0.3, {2, 3}: -0.1, {3, 4}: 0.4, {4, 5}: -0.2, {0, 5}: 0.6, {1, 4}: 0.6,
	})
	if err != nil {
		t.Fatalf("shared SO(2) sheaf failed: %v", err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rep, err := ComputeSheafCohomology(sharedSheaf, 1e-10)
			if err != nil || rep.DimH0 != 2 {
				t.Errorf("worker %d ComputeSheafCohomology unexpected: %+v err=%v", worker, rep, err)
				return
			}
			ext, err := SolveSheafHarmonicExtension(sharedSheaf, map[int][]float64{0: {1.0, float64(worker) * 0.1}})
			if err != nil || !ext.GloballyConsistent {
				t.Errorf("worker %d SolveSheafHarmonicExtension unexpected: %+v err=%v", worker, ext, err)
				return
			}
			xInit := make([]float64, 12)
			for i := range xInit {
				xInit[i] = math.Sin(float64((worker + 1) * (i + 1)))
			}
			diff, err := SimulateSheafDiffusion(sharedSheaf, xInit, 0.5, 25)
			if err != nil || !diff.MonotoneNonIncreasing {
				t.Errorf("worker %d SimulateSheafDiffusion unexpected: err=%v", worker, err)
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkCellularSheafCohomologyAndDiffusion(b *testing.B) {
	sheaf, err := NewOrthogonalSyncSheaf2D(8, map[[2]int]float64{
		{0, 1}: 0.15, {1, 2}: 0.25, {2, 3}: -0.10, {3, 4}: 0.30,
		{4, 5}: -0.20, {5, 6}: 0.40, {6, 7}: -0.15, {0, 7}: 0.65,
		{0, 4}: 0.60, {2, 6}: 0.40,
	})
	if err != nil {
		b.Fatalf("setup sheaf failed: %v", err)
	}
	clamps := map[int][]float64{
		0: {1.0, 0.0},
	}
	x0 := make([]float64, sheaf.TotalDim0())
	for i := range x0 {
		x0[i] = math.Cos(float64(i)*0.7 + 0.3)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cohom, err := ComputeSheafCohomology(sheaf, 1e-10)
		if err != nil || cohom.DimH0 != 2 {
			b.Fatalf("ComputeSheafCohomology failed: %v", err)
		}
		ext, err := SolveSheafHarmonicExtension(sheaf, clamps)
		if err != nil || !ext.GloballyConsistent {
			b.Fatalf("SolveSheafHarmonicExtension failed: %v", err)
		}
		diff, err := SimulateSheafDiffusion(sheaf, x0, 0.5, 20)
		if err != nil || !diff.MonotoneNonIncreasing {
			b.Fatalf("SimulateSheafDiffusion failed: %v", err)
		}
	}
}
