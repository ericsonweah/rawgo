package tensor

import (
	"errors"
	"math"
	"testing"
)

func TestSciCompInputGuardsAndConditioning(t *testing.T) {
	// 1. Dimension guard > MaxMatrixDim (4096)
	oversize := make([][]float64, MaxMatrixDim+1)
	for i := range oversize {
		oversize[i] = []float64{1.0}
	}
	if _, err := DecomposeQR(oversize, false); !errors.Is(err, ErrDimensionExceedsMax) {
		t.Fatalf("expected ErrDimensionExceedsMax for %d rows, got %v", len(oversize), err)
	}

	// 2. Non-finite element rejection
	nanMat := [][]float64{{1, 2}, {3, math.NaN()}}
	if _, err := DecomposeLU(nanMat); !errors.Is(err, ErrNonFiniteInput) {
		t.Fatalf("expected ErrNonFiniteInput for NaN matrix, got %v", err)
	}
	infMat := [][]float64{{1, math.Inf(1)}, {0, 1}}
	if _, err := DecomposeSVD(infMat); !errors.Is(err, ErrNonFiniteInput) {
		t.Fatalf("expected ErrNonFiniteInput for Inf matrix, got %v", err)
	}

	// 3. Singular matrix detection
	sing := [][]float64{
		{1, 2, 3},
		{4, 5, 6},
		{7, 8, 9},
	}
	if _, err := DecomposeLU(sing); !errors.Is(err, ErrSingularMatrix) {
		t.Fatalf("expected ErrSingularMatrix for rank-2 3x3 matrix, got %v", err)
	}
	rcondSing, illSing, err := RCond(sing)
	if err != nil || rcondSing != 0 || !illSing {
		t.Fatalf("expected RCond=0 and illConditioned=true for singular matrix, got rcond=%v ill=%v err=%v", rcondSing, illSing, err)
	}

	// 4. Ill-conditioned 10x10 Hilbert matrix H[i][j] = 1/(i+j+1) -> rcond < 1e-12
	H := make([][]float64, 10)
	for i := 0; i < 10; i++ {
		H[i] = make([]float64, 10)
		for j := 0; j < 10; j++ {
			H[i][j] = 1.0 / float64(i+j+1)
		}
	}
	rcondH, illH, err := RCond(H)
	if err != nil {
		t.Fatalf("RCond(Hilbert10) failed: %v", err)
	}
	if !illH || rcondH >= 1e-12 || rcondH <= 0 {
		t.Fatalf("expected 0 < rcond < 1e-12 and illConditioned=true for 10x10 Hilbert matrix, got rcond=%.3e ill=%v", rcondH, illH)
	}
	cond2H, ill2H, err := ConditionNumber2(H)
	if err != nil || !ill2H || cond2H < 1e12 {
		t.Fatalf("expected ConditionNumber2 > 1e12 and ill=true for 10x10 Hilbert, got cond2=%.3e ill=%v err=%v", cond2H, ill2H, err)
	}
}

func TestDenseLinearAlgebraDecompositions(t *testing.T) {
	// 1. LU Decomposition: PA = LU, Solve, Determinant, LogAbsDet
	A := [][]float64{
		{0.0, 2.0, 1.0, -1.0},
		{3.0, -1.0, 2.0, 4.0},
		{1.0, 4.0, -3.0, 2.0},
		{2.0, 1.0, 5.0, -2.0},
	}
	xTrue := []float64{1.5, -2.0, 0.5, 3.0}
	b := make([]float64, 4)
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			b[i] += A[i][j] * xTrue[j]
		}
	}
	lu, err := DecomposeLU(A)
	if err != nil {
		t.Fatalf("DecomposeLU failed: %v", err)
	}
	if lu.IllConditioned {
		t.Fatalf("expected well-conditioned 4x4 system, got RCond1=%.3e", lu.RCond1)
	}
	xLU, relResLU, err := lu.Solve(b)
	if err != nil || relResLU > 1e-15 {
		t.Fatalf("LU.Solve failed: relRes=%.3e err=%v", relResLU, err)
	}
	for i := range xTrue {
		if math.Abs(xLU[i]-xTrue[i]) > 1e-14 {
			t.Fatalf("LU x[%d]=%.15f != %.15f", i, xLU[i], xTrue[i])
		}
	}
	det := lu.Determinant()
	logAbs, sign := lu.LogAbsDet()
	if math.Abs(math.Abs(det)-math.Exp(logAbs)) > 1e-12 || (det < 0 && sign != -1) || (det > 0 && sign != 1) {
		t.Fatalf("LU Determinant / LogAbsDet mismatch: det=%.8f logAbs=%.8f sign=%d", det, logAbs, sign)
	}

	// 2. Cholesky Decomposition on SPD matrix + rejection of indefinite matrix
	SPD := [][]float64{
		{10, 2, 1},
		{2, 8, 3},
		{1, 3, 6},
	}
	chol, err := DecomposeCholesky(SPD)
	if err != nil {
		t.Fatalf("DecomposeCholesky failed: %v", err)
	}
	xChol, relResChol, err := chol.Solve([]float64{13, 13, 10}) // exact x = [1, 1, 1]
	if err != nil || relResChol > 1e-15 {
		t.Fatalf("Cholesky.Solve failed: relRes=%.3e err=%v", relResChol, err)
	}
	for i, v := range xChol {
		if math.Abs(v-1.0) > 1e-14 {
			t.Fatalf("Cholesky x[%d]=%.15f != 1.0", i, v)
		}
	}
	luSPD, _ := DecomposeLU(SPD)
	if math.Abs(chol.Determinant()-luSPD.Determinant()) > 1e-11 || math.Abs(math.Exp(chol.LogAbsDet())-chol.Determinant()) > 1e-11 {
		t.Fatalf("Cholesky determinant mismatch: chol=%.8f lu=%.8f", chol.Determinant(), luSPD.Determinant())
	}
	notSPD := [][]float64{{1, 5}, {5, 1}} // det = -24 < 0
	if _, err := DecomposeCholesky(notSPD); !errors.Is(err, ErrNotPositiveDefinite) {
		t.Fatalf("expected ErrNotPositiveDefinite, got %v", err)
	}

	// 3. Householder QR (with column pivoting) & Rank-Revealing Least Squares
	// Construct a 5x4 rank-3 matrix (col 3 = col 0 + 2*col 1)
	M := [][]float64{
		{1, 0, 2, 1},
		{2, 1, -1, 4},
		{0, 3, 1, 6},
		{-1, 2, 3, 3},
		{3, -1, 0, 1},
	}
	rhsLS := []float64{4, 7, 9, 5, 2}
	qrPiv, err := DecomposeQR(M, true)
	if err != nil {
		t.Fatalf("DecomposeQR(pivot=true) failed: %v", err)
	}
	if qrPiv.Rank != 3 {
		t.Fatalf("expected rank 3 on collinear 5x4 matrix, got %d", qrPiv.Rank)
	}
	xQR, resQR, err := qrPiv.SolveLeastSquares(rhsLS)
	if err != nil {
		t.Fatalf("QR.SolveLeastSquares failed: %v", err)
	}

	// 4. Golub-Kahan SVD on tall, wide, and rank-deficient matrices
	svdM, err := DecomposeSVD(M)
	if err != nil {
		t.Fatalf("DecomposeSVD(M) failed: %v", err)
	}
	xSVD, resSVD, effRank, err := svdM.PseudoInverseSolve(rhsLS, 0)
	if err != nil {
		t.Fatalf("SVD.PseudoInverseSolve failed: %v", err)
	}
	if effRank != 3 || math.Abs(resQR-resSVD) > 1e-12 {
		t.Fatalf("QR vs SVD rank-deficient LS mismatch: effRank=%d resQR=%.15f resSVD=%.15f", effRank, resQR, resSVD)
	}
	// Minimum-norm property: Complete Orthogonal QR and SVD pseudoinverse produce the SAME minimum-norm x!
	for j := range xQR {
		if math.Abs(xQR[j]-xSVD[j]) > 1e-12 {
			t.Fatalf("minimum-norm solution mismatch at %d: xQR=%.14f xSVD=%.14f", j, xQR[j], xSVD[j])
		}
	}

	// Verify SVD reconstruction on wide 3x6 matrix: ||U * diag(S) * Vt - W||_F < 1e-14
	wide := [][]float64{
		{3, -1, 2, 0, 5, -2},
		{1, 4, -3, 2, -1, 6},
		{-2, 0, 5, -4, 3, 1},
	}
	svdWide, err := DecomposeSVD(wide)
	if err != nil {
		t.Fatalf("DecomposeSVD(wide) failed: %v", err)
	}
	var frobDiffSq float64
	for i := 0; i < 3; i++ {
		for j := 0; j < 6; j++ {
			rec := 0.0
			for k := 0; k < 3; k++ {
				rec += svdWide.U[i][k] * svdWide.S[k] * svdWide.Vt[k][j]
			}
			d := rec - wide[i][j]
			frobDiffSq += d * d
		}
	}
	if math.Sqrt(frobDiffSq) > 1e-13 {
		t.Fatalf("wide SVD reconstruction error too large: %.3e", math.Sqrt(frobDiffSq))
	}

	// 5. Real Symmetric Eigenvalue Decomposition: A * V = V * Lambda and V^T * V = I
	Sym := [][]float64{
		{4.0, -1.0, 2.0, 0.5},
		{-1.0, 3.0, 0.0, -1.5},
		{2.0, 0.0, 5.0, 1.0},
		{0.5, -1.5, 1.0, 2.0},
	}
	eig, err := EigenSymmetric(Sym)
	if err != nil {
		t.Fatalf("EigenSymmetric failed: %v", err)
	}
	for k := 1; k < eig.N; k++ {
		if eig.Values[k] < eig.Values[k-1] {
			t.Fatalf("eigenvalues not sorted ascending: %v", eig.Values)
		}
	}
	var eigResSq, orthoErrSq float64
	for i := 0; i < 4; i++ {
		for k := 0; k < 4; k++ {
			var av, vtv float64
			for j := 0; j < 4; j++ {
				av += Sym[i][j] * eig.Vectors[j][k]
				vtv += eig.Vectors[j][i] * eig.Vectors[j][k]
			}
			dEig := av - eig.Values[k]*eig.Vectors[i][k]
			eigResSq += dEig * dEig
			target := 0.0
			if i == k {
				target = 1.0
			}
			dO := vtv - target
			orthoErrSq += dO * dO
		}
	}
	if math.Sqrt(eigResSq) > 1e-13 || math.Sqrt(orthoErrSq) > 1e-13 {
		t.Fatalf("EigenSymmetric residual=%.3e orthoErr=%.3e", math.Sqrt(eigResSq), math.Sqrt(orthoErrSq))
	}
}

func TestSparseCSRSolversCGAndBiCGSTAB(t *testing.T) {
	// Build n=64 1D SPD Poisson matrix (-u'' + u) and solve with Jacobi-PCG
	n := 64
	rowPtr := make([]int, n+1)
	var colIdx []int
	var vals []float64
	rhs := make([]float64, n)
	for i := 0; i < n; i++ {
		if i > 0 {
			colIdx = append(colIdx, i-1)
			vals = append(vals, -1.0)
		}
		colIdx = append(colIdx, i)
		vals = append(vals, 2.25)
		if i < n-1 {
			colIdx = append(colIdx, i+1)
			vals = append(vals, -1.0)
		}
		rowPtr[i+1] = len(vals)
		rhs[i] = math.Sin(float64(i+1) * 0.2)
	}
	csrSPD, err := NewCSRMatrix(n, n, rowPtr, colIdx, vals)
	if err != nil {
		t.Fatalf("NewCSRMatrix SPD failed: %v", err)
	}
	// Verify Transpose bilinear identity <A x, y> == <x, A^T y>
	csrT := csrSPD.Transpose()
	yVec, _ := csrSPD.MatVec(rhs)
	ytVec, _ := csrT.MatVec(rhs)
	if math.Abs(dotVec(yVec, rhs)-dotVec(rhs, ytVec)) > 1e-13 {
		t.Fatalf("CSR Transpose adjoint check failed")
	}

	cgRes, err := SolveSparseCG(csrSPD, rhs, SparseSolverOptions{Tol: 1e-12, MaxIter: 200})
	if err != nil || !cgRes.Converged || cgRes.RelativeResidual > 1e-12 {
		t.Fatalf("SolveSparseCG failed: res=%+v err=%v", cgRes, err)
	}

	// Build non-symmetric convection-diffusion CSR matrix and solve with Jacobi-BiCGSTAB
	nsRowPtr := make([]int, n+1)
	var nsCol []int
	var nsVal []float64
	for i := 0; i < n; i++ {
		if i > 0 {
			nsCol = append(nsCol, i-1)
			nsVal = append(nsVal, -1.35) // upwind advection bias
		}
		nsCol = append(nsCol, i)
		nsVal = append(nsVal, 3.10)
		if i < n-1 {
			nsCol = append(nsCol, i+1)
			nsVal = append(nsVal, -0.65)
		}
		nsRowPtr[i+1] = len(nsVal)
	}
	csrNonSym, err := NewCSRMatrix(n, n, nsRowPtr, nsCol, nsVal)
	if err != nil {
		t.Fatalf("NewCSRMatrix non-sym failed: %v", err)
	}
	biRes, err := SolveSparseBiCGSTAB(csrNonSym, rhs, SparseSolverOptions{Tol: 1e-12, MaxIter: 300})
	if err != nil || !biRes.Converged || biRes.RelativeResidual > 1e-12 {
		t.Fatalf("SolveSparseBiCGSTAB failed: res=%+v err=%v", biRes, err)
	}
}

func TestNISTDLMFSpecialFunctions12To15Digits(t *testing.T) {
	// 1. Digamma (DLMF §5.15)
	psi1, err := Digamma(1.0)
	if err != nil || math.Abs(psi1 - -0.5772156649015329) > 1e-15 {
		t.Fatalf("Digamma(1) = %.16f, err=%v", psi1, err)
	}
	psiHalf, err := Digamma(0.5)
	if err != nil || math.Abs(psiHalf-(-0.5772156649015329-2.0*math.Ln2)) > 1e-14 {
		t.Fatalf("Digamma(0.5) = %.16f", psiHalf)
	}
	psiNeg, err := Digamma(-2.3)
	psiPos, _ := Digamma(-1.3)
	if err != nil || math.Abs((psiPos-psiNeg)-(1.0/-2.3)) > 1e-14 {
		t.Fatalf("Digamma negative recurrence failed: %.16f vs %.16f", psiPos-psiNeg, 1.0/-2.3)
	}
	if _, err := Digamma(-2.0); !errors.Is(err, ErrDomain) {
		t.Fatalf("expected ErrDomain at Digamma(-2) pole, got %v", err)
	}

	// 2. LogBeta & Regularized Incomplete Gamma / Beta (DLMF §5.12, §8.2, §8.17)
	lbHalf, err := LogBeta(0.5, 0.5)
	if err != nil || math.Abs(lbHalf-math.Log(math.Pi)) > 1e-15 {
		t.Fatalf("LogBeta(0.5, 0.5) = %.16f != ln(pi)", lbHalf)
	}
	lbLarge, err := LogBeta(500.0, 750.0)
	// Exact reference: lgamma(500)+lgamma(750)-lgamma(1250) = -843.19732535461026
	if err != nil || math.Abs(lbLarge - -843.1973253546103) > 1e-13 {
		t.Fatalf("LogBeta(500, 750) = %.15f", lbLarge)
	}
	// Extreme asymmetry B(1, 1e8) = 1/1e8 => ln B(1, 1e8) = -8*ln(10) (naive lgamma subtraction loses ~9 digits)
	lbAsym, err := LogBeta(1.0, 1e8)
	if err != nil || math.Abs(lbAsym - -math.Log(1e8)) > 1e-13 {
		t.Fatalf("LogBeta(1, 1e8) = %.15f != %.15f", lbAsym, -math.Log(1e8))
	}

	for _, tc := range [][2]float64{{2.0, 0.5}, {2.0, 5.0}, {12.5, 11.0}, {12.5, 18.0}, {100.0, 102.0}} {
		a, x := tc[0], tc[1]
		p, errP := RegIncGammaP(a, x)
		q, errQ := RegIncGammaQ(a, x)
		if errP != nil || errQ != nil || math.Abs((p+q)-1.0) > 1e-15 {
			t.Fatalf("RegIncGamma P+Q != 1 for a=%v x=%v: p=%v q=%v", a, x, p, q)
		}
	}
	// Exact analytical: Q(2, 3) = (1 + 3)*exp(-3) = 4*exp(-3)
	q23, _ := RegIncGammaQ(2.0, 3.0)
	if math.Abs(q23-4.0*math.Exp(-3.0)) > 1e-15 {
		t.Fatalf("RegIncGammaQ(2, 3) = %.16f != %.16f", q23, 4.0*math.Exp(-3.0))
	}

	// RegIncBeta symmetry & exact polynomial cases
	ib1, err := RegIncBeta(0.37, 4.5, 8.2)
	ib2, err2 := RegIncBeta(0.63, 8.2, 4.5)
	if err != nil || err2 != nil || math.Abs((ib1+ib2)-1.0) > 1e-15 {
		t.Fatalf("RegIncBeta symmetry failed: %.16f + %.16f != 1", ib1, ib2)
	}
	ibSymHalf, _ := RegIncBeta(0.5, 17.3, 17.3)
	if math.Abs(ibSymHalf-0.5) > 1e-15 {
		t.Fatalf("RegIncBeta(0.5, a, a) = %.16f != 0.5", ibSymHalf)
	}

	// 3. NormalCDF, NormalQuantile, ErfInv round-trips to full IEEE-754 accuracy
	for _, p := range []float64{1e-12, 1e-7, 0.025, 0.25, 0.5, 0.8413447460685429, 0.975, 1.0 - 1e-10} {
		z, err := NormalQuantile(p)
		if err != nil {
			t.Fatalf("NormalQuantile(%v) failed: %v", p, err)
		}
		pBack, err := NormalCDF(z)
		if err != nil || math.Abs(pBack-p) > 1e-14 {
			t.Fatalf("NormalCDF(NormalQuantile(%.12e)) = %.16e (diff %.3e)", p, pBack, math.Abs(pBack-p))
		}
	}
	for _, x := range []float64{-0.9999999, -0.75, -0.1, 0.0, 0.42, 0.99999999} {
		y, err := ErfInv(x)
		if err != nil {
			t.Fatalf("ErfInv(%v) failed: %v", x, err)
		}
		if math.Abs(math.Erf(y)-x) > 1e-15 {
			t.Fatalf("Erf(ErfInv(%.10f)) = %.16f (diff %.3e)", x, math.Erf(y), math.Abs(math.Erf(y)-x))
		}
	}

	// 4. Bessel J0, J1, Jn, I0, I1, K0, K1 (NIST DLMF §10)
	// First positive zero of J_0(x): j_{0,1} = 2.4048255576957727686
	j0Zero, err := BesselJ0(2.4048255576957728)
	if err != nil || math.Abs(j0Zero) > 1e-15 {
		t.Fatalf("BesselJ0(j_{0,1}) = %.3e, expected ~0", j0Zero)
	}
	// Verify against 16-digit NIST DLMF values across small, medium, and asymptotic regimes
	j0At10, _ := BesselJ0(10.0) // -0.245935764451348335
	j1At10, _ := BesselJ1(10.0) //  0.0434727461688614366
	j0At35, _ := BesselJ0(35.0) //  0.0380572985513250699 (check via math.J0 or Neumann sum)
	if math.Abs(j0At10 - -0.24593576445134834) > 1e-14 || math.Abs(j1At10-0.04347274616886144) > 1e-14 {
		t.Fatalf("BesselJ0/J1(10) mismatch: J0=%.16f J1=%.16f", j0At10, j1At10)
	}
	if math.Abs(j0At35-math.J0(35.0)) > 1e-14 {
		t.Fatalf("BesselJ0(35) = %.16f != %.16f", j0At35, math.J0(35.0))
	}
	// Neumann conservation identity: J_0(x)^2 + 2*sum_{n=1}^{35} J_n(x)^2 == 1
	for _, x := range []float64{1.7, 8.5, 16.0} {
		j0x, _ := BesselJ0(x)
		sumSq := j0x * j0x
		for n := 1; n <= 40; n++ {
			jn, err := BesselJn(n, x)
			if err != nil {
				t.Fatalf("BesselJn(%d, %v): %v", n, x, err)
			}
			sumSq += 2.0 * jn * jn
		}
		if math.Abs(sumSq-1.0) > 1e-14 {
			t.Fatalf("Neumann identity failed at x=%v: %.16f != 1", x, sumSq)
		}
	}

	// Modified Bessel NIST DLMF reference constants at x = 1.0 and exact Wronskian I0*K1 + I1*K0 = 1/x
	i0At1, _ := BesselI0(1.0)
	i1At1, _ := BesselI1(1.0)
	k0At1, _ := BesselK0(1.0)
	k1At1, _ := BesselK1(1.0)
	if math.Abs(i0At1-1.2660658777520084) > 1e-14 ||
		math.Abs(i1At1-0.5651591039924850) > 1e-14 ||
		math.Abs(k0At1-0.42102443824070834) > 1e-14 ||
		math.Abs(k1At1-0.6019072301972346) > 1e-14 {
		t.Fatalf("Modified Bessel at x=1 mismatch: I0=%.16f I1=%.16f K0=%.16f K1=%.16f", i0At1, i1At1, k0At1, k1At1)
	}
	for _, x := range []float64{0.15, 1.5, 2.0, 4.7, 15.0, 28.0, 45.0} {
		i0, _ := BesselI0(x)
		i1, _ := BesselI1(x)
		k0, err0 := BesselK0(x)
		k1, err1 := BesselK1(x)
		if err0 != nil || err1 != nil {
			t.Fatalf("BesselK at %v failed: %v %v", x, err0, err1)
		}
		wronskian := i0*k1 + i1*k0
		exactW := 1.0 / x
		if math.Abs(wronskian-exactW)/exactW > 1e-14 {
			t.Fatalf("Modified Bessel Wronskian failed at x=%v: got %.16e want %.16e", x, wronskian, exactW)
		}
	}

	// 5. Carlson RF & Complete Elliptic Integrals K(m), E(m) (DLMF §19)
	rfLemn, err := CarlsonRF(1.0, 2.0, 0.0)
	if err != nil || math.Abs(rfLemn-1.3110287771460599) > 1e-15 {
		t.Fatalf("CarlsonRF(1, 2, 0) = %.16f, err=%v", rfLemn, err)
	}
	// Legendre's exact elliptic relation: E(m)*K(1-m) + E(1-m)*K(m) - K(m)*K(1-m) == pi/2
	for _, m := range []float64{0.05, 0.25, 0.5, 0.8, 0.95} {
		km, err1 := EllipticK(m)
		k1m, err2 := EllipticK(1.0 - m)
		em, err3 := EllipticE(m)
		e1m, err4 := EllipticE(1.0 - m)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			t.Fatalf("EllipticK/E failed at m=%v", m)
		}
		legendre := em*k1m + e1m*km - km*k1m
		if math.Abs(legendre-0.5*math.Pi) > 1e-14 {
			t.Fatalf("Legendre elliptic identity failed at m=%v: %.16f != %.16f", m, legendre, 0.5*math.Pi)
		}
	}
	// Negative parameter m < 0
	eNeg, err := EllipticE(-1.0) // Lemniscate arc length parameter: E(-1) = 1.910098894513856
	if err != nil || math.Abs(eNeg-1.910098894513856) > 1e-14 {
		t.Fatalf("EllipticE(-1) = %.16f, err=%v", eNeg, err)
	}
}

func TestScientificStatisticsRegressionAndHypothesisTests(t *testing.T) {
	// 1. Compensated summary immunity to massive shift 1e9 + {1, 2, 3, 4, 5}
	shifted := []float64{1e9 + 1, 1e9 + 2, 1e9 + 3, 1e9 + 4, 1e9 + 5}
	st, err := SummarizeSample(shifted)
	if err != nil {
		t.Fatalf("SummarizeSample failed: %v", err)
	}
	if math.Abs(st.Mean-(1e9+3.0)) > 1e-7 || math.Abs(st.SampleVariance-2.5) > 1e-11 ||
		math.Abs(st.Skewness) > 1e-12 || math.Abs(st.Median-(1e9+3.0)) > 1e-9 || math.Abs(st.IQR-2.0) > 1e-9 {
		t.Fatalf("unexpected compensated SummaryStats on shifted data: %+v", st)
	}

	// 2. Exact Student-t (df=1 Cauchy), Chi-square (df=2 Exponential), and F distributions
	tCdf, _ := StudentTCDF(1.0, 1.0)
	tSurv, _ := StudentTSurvival(1.0, 1.0)
	if math.Abs(tCdf-0.75) > 1e-15 || math.Abs(tSurv-0.25) > 1e-15 {
		t.Fatalf("Cauchy Student-t(1, df=1) mismatch: cdf=%.16f surv=%.16f", tCdf, tSurv)
	}
	chiCdf, _ := ChiSquareCDF(4.0, 2.0)
	chiSurv, _ := ChiSquareSurvival(4.0, 2.0)
	if math.Abs(chiSurv-math.Exp(-2.0)) > 1e-15 || math.Abs((chiCdf+chiSurv)-1.0) > 1e-15 {
		t.Fatalf("ChiSquare(4, df=2) mismatch: cdf=%.16f surv=%.16f", chiCdf, chiSurv)
	}
	fCdf, _ := FDistCDF(2.5, 5.0, 10.0)
	fSurv, _ := FDistSurvival(2.5, 5.0, 10.0)
	if math.Abs((fCdf+fSurv)-1.0) > 1e-15 || fSurv <= 0.09 || fSurv >= 0.11 {
		t.Fatalf("FDist(2.5, 5, 10) mismatch: cdf=%.15f surv=%.15f", fCdf, fSurv)
	}

	// 3. FitOLS & FitRidge on linear model y = 3.0 + 2.0*x1 - 1.5*x2 + small noise
	X := [][]float64{
		{1, 2}, {2, 1}, {3, 4}, {4, 2},
		{5, 5}, {6, 3}, {7, 6}, {8, 4},
	}
	noise := []float64{0.01, -0.01, 0.02, -0.02, 0.01, -0.01, 0.015, -0.015}
	y := make([]float64, len(X))
	for i, row := range X {
		y[i] = 3.0 + 2.0*row[0] - 1.5*row[1] + noise[i]
	}
	ols, err := FitOLS(X, y, true)
	if err != nil {
		t.Fatalf("FitOLS failed: %v", err)
	}
	if math.Abs(ols.Coefficients[0]-3.0) > 0.05 ||
		math.Abs(ols.Coefficients[1]-2.0) > 0.02 ||
		math.Abs(ols.Coefficients[2] - -1.5) > 0.02 ||
		ols.R2 < 0.999 || ols.AdjustedR2 < 0.999 || ols.PValues[1] > 1e-6 {
		t.Fatalf("unexpected OLS fit: %+v", ols)
	}

	// Ridge regression on nearly collinear predictors stabilizes condition number
	XCol := [][]float64{
		{1, 1.0000001},
		{2, 2.0000002},
		{3, 2.9999999},
		{4, 4.0000001},
		{5, 5.0000000},
	}
	yCol := []float64{4, 7, 10, 13, 16}
	olsCol, _ := FitOLS(XCol, yCol, true)
	ridgeCol, err := FitRidge(XCol, yCol, 0.1, true)
	if err != nil {
		t.Fatalf("FitRidge failed: %v", err)
	}
	if ridgeCol.ConditionNumber >= olsCol.ConditionNumber || ridgeCol.R2 < 0.99 {
		t.Fatalf("expected Ridge to dramatically improve condition number: ridge=%.3e ols=%.3e r2=%.4f",
			ridgeCol.ConditionNumber, olsCol.ConditionNumber, ridgeCol.R2)
	}

	// 4. Welch two-sample t-test & Two-sample Kolmogorov-Smirnov test
	sA := []float64{10.1, 10.4, 9.8, 10.2, 10.0, 10.3, 9.9, 10.1}
	sB := []float64{12.5, 13.1, 11.9, 12.8, 13.4, 12.2, 12.9, 12.7}
	welch, err := WelchTTest(sA, sB)
	if err != nil {
		t.Fatalf("WelchTTest failed: %v", err)
	}
	if welch.TStatistic >= -10.0 || welch.PValue > 1e-6 {
		t.Fatalf("expected strong Welch separation: %+v", welch)
	}

	ksSame, err := KolmogorovSmirnov2Sample(sA, sA)
	if err != nil || ksSame.DStatistic != 0 || ksSame.PValue != 1.0 {
		t.Fatalf("expected D=0, p=1 for identical samples, got %+v err=%v", ksSame, err)
	}
	ksDiff, err := KolmogorovSmirnov2Sample(sA, sB)
	if err != nil || ksDiff.DStatistic != 1.0 || ksDiff.PValue > 1e-3 {
		t.Fatalf("expected D=1.0 and small p-value for disjoint samples, got %+v err=%v", ksDiff, err)
	}
}

func BenchmarkSciCompLinalgAndSpecial(b *testing.B) {
	b.Run("DenseLU64", func(b *testing.B) {
		n := 64
		A := make([][]float64, n)
		rhs := make([]float64, n)
		for i := 0; i < n; i++ {
			A[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				A[i][j] = math.Cos(float64(i*7+j*3) * 0.17)
			}
			A[i][i] += 8.0
			rhs[i] = float64(i + 1)
		}
		b.ResetTimer()
		for k := 0; k < b.N; k++ {
			lu, _ := DecomposeLU(A)
			_, _, _ = lu.Solve(rhs)
		}
	})
	b.Run("DenseSVD32", func(b *testing.B) {
		n := 32
		A := make([][]float64, n)
		for i := 0; i < n; i++ {
			A[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				A[i][j] = math.Sin(float64(i*5+j*11) * 0.23)
			}
		}
		b.ResetTimer()
		for k := 0; k < b.N; k++ {
			_, _ = DecomposeSVD(A)
		}
	})
	b.Run("SparseCG256", func(b *testing.B) {
		n := 256
		rp := make([]int, n+1)
		var ci []int
		var vs []float64
		rhs := make([]float64, n)
		for i := 0; i < n; i++ {
			if i > 0 {
				ci = append(ci, i-1)
				vs = append(vs, -1.0)
			}
			ci = append(ci, i)
			vs = append(vs, 2.05)
			if i < n-1 {
				ci = append(ci, i+1)
				vs = append(vs, -1.0)
			}
			rp[i+1] = len(vs)
			rhs[i] = 1.0
		}
		csr, _ := NewCSRMatrix(n, n, rp, ci, vs)
		opts := SparseSolverOptions{Tol: 1e-10, MaxIter: 500}
		b.ResetTimer()
		for k := 0; k < b.N; k++ {
			_, _ = SolveSparseCG(csr, rhs, opts)
		}
	})
	b.Run("NISTSpecialSuite", func(b *testing.B) {
		for k := 0; k < b.N; k++ {
			_, _ = Digamma(3.75)
			_, _ = RegIncBeta(0.42, 3.5, 7.2)
			_, _ = NormalQuantile(0.975)
			_, _ = BesselK0(4.5)
			_, _ = EllipticE(0.64)
		}
	})
}
