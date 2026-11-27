package mehrotra

import (
	"errors"
	"math"
	"testing"
)

func TestGoemansWilliamsonMaxCutSDPRelaxation(t *testing.T) {
	// 1. 4-cycle C_4: bipartite graph with 4 unit edges => exact Max-Cut = 4 and SDP relaxation = 4.0.
	c4Edges := []MaxCutEdge{
		{U: 0, V: 1, Weight: 1.0},
		{U: 1, V: 2, Weight: 1.0},
		{U: 2, V: 3, Weight: 1.0},
		{U: 3, V: 0, Weight: 1.0},
	}
	resC4, err := SolveGoemansWilliamsonMaxCutSDP(4, c4Edges, 1e-10)
	if err != nil {
		t.Fatalf("C4 Max-Cut SDP failed: %v", err)
	}
	certC4 := resC4.SDPResult
	if !certC4.PrimalFeasible || !certC4.DualFeasible || !certC4.PSDVerified || !certC4.ZeroDualityGapVerified {
		t.Fatalf("C4 SDP KKT certificates failed: %+v", certC4)
	}
	if math.Abs(resC4.SDPBound-4.0) > 1e-8 {
		t.Fatalf("expected C4 Max-Cut SDP bound 4.0, got %.12f", resC4.SDPBound)
	}

	// 2. Triangle K_3: optimal integer cut = 2, Goemans-Williamson SDP value = 9/4 = 2.25 > 2
	// attained by 3 unit vectors at 120 degrees (X_{ij} = -0.5 for i != j).
	k3Edges := []MaxCutEdge{
		{U: 0, V: 1, Weight: 1.0},
		{U: 1, V: 2, Weight: 1.0},
		{U: 2, V: 0, Weight: 1.0},
	}
	resK3, err := SolveGoemansWilliamsonMaxCutSDP(3, k3Edges, 1e-10)
	if err != nil {
		t.Fatalf("K3 Max-Cut SDP failed: %v", err)
	}
	certK3 := resK3.SDPResult
	if !certK3.PrimalFeasible || !certK3.DualFeasible || !certK3.PSDVerified || !certK3.ZeroDualityGapVerified {
		t.Fatalf("K3 SDP KKT certificates failed: %+v", certK3)
	}
	if math.Abs(resK3.SDPBound-2.25) > 1e-8 {
		t.Fatalf("expected K3 Max-Cut SDP bound 2.25 (9/4), got %.12f", resK3.SDPBound)
	}
	for i := 0; i < 3; i++ {
		if math.Abs(resK3.GramMatrixX[i][i]-1.0) > 1e-8 {
			t.Fatalf("expected diag(X)[%d]=1.0, got %.12f", i, resK3.GramMatrixX[i][i])
		}
		for j := i + 1; j < 3; j++ {
			if math.Abs(resK3.GramMatrixX[i][j] - -0.5) > 1e-7 {
				t.Fatalf("expected X[%d][%d]=-0.5 (120-deg vectors), got %.12f", i, j, resK3.GramMatrixX[i][j])
			}
		}
	}
}

func TestSDPEigenvalueDualityMatchesJacobi(t *testing.T) {
	cMat := [][]float64{
		{4.0, -1.2, 0.5, 0.0, 0.8},
		{-1.2, 2.5, -0.7, 0.4, -0.3},
		{0.5, -0.7, 1.0, -1.1, 0.2},
		{0.0, 0.4, -1.1, 3.2, -0.9},
		{0.8, -0.3, 0.2, -0.9, -0.6},
	}
	eigs, vecs, err := SymmetricJacobiEigen(cMat)
	if err != nil {
		t.Fatalf("SymmetricJacobiEigen failed: %v", err)
	}
	// Verify V * diag(eigs) * V^T reconstructs cMat to machine precision.
	for i := 0; i < 5; i++ {
		for j := 0; j < 5; j++ {
			var recon float64
			for k := 0; k < 5; k++ {
				recon += vecs[i][k] * eigs[k] * vecs[j][k]
			}
			if math.Abs(recon-cMat[i][j]) > 1e-12 {
				t.Fatalf("Jacobi spectral reconstruction mismatch at (%d,%d): %.3e", i, j, math.Abs(recon-cMat[i][j]))
			}
		}
	}

	ident := allocMatrix(5)
	negC := allocMatrix(5)
	for i := 0; i < 5; i++ {
		ident[i][i] = 1.0
		for j := 0; j < 5; j++ {
			negC[i][j] = -cMat[i][j]
		}
	}

	// min_{X >=_PSD 0, tr(X) = 1} <C, X> == lambda_min(C)
	minRes, err := SolveSDP(SDPRequest{
		C:         cMat,
		A:         [][][]float64{ident},
		B:         []float64{1.0},
		Tolerance: 1e-11,
	})
	if err != nil {
		t.Fatalf("min-eigenvalue SDP failed: %v", err)
	}
	if !minRes.PrimalFeasible || !minRes.DualFeasible || !minRes.PSDVerified || !minRes.ZeroDualityGapVerified {
		t.Fatalf("min-eigenvalue SDP certificates failed: %+v", minRes)
	}
	if math.Abs(minRes.PrimalObjective-eigs[0]) > 1e-9 || math.Abs(minRes.DualObjective-eigs[0]) > 1e-9 {
		t.Fatalf("min eigenvalue mismatch: Jacobi=%.12f, SDP primal=%.12f dual=%.12f",
			eigs[0], minRes.PrimalObjective, minRes.DualObjective)
	}

	// max_{X >=_PSD 0, tr(X) = 1} <C, X> == -min < -C, X > == lambda_max(C)
	maxRes, err := SolveSDP(SDPRequest{
		C:         negC,
		A:         [][][]float64{ident},
		B:         []float64{1.0},
		Tolerance: 1e-11,
	})
	if err != nil {
		t.Fatalf("max-eigenvalue SDP failed: %v", err)
	}
	sdpLambdaMax := -maxRes.PrimalObjective
	if math.Abs(sdpLambdaMax-eigs[len(eigs)-1]) > 1e-9 {
		t.Fatalf("max eigenvalue mismatch: Jacobi=%.12f, SDP=%.12f", eigs[len(eigs)-1], sdpLambdaMax)
	}

	// Block-diagonal SDP with 1x1 linear scalar slack block:
	//   minimize   <C_2, X_0>
	//   subject to tr(X_0) + s = 2.0,  X_0 in S^2_+,  s >= 0
	// where C_2 = [[-1, -2], [-2, -1]] has eigenvalues -3 and +1 => optimal tr(X_0) = 2, s = 0, obj = 2 * (-3) = -6.0.
	cBlock := [][]float64{
		{-1, -2, 0},
		{-2, -1, 0},
		{0, 0, 0},
	}
	aBlock := [][]float64{
		{1, 0, 0},
		{0, 1, 0},
		{0, 0, 1},
	}
	blkRes, err := SolveSDP(SDPRequest{
		C:         cBlock,
		A:         [][][]float64{aBlock},
		B:         []float64{2.0},
		Blocks:    []int{2, 1},
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("block-diagonal SDP failed: %v", err)
	}
	if !blkRes.PSDVerified || !blkRes.ZeroDualityGapVerified || math.Abs(blkRes.PrimalObjective - -6.0) > 1e-8 {
		t.Fatalf("expected block-diagonal SDP objective -6.0, got %.10f (%+v)", blkRes.PrimalObjective, blkRes)
	}
}

func TestUnivariateSOSGlobalOptimizationAndGradientTrap(t *testing.T) {
	// 1. Degenerate flat-minimum quartic: p(x) = (x - 1)^4 + 4 = 5 - 4x + 6x^2 - 4x^3 + x^4 => gamma* = 4.0.
	resFlat, err := MinimizeUnivariatePolynomialSOS(UnivariateSOSRequest{
		Coeffs:    []float64{5, -4, 6, -4, 1},
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("MinimizeUnivariatePolynomialSOS((x-1)^4+4) failed: %v", err)
	}
	if !resFlat.SOSCertificateVerified {
		t.Fatalf("expected SOS certificate verified on (x-1)^4+4: %+v", resFlat)
	}
	if math.Abs(resFlat.GlobalLowerBound-4.0) > 1e-7 {
		t.Fatalf("expected gamma*=4.0, got %.10f", resFlat.GlobalLowerBound)
	}
	if resFlat.MaxCoeffReconstructionError > 1e-6 {
		t.Fatalf("SOS coefficient reconstruction error too large: %.3e", resFlat.MaxCoeffReconstructionError)
	}

	// 2. Asymmetric two-well non-convex quartic: p(x) = x^4 - 3x^2 + 2x + 5.
	//    Critical points of p'(x) = 4x^3 - 6x + 2 = 2(x - 1)(2x^2 + 2x - 1):
	//      - x = 1: strict local minimum p(1) = 5.0 (traps gradient descent started at x_0 = 2.0!)
	//      - x = (-1 - sqrt(3))/2 = -1.366025403784...: exact global minimum gamma* = (11 - 6*sqrt(3))/4 = 0.151923788647.
	xGD := 2.0
	for step := 0; step < 500; step++ {
		grad := 4*xGD*xGD*xGD - 6*xGD + 2
		xGD -= 0.02 * grad
	}
	gdVal := evalUnivariatePoly([]float64{5, 2, -3, 0, 1}, xGD)
	if math.Abs(gdVal-5.0) > 1e-6 {
		t.Fatalf("expected gradient descent from x0=2.0 to trap at local min 5.0, got %.8f", gdVal)
	}

	resTwoWell, err := MinimizeUnivariatePolynomialSOS(UnivariateSOSRequest{
		Coeffs:    []float64{5, 2, -3, 0, 1},
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("MinimizeUnivariatePolynomialSOS(two-well) failed: %v", err)
	}
	if !resTwoWell.SOSCertificateVerified {
		t.Fatalf("expected SOS certificate verified on two-well quartic: %+v", resTwoWell)
	}
	wantGamma := (11.0 - 6.0*math.Sqrt(3.0)) / 4.0
	wantX := (-1.0 - math.Sqrt(3.0)) / 2.0
	if math.Abs(resTwoWell.GlobalLowerBound-wantGamma) > 1e-8 {
		t.Fatalf("expected exact global min %.12f (<< trapped GD %.2f), got %.12f",
			wantGamma, gdVal, resTwoWell.GlobalLowerBound)
	}
	if math.Abs(resTwoWell.ExtractedMinimizerX-wantX) > 1e-7 {
		t.Fatalf("expected Lasserre moment-extracted minimizer %.10f, got %.10f",
			wantX, resTwoWell.ExtractedMinimizerX)
	}
	if resTwoWell.MaxCoeffReconstructionError > 1e-8 {
		t.Fatalf("expected SOS expansion error < 1e-8, got %.3e", resTwoWell.MaxCoeffReconstructionError)
	}

	// 3. Multi-well degree-6 polynomial: p(x) = (x^3 - 3x)^2 + (x + 1)^2 + 2 = 3 + 2x + 10x^2 - 6x^4 + x^6.
	resDeg6, err := MinimizeUnivariatePolynomialSOS(UnivariateSOSRequest{
		Coeffs:    []float64{3, 2, 10, 0, -6, 0, 1},
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("MinimizeUnivariatePolynomialSOS(degree-6) failed: %v", err)
	}
	if !resDeg6.SOSCertificateVerified || resDeg6.MaxCoeffReconstructionError > 1e-6 {
		t.Fatalf("degree-6 SOS certificate failed: err=%.3e, verified=%v",
			resDeg6.MaxCoeffReconstructionError, resDeg6.SOSCertificateVerified)
	}
	// Check global optimality against a fine 10,000-point grid over [-2.5, 2.5].
	gridMin := math.Inf(1)
	for i := 0; i <= 10000; i++ {
		x := -2.5 + 5.0*float64(i)/10000.0
		if v := evalUnivariatePoly([]float64{3, 2, 10, 0, -6, 0, 1}, x); v < gridMin {
			gridMin = v
		}
	}
	if math.Abs(resDeg6.GlobalLowerBound-gridMin) > 1e-5 {
		t.Fatalf("degree-6 SOS lower bound %.8f disagrees with grid minimum %.8f", resDeg6.GlobalLowerBound, gridMin)
	}
}

func TestBivariateSOSAndMotzkinSeparation(t *testing.T) {
	// 1. Parrilo's coupled homogeneous quartic: P(x1, x2) = 2 x1^4 + 2 x1^3 x2 - x1^2 x2^2 + 5 x2^4.
	parriloQuartic := []BivariateTerm{
		{DegX1: 4, DegX2: 0, Coeff: 2.0},
		{DegX1: 3, DegX2: 1, Coeff: 2.0},
		{DegX1: 2, DegX2: 2, Coeff: -1.0},
		{DegX1: 0, DegX2: 4, Coeff: 5.0},
	}
	resParrilo, err := VerifyBivariateSOS(BivariateSOSRequest{
		Polynomial: parriloQuartic,
		Tolerance:  1e-10,
	})
	if err != nil {
		t.Fatalf("VerifyBivariateSOS(Parrilo quartic) failed: %v", err)
	}
	if !resParrilo.IsSOS || !resParrilo.SOSCertificateVerified || resParrilo.MinEigenvalueMargin <= 0.1 {
		t.Fatalf("expected strictly interior SOS certificate for Parrilo quartic, got %+v", resParrilo)
	}
	if resParrilo.MaxCoeffReconstructionError > 1e-7 {
		t.Fatalf("Parrilo quartic SOS reconstruction error too high: %.3e", resParrilo.MaxCoeffReconstructionError)
	}

	// 2. Non-convex 2D Rosenbrock valley over full inhomogeneous basis [1, x1, x2, x1^2, x1*x2, x2^2]:
	//    R(x1, x2) = (1 - x1)^2 + 10*(x2 - x1^2)^2 = 1 - 2*x1 + x1^2 + 10*x2^2 - 20*x1^2*x2 + 10*x1^4.
	rosenbrock := []BivariateTerm{
		{DegX1: 0, DegX2: 0, Coeff: 1.0},
		{DegX1: 1, DegX2: 0, Coeff: -2.0},
		{DegX1: 2, DegX2: 0, Coeff: 1.0},
		{DegX1: 0, DegX2: 2, Coeff: 10.0},
		{DegX1: 2, DegX2: 1, Coeff: -20.0},
		{DegX1: 4, DegX2: 0, Coeff: 10.0},
	}
	resRosen, err := VerifyBivariateSOS(BivariateSOSRequest{
		Polynomial: rosenbrock,
		Basis:      buildGradedLexBasis(0, 2),
		Tolerance:  1e-10,
	})
	if err != nil {
		t.Fatalf("VerifyBivariateSOS(Rosenbrock) failed: %v", err)
	}
	if !resRosen.IsSOS || !resRosen.SOSCertificateVerified || resRosen.MaxCoeffReconstructionError > 1e-6 {
		t.Fatalf("expected exact SOS certificate for 2D Rosenbrock: %+v", resRosen)
	}

	// 3. Motzkin's 1967 polynomial M(x1, x2) = x1^4 x2^2 + x1^2 x2^4 - 3 x1^2 x2^2 + 1:
	//    Globally non-negative on R^2 by AM-GM, yet famously NOT a sum of squares!
	motzkin := []BivariateTerm{
		{DegX1: 4, DegX2: 2, Coeff: 1.0},
		{DegX1: 2, DegX2: 4, Coeff: 1.0},
		{DegX1: 2, DegX2: 2, Coeff: -3.0},
		{DegX1: 0, DegX2: 0, Coeff: 1.0},
	}
	resMotzkin, err := VerifyBivariateSOS(BivariateSOSRequest{
		Polynomial: motzkin,
		Tolerance:  1e-9,
	})
	if err != nil {
		t.Fatalf("VerifyBivariateSOS(Motzkin) returned unexpected error: %v", err)
	}
	if resMotzkin.IsSOS || resMotzkin.MinEigenvalueMargin > -1e-3 {
		t.Fatalf("expected Motzkin polynomial to be refuted as non-SOS, got margin=%.6f IsSOS=%v",
			resMotzkin.MinEigenvalueMargin, resMotzkin.IsSOS)
	}
}

func TestNonlinearSOSLyapunovStability2D(t *testing.T) {
	// 1. Nonlinear quadratic vector field: dx1/dt = -x1 + x2^2, dx2/dt = -x2 - x1*x2
	//    Verify both automatic SDP Lyapunov synthesis AND explicit candidate V(x) = x1^2 + x2^2.
	f1A := []BivariateTerm{{DegX1: 1, DegX2: 0, Coeff: -1.0}, {DegX1: 0, DegX2: 2, Coeff: 1.0}}
	f2A := []BivariateTerm{{DegX1: 0, DegX2: 1, Coeff: -1.0}, {DegX1: 1, DegX2: 1, Coeff: -1.0}}

	resSynth, err := VerifySOSLyapunovStability2D(SOSLyapunovRequest2D{
		F1:              f1A,
		F2:              f2A,
		SynthesisDegree: 2,
		Epsilon:         0.2,
		Tolerance:       1e-9,
	})
	if err != nil {
		t.Fatalf("VerifySOSLyapunovStability2D(synthesized) failed: %v", err)
	}
	if !resSynth.GloballyAsymptoticallyStable ||
		!resSynth.PositivityCertificate.SOSCertificateVerified ||
		!resSynth.DecreaseCertificate.SOSCertificateVerified {
		t.Fatalf("expected globally asymptotically stable certificate from synthesized V: %+v", resSynth)
	}

	// 2. Nonlinear cubic vector field: dx1/dt = -x1 - 2*x2^2 - x1^3, dx2/dt = -x2 + x1*x2 - x2^3
	//    with anisotropic Lyapunov function synthesized automatically or given as V = x1^2 + 2*x2^2 + 0.5*x1^4 + x2^4.
	f1B := []BivariateTerm{
		{DegX1: 1, DegX2: 0, Coeff: -1.0},
		{DegX1: 0, DegX2: 2, Coeff: -2.0},
		{DegX1: 3, DegX2: 0, Coeff: -1.0},
	}
	f2B := []BivariateTerm{
		{DegX1: 0, DegX2: 1, Coeff: -1.0},
		{DegX1: 1, DegX2: 1, Coeff: 1.0},
		{DegX1: 0, DegX2: 3, Coeff: -1.0},
	}
	resCubic, err := VerifySOSLyapunovStability2D(SOSLyapunovRequest2D{
		F1:      f1B,
		F2:      f2B,
		CandidateV: []BivariateTerm{
			{DegX1: 2, DegX2: 0, Coeff: 1.0},
			{DegX1: 0, DegX2: 2, Coeff: 2.0},
		},
		Epsilon:   0.25,
		Tolerance: 1e-9,
	})
	if err != nil {
		t.Fatalf("VerifySOSLyapunovStability2D(cubic) failed: %v", err)
	}
	if !resCubic.GloballyAsymptoticallyStable {
		t.Fatalf("expected global stability certificate on cubic nonlinear dynamics: %+v", resCubic)
	}

	// 3. Coupled degree-4 polynomial Lyapunov certificate V(x) = x1^2 + x2^2 + 0.5*(x1^4 + x2^4)
	//    on rotational-damping dynamics dx1/dt = -x1 + x2, dx2/dt = -x1 - x2.
	resQuarticV, err := VerifySOSLyapunovStability2D(SOSLyapunovRequest2D{
		F1: []BivariateTerm{{1, 0, -1}, {0, 1, 1}},
		F2: []BivariateTerm{{1, 0, -1}, {0, 1, -1}},
		CandidateV: []BivariateTerm{
			{2, 0, 1.0},
			{0, 2, 1.0},
			{4, 0, 0.5},
			{0, 4, 0.5},
		},
		Epsilon:   0.25,
		Tolerance: 1e-9,
	})
	if err != nil {
		t.Fatalf("VerifySOSLyapunovStability2D(quartic V) failed: %v", err)
	}
	if !resQuarticV.GloballyAsymptoticallyStable {
		t.Fatalf("expected quartic Lyapunov SOS certificate verified: %+v", resQuarticV)
	}

	// 4. System with rival equilibrium (-2, 1): dx1/dt = -x1 - 2*x2^2, dx2/dt = -x2 - x1*x2 - x2^3
	//    is NOT globally asymptotically stable; SOS verifier must refuse certification.
	resNotGlobal, err := VerifySOSLyapunovStability2D(SOSLyapunovRequest2D{
		F1:              []BivariateTerm{{1, 0, -1}, {0, 2, -2}},
		F2:              []BivariateTerm{{0, 1, -1}, {1, 1, -1}, {0, 3, -1}},
		CandidateV:      []BivariateTerm{{2, 0, 1}, {0, 2, 2}},
		Epsilon:         0.1,
		Tolerance:       1e-9,
	})
	if err != nil {
		t.Fatalf("unexpected error on non-globally-stable system: %v", err)
	}
	if resNotGlobal.GloballyAsymptoticallyStable {
		t.Fatalf("expected false global stability certificate when rival equilibrium (-2,1) exists")
	}
}

func TestSDPAndSOSValidationErrors(t *testing.T) {
	if _, err := SolveSDP(SDPRequest{}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram on empty SDPRequest, got %v", err)
	}
	// Asymmetric C matrix must be rejected.
	if _, err := SolveSDP(SDPRequest{
		C: [][]float64{{1, 2}, {0, 1}},
		A: [][][]float64{{{1, 0}, {0, 1}}},
		B: []float64{1},
	}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram on asymmetric C, got %v", err)
	}
	// Contradictory primal trace constraints tr(X) = -1 with X >=_PSD 0 must fail with ErrNonConvergent.
	if _, err := SolveSDP(SDPRequest{
		C:             [][]float64{{1, 0}, {0, 1}},
		A:             [][][]float64{{{1, 0}, {0, 1}}},
		B:             []float64{-1.0},
		MaxIterations: 50,
	}); !errors.Is(err, ErrNonConvergent) {
		t.Fatalf("expected ErrNonConvergent on tr(X)=-1, got %v", err)
	}
	// Odd-degree or negative leading coefficient in MinimizeUnivariatePolynomialSOS.
	if _, err := MinimizeUnivariatePolynomialSOS(UnivariateSOSRequest{Coeffs: []float64{1, 2, 3, 4}}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram on odd-degree univariate polynomial, got %v", err)
	}
	if _, err := MinimizeUnivariatePolynomialSOS(UnivariateSOSRequest{Coeffs: []float64{1, 0, -1}}); !errors.Is(err, ErrInvalidProgram) {
		t.Fatalf("expected ErrInvalidProgram on negative leading coefficient, got %v", err)
	}
}

func BenchmarkPrimalDualSDPAndSOSCertificate(b *testing.B) {
	reqUni := UnivariateSOSRequest{
		Coeffs:    []float64{5, 2, -3, 0, 1},
		Tolerance: 1e-9,
	}
	reqLyap := SOSLyapunovRequest2D{
		F1:        []BivariateTerm{{1, 0, -1}, {0, 2, 1}},
		F2:        []BivariateTerm{{0, 1, -1}, {1, 1, -1}},
		CandidateV: []BivariateTerm{{2, 0, 1}, {0, 2, 1}},
		Epsilon:   0.2,
		Tolerance: 1e-9,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resU, err := MinimizeUnivariatePolynomialSOS(reqUni)
		if err != nil || !resU.SOSCertificateVerified {
			b.Fatalf("univariate SOS benchmark failed: %v", err)
		}
		resL, err := VerifySOSLyapunovStability2D(reqLyap)
		if err != nil || !resL.GloballyAsymptoticallyStable {
			b.Fatalf("Lyapunov SOS benchmark failed: %v", err)
		}
	}
}
