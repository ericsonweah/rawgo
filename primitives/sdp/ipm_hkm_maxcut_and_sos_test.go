package sdp

import (
	"math"
	"testing"
)

func TestSolveSDPPrimalDualDirectionsNTHKMAHO(t *testing.T) {
	// Test a dense 4x4 SDP across all three canonical Monteiro-Zhang search directions: NT, HKM, AHO.
	C := [][]float64{
		{2.0, 0.5, -0.3, 0.1},
		{0.5, 3.0, 0.4, -0.2},
		{-0.3, 0.4, 2.5, 0.6},
		{0.1, -0.2, 0.6, 1.8},
	}
	A0 := [][]float64{
		{1, 0, 0, 0},
		{0, 1, 0, 0},
		{0, 0, 1, 0},
		{0, 0, 0, 1},
	}
	A1 := [][]float64{
		{1, 0.5, 0, 0},
		{0.5, 0, 0.5, 0},
		{0, 0.5, 0, 0.5},
		{0, 0, 0.5, -1},
	}
	A2 := [][]float64{
		{0, 0, 1, 0},
		{0, 2, 0, 0},
		{1, 0, 0, 0},
		{0, 0, 0, 1},
	}

	var refObj float64
	for idx, dir := range []string{"NT", "HKM", "AHO"} {
		sol, err := SolveSDPPrimalDual(SDPProblem{
			Dimension: 4,
			C:         C,
			A:         [][][]float64{A0, A1, A2},
			B:         []float64{4.0, 0.8, 2.2},
			Direction: dir,
			Tolerance: 1e-10,
		})
		if err != nil {
			t.Fatalf("SolveSDPPrimalDual(%s) error: %v", dir, err)
		}
		if !sol.Converged || !sol.KKTVerified || !sol.StrictlyPDVerified {
			t.Fatalf("SolveSDPPrimalDual(%s) failed KKT/PD verification: %+v", dir, sol)
		}
		if sol.RelativeDualityGap >= 1e-8 || sol.RelativePrimalRes >= 1e-8 || sol.RelativeDualRes >= 1e-8 {
			t.Fatalf("SolveSDPPrimalDual(%s) expected relative gap/residuals < 1e-8, got gap=%e rp=%e rd=%e",
				dir, sol.RelativeDualityGap, sol.RelativePrimalRes, sol.RelativeDualRes)
		}
		if sol.MinEigenvalueX <= 0 || sol.MinEigenvalueZ <= 0 {
			t.Fatalf("SolveSDPPrimalDual(%s) expected strictly PD final iterates, got eigX=%e eigZ=%e",
				dir, sol.MinEigenvalueX, sol.MinEigenvalueZ)
		}
		if idx == 0 {
			refObj = sol.PrimalObjective
		} else if math.Abs(sol.PrimalObjective-refObj) > 1e-7 {
			t.Fatalf("direction %s objective %.10f disagrees with NT %.10f", dir, sol.PrimalObjective, refObj)
		}
	}
}

func TestMaxCutGoemansWilliamsonWithAllDirections(t *testing.T) {
	wantC5 := (25.0 + 5.0*math.Sqrt(5.0)) / 8.0
	for _, dir := range []string{"NT", "HKM", "AHO"} {
		req := BuildPentagonC5MaxCutBenchmark()
		req.Direction = dir
		res, err := SolveMaxCutGoemansWilliamson(req)
		if err != nil {
			t.Fatalf("MaxCut C5 (%s) error: %v", dir, err)
		}
		if res.SDPSolution == nil || res.SDPSolution.RelativeDualityGap >= 1e-8 {
			t.Fatalf("MaxCut C5 (%s) expected SDP relative gap < 1e-8, got %+v", dir, res.SDPSolution)
		}
		if math.Abs(res.SDPRelaxationBound-wantC5) > 1e-7 {
			t.Fatalf("MaxCut C5 (%s) bound = %.10f, want %.10f", dir, res.SDPRelaxationBound, wantC5)
		}
		// Analytical GW expected cut on C5: optimal X_{u,u+1} = -cos(pi/5) = -(1+sqrt(5))/4,
		// so E[Cut] = 5 * arccos(-cos(pi/5)) / pi = 5 * (4/5) = 4.0 >= 0.87856 * wantC5!
		wantExp := 5.0 * math.Acos(-(1.0+math.Sqrt(5.0))/4.0) / math.Pi
		if math.Abs(res.ExpectedGWCutValue-wantExp) > 1e-5 {
			t.Fatalf("MaxCut C5 (%s) expected GW analytical cut %.8f, got %.8f", dir, wantExp, res.ExpectedGWCutValue)
		}
		if !res.GWBoundVerified || !res.UpperBoundValid || res.RoundedCutValue != 4.0 {
			t.Fatalf("MaxCut C5 (%s) rounding check failed: %+v", dir, res)
		}
	}
}

func TestRepairCorrelationMatrixSDPHighamAndStressedPortfolio(t *testing.T) {
	// 1. Higham (2002) canonical 3x3 invalid correlation matrix: G_{01}=G_{12}=1, G_{02}=0
	// Minimum eigenvalue of G is 1 - sqrt(2) = -0.41421356...
	G3 := [][]float64{
		{1.0, 1.0, 0.0},
		{1.0, 1.0, 1.0},
		{0.0, 1.0, 1.0},
	}
	rep3, err := RepairCorrelationMatrixSDP(CorrelationRepairRequest{
		Matrix:    G3,
		Direction: "NT",
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("RepairCorrelationMatrixSDP(G3): %v", err)
	}
	if !rep3.ValidCorrelation || rep3.SDPSolution.RelativeDualityGap >= 1e-8 {
		t.Fatalf("expected valid repaired 3x3 correlation & gap < 1e-8, got %+v", rep3)
	}
	if rep3.InputMinEigenvalue >= -0.41 || rep3.OutputMinEigenvalue < -1e-9 || rep3.MaxUnitDiagDefect > 1e-9 {
		t.Fatalf("unexpected eigenvalue/diagonal metrics: inMin=%f outMin=%e diagDef=%e",
			rep3.InputMinEigenvalue, rep3.OutputMinEigenvalue, rep3.MaxUnitDiagDefect)
	}
	// Exact Higham nearest correlation matrix for G3 solves 4x^3 - x - 1 = 0 =>
	// X_{01} = X_{12} = x = 0.7606898534, X_{02} = 2*x^2 - 1 = 0.1572979068.
	if math.Abs(rep3.RepairedMatrix[0][1]-0.7606898534) > 1e-5 || math.Abs(rep3.RepairedMatrix[0][2]-0.1572979068) > 1e-5 {
		t.Fatalf("Higham 3x3 exact optimum mismatch: X01=%.8f X02=%.8f",
			rep3.RepairedMatrix[0][1], rep3.RepairedMatrix[0][2])
	}

	// 2. Stressed 5x5 multi-asset correlation matrix with strict eigenvalue floor >= 0.05
	G5 := [][]float64{
		{1.00, 0.92, 0.88, -0.75, 0.60},
		{0.92, 1.00, -0.45, -0.80, 0.55},
		{0.88, -0.45, 1.00, 0.70, -0.65},
		{-0.75, -0.80, 0.70, 1.00, 0.85},
		{0.60, 0.55, -0.65, 0.85, 1.00},
	}
	rep5, err := RepairCorrelationMatrixSDP(CorrelationRepairRequest{
		Matrix:        G5,
		MinEigenFloor: 0.05,
		Direction:     "NT",
		Tolerance:     1e-10,
	})
	if err != nil {
		t.Fatalf("RepairCorrelationMatrixSDP(G5): %v", err)
	}
	if !rep5.ValidCorrelation || rep5.InputMinEigenvalue >= 0 || rep5.OutputMinEigenvalue < 0.05-1e-7 {
		t.Fatalf("expected stressed 5x5 repair with min eigenvalue >= 0.05, got inMin=%f outMin=%f",
			rep5.InputMinEigenvalue, rep5.OutputMinEigenvalue)
	}
	if rep5.SDPSolution.RelativeDualityGap >= 1e-8 {
		t.Fatalf("expected 5x5 correlation SDP relative gap < 1e-8, got %e", rep5.SDPSolution.RelativeDualityGap)
	}
}

func TestCertifyPolynomialSOSUnivariateBivariateAndMotzkinRejection(t *testing.T) {
	// 1. Univariate degree-6 SOS vanishing at x=0:
	// p(x) = x^2*(x^2 - x + 1)^2 + 0.5*x^2*(x - 1)^2 = x^6 - 2x^5 + 3.5x^4 - 3x^3 + 1.5x^2
	uniCoeffs := []float64{0.0, 0.0, 1.5, -3.0, 3.5, -2.0, 1.0}
	certUni, err := CertifyPolynomialSOS(SOSPolynomialRequest{
		UnivariateCoeffs: uniCoeffs,
		Direction:        "NT",
		Tolerance:        1e-10,
	})
	if err != nil {
		t.Fatalf("CertifyPolynomialSOS(univariate): %v", err)
	}
	if !certUni.Certified || certUni.MaxCoeffDefect > 1e-8 || certUni.MinGramEigenvalue < -1e-9 {
		t.Fatalf("univariate SOS certificate failed: %+v", certUni)
	}
	for _, x := range []float64{-2.3, -0.7, 0.0, 0.5, 1.9} {
		want := 0.0
		for d, c := range uniCoeffs {
			want += c * powInt(x, d)
		}
		got := certUni.EvaluateGram(x, 0)
		if math.Abs(got-want) > 1e-7*(1.0+math.Abs(want)) {
			t.Fatalf("univariate Gram eval mismatch at x=%f: got %.10f want %.10f", x, got, want)
		}
	}

	// 2a. Strictly positive bivariate degree-4 SOS polynomial (Slater interior Q > 0):
	// p_strict(x, y) = (x^2 - y)^2 + (x*y - 1)^2 + 0.5*(x - y)^2 + 0.5*(1 + x^2 + y^2)^2
	strictBivTerms := []PolynomialTerm{
		{ExponX: 4, ExponY: 0, Coeff: 1.5},
		{ExponX: 0, ExponY: 4, Coeff: 0.5},
		{ExponX: 2, ExponY: 2, Coeff: 2.0},
		{ExponX: 2, ExponY: 1, Coeff: -2.0},
		{ExponX: 2, ExponY: 0, Coeff: 1.5},
		{ExponX: 1, ExponY: 1, Coeff: -3.0},
		{ExponX: 0, ExponY: 2, Coeff: 2.5},
		{ExponX: 0, ExponY: 0, Coeff: 1.5},
	}
	certStrictBiv, err := CertifyPolynomialSOS(SOSPolynomialRequest{
		NumVars:   2,
		Terms:     strictBivTerms,
		Direction: "NT",
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("CertifyPolynomialSOS(strict bivariate): %v", err)
	}
	if !certStrictBiv.Certified || certStrictBiv.MaxCoeffDefect > 1e-9 || certStrictBiv.SDPSolution.RelativeDualityGap >= 1e-9 {
		t.Fatalf("strict bivariate SOS expected defect & gap < 1e-9, got defect=%e gap=%e",
			certStrictBiv.MaxCoeffDefect, certStrictBiv.SDPSolution.RelativeDualityGap)
	}

	// 2b. Degenerate boundary bivariate degree-4 SOS with real zero at (1, 1):
	// p(x, y) = (x^2 - y)^2 + (x*y - 1)^2 + 0.5*(x - y)^2  (p(1,1) == 0 => rank-deficient face!)
	bivTerms := []PolynomialTerm{
		{ExponX: 4, ExponY: 0, Coeff: 1.0},
		{ExponX: 2, ExponY: 2, Coeff: 1.0},
		{ExponX: 2, ExponY: 1, Coeff: -2.0},
		{ExponX: 2, ExponY: 0, Coeff: 0.5},
		{ExponX: 1, ExponY: 1, Coeff: -3.0},
		{ExponX: 0, ExponY: 2, Coeff: 1.5},
		{ExponX: 0, ExponY: 0, Coeff: 1.0},
	}
	certBiv, err := CertifyPolynomialSOS(SOSPolynomialRequest{
		NumVars:   2,
		Terms:     bivTerms,
		Direction: "NT",
		Tolerance: 1e-10,
	})
	if err != nil {
		t.Fatalf("CertifyPolynomialSOS(bivariate): %v", err)
	}
	if !certBiv.Certified || certBiv.MaxCoeffDefect > 1e-8 || certBiv.MinGramEigenvalue < -1e-9 {
		t.Fatalf("bivariate SOS certificate failed: defect=%e minEig=%e",
			certBiv.MaxCoeffDefect, certBiv.MinGramEigenvalue)
	}
	for _, pt := range [][2]float64{{-1.4, 0.8}, {0.7, 1.3}, {1.0, 1.0}, {-0.5, -1.2}} {
		x, y := pt[0], pt[1]
		want := (x*x-y)*(x*x-y) + (x*y-1.0)*(x*y-1.0) + 0.5*(x-y)*(x-y)
		got := certBiv.EvaluateGram(x, y)
		if math.Abs(got-want) > 1e-7*(1.0+math.Abs(want)) {
			t.Fatalf("bivariate Gram eval mismatch at (%f,%f): got %.10f want %.10f", x, y, got, want)
		}
		// Verify explicit square factors sum_r (f_r . v)^2 == want
		sumSq := 0.0
		for _, f := range certBiv.SquareFactors {
			qVal := 0.0
			for bi, m := range certBiv.Basis {
				qVal += f[bi] * powInt(x, m.ExponX) * powInt(y, m.ExponY)
			}
			sumSq += qVal * qVal
		}
		if math.Abs(sumSq-want) > 1e-7*(1.0+math.Abs(want)) {
			t.Fatalf("bivariate SquareFactors mismatch at (%f,%f): got %.10f want %.10f", x, y, sumSq, want)
		}
	}

	// 3. Negative test: Motzkin polynomial M(x, y) = x^4*y^2 + x^2*y^4 - 3*x^2*y^2 + 1
	// Globally >= 0 everywhere on R^2 by AM-GM, yet famously NOT a Sum of Squares!
	motzkin, err := CertifyPolynomialSOS(SOSPolynomialRequest{
		NumVars: 2,
		Terms: []PolynomialTerm{
			{ExponX: 4, ExponY: 2, Coeff: 1.0},
			{ExponX: 2, ExponY: 4, Coeff: 1.0},
			{ExponX: 2, ExponY: 2, Coeff: -3.0},
			{ExponX: 0, ExponY: 0, Coeff: 1.0},
		},
	})
	if err != nil {
		t.Fatalf("CertifyPolynomialSOS(Motzkin) unexpected error: %v", err)
	}
	if motzkin.Certified {
		t.Fatalf("Motzkin polynomial must NOT be certified as SOS without denominators! got %+v", motzkin)
	}

	// 4. Artin/Reznick multiplier: (1 + x^2 + y^2) * M(x, y) IS a Sum of Squares of degree 8!
	var artinTerms []PolynomialTerm
	motzkinBase := []PolynomialTerm{
		{ExponX: 4, ExponY: 2, Coeff: 1.0},
		{ExponX: 2, ExponY: 4, Coeff: 1.0},
		{ExponX: 2, ExponY: 2, Coeff: -3.0},
		{ExponX: 0, ExponY: 0, Coeff: 1.0},
	}
	mult := []PolynomialTerm{
		{ExponX: 0, ExponY: 0, Coeff: 1.0},
		{ExponX: 2, ExponY: 0, Coeff: 1.0},
		{ExponX: 0, ExponY: 2, Coeff: 1.0},
	}
	for _, a := range mult {
		for _, b := range motzkinBase {
			artinTerms = append(artinTerms, PolynomialTerm{
				ExponX: a.ExponX + b.ExponX,
				ExponY: a.ExponY + b.ExponY,
				Coeff:  a.Coeff * b.Coeff,
			})
		}
	}
	artinCert, err := CertifyPolynomialSOS(SOSPolynomialRequest{
		NumVars:   2,
		Terms:     artinTerms,
		Direction: "NT",
		Tolerance: 1e-9,
	})
	if err != nil {
		t.Fatalf("CertifyPolynomialSOS((1+x^2+y^2)*Motzkin) error: %v", err)
	}
	if !artinCert.Certified || artinCert.MaxCoeffDefect > 1e-6 {
		t.Fatalf("expected (1 + x^2 + y^2)*Motzkin(x,y) to be certified SOS! got %+v", artinCert)
	}

	// 5. Negative test on full Newton polytope: Robinson (1969) polynomial
	// R(x,y) = x^6 + y^6 - x^4*y^2 - x^2*y^4 - x^4 - y^4 - x^2 - y^2 + 3*x^2*y^2 + 1 >= 0 everywhere, NOT SOS!
	robinson, err := CertifyPolynomialSOS(SOSPolynomialRequest{
		NumVars: 2,
		Terms: []PolynomialTerm{
			{ExponX: 6, ExponY: 0, Coeff: 1.0},
			{ExponX: 0, ExponY: 6, Coeff: 1.0},
			{ExponX: 4, ExponY: 2, Coeff: -1.0},
			{ExponX: 2, ExponY: 4, Coeff: -1.0},
			{ExponX: 4, ExponY: 0, Coeff: -1.0},
			{ExponX: 0, ExponY: 4, Coeff: -1.0},
			{ExponX: 2, ExponY: 0, Coeff: -1.0},
			{ExponX: 0, ExponY: 2, Coeff: -1.0},
			{ExponX: 2, ExponY: 2, Coeff: 3.0},
			{ExponX: 0, ExponY: 0, Coeff: 1.0},
		},
	})
	if err != nil {
		t.Fatalf("CertifyPolynomialSOS(Robinson) error: %v", err)
	}
	if robinson.Certified {
		t.Fatalf("Robinson polynomial must NOT be certified as SOS! got %+v", robinson)
	}
}

func BenchmarkSolveSDPPrimalDualNT(b *testing.B) {
	req := BuildPetersenMaxCutBenchmark()
	n := req.NumVertices
	C := makeZeroMat(n)
	for _, e := range req.Edges {
		w4 := 0.25 * e.W
		C[e.U][e.U] -= w4
		C[e.V][e.V] -= w4
		C[e.U][e.V] += w4
		C[e.V][e.U] += w4
	}
	cons := make([]Constraint, n)
	for i := 0; i < n; i++ {
		Ai := makeZeroMat(n)
		Ai[i][i] = 1.0
		cons[i] = Constraint{A: Ai, B: 1.0}
	}
	prob := SDPProblem{Dimension: n, C: C, Constraints: cons, Direction: "NT", Tolerance: 1e-9}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveSDPPrimalDual(prob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRepairCorrelationMatrixSDP(b *testing.B) {
	G := [][]float64{
		{1.00, 0.92, 0.88, -0.75, 0.60},
		{0.92, 1.00, -0.45, -0.80, 0.55},
		{0.88, -0.45, 1.00, 0.70, -0.65},
		{-0.75, -0.80, 0.70, 1.00, 0.85},
		{0.60, 0.55, -0.65, 0.85, 1.00},
	}
	req := CorrelationRepairRequest{Matrix: G, Direction: "NT", Tolerance: 1e-9}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := RepairCorrelationMatrixSDP(req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCertifyPolynomialSOSBivariate(b *testing.B) {
	req := SOSPolynomialRequest{
		NumVars: 2,
		Terms: []PolynomialTerm{
			{ExponX: 4, ExponY: 0, Coeff: 1.0},
			{ExponX: 2, ExponY: 2, Coeff: 1.0},
			{ExponX: 2, ExponY: 1, Coeff: -2.0},
			{ExponX: 2, ExponY: 0, Coeff: 0.5},
			{ExponX: 1, ExponY: 1, Coeff: -3.0},
			{ExponX: 0, ExponY: 2, Coeff: 1.5},
			{ExponX: 0, ExponY: 0, Coeff: 1.0},
		},
		Direction: "NT",
		Tolerance: 1e-9,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CertifyPolynomialSOS(req); err != nil {
			b.Fatal(err)
		}
	}
}
