package sqp

import (
	"errors"
	"math"
	"testing"
)

func assertExplicitKKTCertificates(t *testing.T, nlp NonlinearProgram, res NonlinearSQPResult) {
	t.Helper()
	if !res.KKTCertified || !res.HessianSPDVerified {
		t.Fatalf("%s: expected KKTCertified && HessianSPDVerified, got %+v", nlp.Name, res)
	}
	if res.MinPowellCurvatureRatio < 0.2-1e-12 {
		t.Fatalf("%s: Powell damped BFGS ratio %.12f violated >= 0.2", nlp.Name, res.MinPowellCurvatureRatio)
	}

	x := res.X
	g := nlp.Grad(x)
	var je, ji [][]float64
	var ce, ci []float64
	if nlp.Eq != nil {
		ce = nlp.Eq(x)
		je = nlp.JacEq(x)
	}
	if nlp.Ineq != nil {
		ci = nlp.Ineq(x)
		ji = nlp.JacIneq(x)
	}

	// 1. Explicit first-order KKT stationarity: ||grad f(x*) + J_eq^T lambda* + J_ineq^T mu*||_inf < 1e-8
	gradL := cloneVec(g)
	for r, lv := range res.EqMultipliers {
		for j := range gradL {
			gradL[j] += lv * je[r][j]
		}
	}
	for k, mv := range res.IneqMultipliers {
		for j := range gradL {
			gradL[j] += mv * ji[k][j]
		}
	}
	statInf := vecNormInf(gradL)
	if statInf >= 1e-8 {
		t.Fatalf("%s: KKT stationarity inf-norm = %g >= 1e-8", nlp.Name, statInf)
	}

	// 2. Primal feasibility < 1e-9
	maxPrimalViol := 0.0
	for _, v := range ce {
		if math.Abs(v) > maxPrimalViol {
			maxPrimalViol = math.Abs(v)
		}
	}
	for _, v := range ci {
		if v > maxPrimalViol {
			maxPrimalViol = v
		}
	}
	if maxPrimalViol >= 1e-9 {
		t.Fatalf("%s: primal feasibility violation = %g >= 1e-9", nlp.Name, maxPrimalViol)
	}

	// 3. Dual non-negativity mu* >= -1e-10 and 4. Complementary slackness |mu_i* c_ineq,i(x*)| < 1e-9
	for k, mv := range res.IneqMultipliers {
		if mv < -1e-10 {
			t.Fatalf("%s: dual multiplier mu[%d] = %g < -1e-10", nlp.Name, k, mv)
		}
		cs := math.Abs(mv * ci[k])
		if cs >= 1e-9 {
			t.Fatalf("%s: complementary slackness |mu[%d]*c[%d]| = %g >= 1e-9", nlp.Name, k, k, cs)
		}
	}
}

func TestFilterSQPHS71AndCurvedRosenbrockMaratos(t *testing.T) {
	// 1. Hock-Schittkowski #71
	hs71, x0HS71 := BuildHS71NonlinearProgram()
	res71, err := SolveNonlinearSQP(hs71, NonlinearSQPConfig{
		InitialX:        x0HS71,
		MaxIterations:   100,
		StationarityTol: 1e-9,
		FeasibilityTol:  1e-10,
		ComplementTol:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveNonlinearSQP(HS71) failed: %v (res=%+v)", err, res71)
	}
	assertExplicitKKTCertificates(t, hs71, res71)
	if math.Abs(res71.Objective-17.01401728915626) > 1e-7 {
		t.Fatalf("HS71 objective = %.10f, want ~17.0140172892", res71.Objective)
	}
	wantX := []float64{1.0, 4.74299964, 3.82114998, 1.37940829}
	for i, w := range wantX {
		if math.Abs(res71.X[i]-w) > 1e-6 {
			t.Fatalf("HS71 x[%d] = %.9f, want %.9f", i, res71.X[i], w)
		}
	}

	// 2. Curved Rosenbrock on x1^2 + x2^2 = 2 (Maratos curved manifold)
	rosen, x0Rosen := BuildCurvedRosenbrockNonlinearProgram()
	resRosen, err := SolveNonlinearSQP(rosen, NonlinearSQPConfig{
		InitialX:        x0Rosen,
		MaxIterations:   120,
		StationarityTol: 1e-9,
		FeasibilityTol:  1e-10,
		ComplementTol:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveNonlinearSQP(rosenbrock_circle_maratos) failed: %v (res=%+v)", err, resRosen)
	}
	assertExplicitKKTCertificates(t, rosen, resRosen)
	if resRosen.Objective > 1e-14 || math.Abs(resRosen.X[0]-1.0) > 1e-7 || math.Abs(resRosen.X[1]-1.0) > 1e-7 {
		t.Fatalf("expected global optimum (1, 1) with f*=0, got x=%v f=%g", resRosen.X, resRosen.Objective)
	}
	t.Logf("HS71: %d iters, f*=%.10f, stat=%g, feas=%g | Rosenbrock-Circle: %d iters (SOC=%d), stat=%g, feas=%g",
		res71.Iterations, res71.Objective, res71.StationarityInf, res71.PrimalFeasibilityInf,
		resRosen.Iterations, resRosen.SecondOrderCorrectionsAccepted, resRosen.StationarityInf, resRosen.PrimalFeasibilityInf)
}

func TestFilterSQPHS77AndHS100Benchmarks(t *testing.T) {
	// Hock-Schittkowski #77 (f* ~ 0.2415051288)
	hs77, x0_77 := BuildHS77NonlinearProgram()
	res77, err := SolveNonlinearSQP(hs77, NonlinearSQPConfig{
		InitialX:        x0_77,
		MaxIterations:   120,
		StationarityTol: 1e-9,
		FeasibilityTol:  1e-10,
		ComplementTol:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveNonlinearSQP(HS77) failed: %v (res=%+v)", err, res77)
	}
	assertExplicitKKTCertificates(t, hs77, res77)
	if math.Abs(res77.Objective-0.2415051288) > 1e-6 {
		t.Fatalf("HS77 objective = %.10f, want ~0.2415051288", res77.Objective)
	}

	// Hock-Schittkowski #100 (f* ~ 680.6300573744)
	hs100, x0_100 := BuildHS100NonlinearProgram()
	res100, err := SolveNonlinearSQP(hs100, NonlinearSQPConfig{
		InitialX:        x0_100,
		MaxIterations:   150,
		StationarityTol: 1e-9,
		FeasibilityTol:  1e-10,
		ComplementTol:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveNonlinearSQP(HS100) failed: %v (res=%+v)", err, res100)
	}
	assertExplicitKKTCertificates(t, hs100, res100)
	if math.Abs(res100.Objective-680.6300573744) > 1e-5 {
		t.Fatalf("HS100 objective = %.10f, want ~680.6300573744", res100.Objective)
	}
	t.Logf("HS77: %d iters, f*=%.10f | HS100: %d iters, f*=%.10f", res77.Iterations, res77.Objective, res100.Iterations, res100.Objective)
}

func TestFilterSQPHangingChainCatenaryWithFloorObstacle(t *testing.T) {
	// 6-link rigid hanging chain suspended between (0, 0) and (1.0, 0.0) of total length 2.0,
	// constrained above horizontal floor y >= -0.55 (so middle joints touch the floor!).
	catNLP, x0Cat := BuildHangingChainCatenaryNonlinearProgram(6, 1.0, 0.0, 2.0, -0.55)
	resCat, err := SolveNonlinearSQP(catNLP, NonlinearSQPConfig{
		InitialX:        x0Cat,
		MaxIterations:   150,
		StationarityTol: 1e-9,
		FeasibilityTol:  1e-10,
		ComplementTol:   1e-10,
	})
	if err != nil {
		t.Fatalf("SolveNonlinearSQP(catenary) failed: %v (res=%+v)", err, resCat)
	}
	assertExplicitKKTCertificates(t, catNLP, resCat)

	// Verify horizontal reflection symmetry of the 5 interior joints: x_k + x_{4-k} == 1.0 and y_k == y_{4-k}
	for k := 0; k < 2; k++ {
		mirror := 4 - k
		if math.Abs((resCat.X[2*k]+resCat.X[2*mirror])-1.0) > 1e-6 {
			t.Fatalf("catenary x symmetry violated: x[%d]=%.8f, x[%d]=%.8f", k, resCat.X[2*k], mirror, resCat.X[2*mirror])
		}
		if math.Abs(resCat.X[2*k+1]-resCat.X[2*mirror+1]) > 1e-6 {
			t.Fatalf("catenary y symmetry violated: y[%d]=%.8f, y[%d]=%.8f", k, resCat.X[2*k+1], mirror, resCat.X[2*mirror+1])
		}
	}
	// Lowest joint (k=2) must rest on the floor y = -0.55!
	if math.Abs(resCat.X[2*2+1]-(-0.55)) > 1e-8 {
		t.Fatalf("expected middle joint resting on floor y=-0.55, got %.9f", resCat.X[5])
	}
}

func TestFilterSQPL1ElasticFeasibilityRestorationFromSingularStart(t *testing.T) {
	// Start at x^(0) = (0, 0) on x0^2 + x1^2 - 2 = 0 where J_eq(0,0) = [0, 0],
	// so the linearized equality 0*d - 2 = 0 is locally inconsistent and MUST invoke l1-elastic restoration!
	nlp := NonlinearProgram{
		Name:      "singular_circle_restoration",
		Objective: func(x []float64) float64 { return (x[0]-1.0)*(x[0]-1.0) + (x[1]-1.0)*(x[1]-1.0) },
		Eq:        func(x []float64) []float64 { return []float64{x[0]*x[0] + x[1]*x[1] - 2.0} },
		Ineq:      func(x []float64) []float64 { return []float64{-x[0], -x[1]} },
	}
	res, err := SolveNonlinearSQP(nlp, NonlinearSQPConfig{
		InitialX:        []float64{0.0, 0.0},
		MaxIterations:   100,
		StationarityTol: 1e-8,
		FeasibilityTol:  1e-9,
		ComplementTol:   1e-9,
	})
	if err != nil {
		t.Fatalf("SolveNonlinearSQP restoration test failed: %v (res=%+v)", err, res)
	}
	if res.FeasibilityRestorations < 1 {
		t.Fatalf("expected >= 1 l1-elastic feasibility restoration at singular start (0,0), got 0")
	}
	if !res.KKTCertified || math.Abs(res.X[0]-1.0) > 1e-6 || math.Abs(res.X[1]-1.0) > 1e-6 {
		t.Fatalf("expected restored convergence to (1, 1), got %+v", res)
	}
}

func TestMaratosEffectClassicNocedalWright15_4(t *testing.T) {
	// Nocedal & Wright Example 15.4:
	//   min  2*(x0^2 + x1^2 - 1) - x0   s.t.   x0^2 + x1^2 - 1 = 0
	// At any point on the unit circle, a tangent QP step d satisfies x0^2 + x1^2 - 1 = ||d||^2 > 0,
	// so BOTH objective and constraint violation increase by O(||d||^2) unless SOC corrects onto the circle!
	nlp := NonlinearProgram{
		Name: "nocedal_wright_maratos_15_4",
		Objective: func(x []float64) float64 {
			return 2.0*(x[0]*x[0]+x[1]*x[1]-1.0) - x[0]
		},
		Grad: func(x []float64) []float64 {
			return []float64{4.0*x[0] - 1.0, 4.0 * x[1]}
		},
		Eq: func(x []float64) []float64 {
			return []float64{x[0]*x[0] + x[1]*x[1] - 1.0}
		},
		JacEq: func(x []float64) [][]float64 {
			return [][]float64{{2.0 * x[0], 2.0 * x[1]}}
		},
	}
	x0 := []float64{math.Cos(0.35), math.Sin(0.35)}
	socTrue := true
	resSOC, err := SolveNonlinearSQP(nlp, NonlinearSQPConfig{
		InitialX:        x0,
		EnableSOC:       &socTrue,
		StationarityTol: 1e-10,
		FeasibilityTol:  1e-11,
	})
	if err != nil {
		t.Fatalf("Maratos 15.4 with SOC failed: %v", err)
	}
	assertExplicitKKTCertificates(t, nlp, resSOC)
	if resSOC.SecondOrderCorrectionsAccepted == 0 {
		t.Fatalf("expected >= 1 accepted Second-Order Correction on Maratos 15.4, got 0")
	}
	if math.Abs(resSOC.X[0]-1.0) > 1e-8 || math.Abs(resSOC.X[1]) > 1e-8 || math.Abs(resSOC.Objective-(-1.0)) > 1e-9 {
		t.Fatalf("expected global optimum (1, 0) with f*=-1, got x=%v f=%g", resSOC.X, resSOC.Objective)
	}
}

func TestSolveNonlinearSQPValidationErrors(t *testing.T) {
	if _, err := SolveNonlinearSQP(NonlinearProgram{}, NonlinearSQPConfig{}); !errors.Is(err, ErrInvalidProblem) {
		t.Fatalf("expected ErrInvalidProblem, got %v", err)
	}
}

func BenchmarkFilterSQPHS71(b *testing.B) {
	hs71, x0 := BuildHS71NonlinearProgram()
	cfg := NonlinearSQPConfig{InitialX: x0, StationarityTol: 1e-8, FeasibilityTol: 1e-9}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveNonlinearSQP(hs71, cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFilterSQPHS100(b *testing.B) {
	hs100, x0 := BuildHS100NonlinearProgram()
	cfg := NonlinearSQPConfig{InitialX: x0, StationarityTol: 1e-8, FeasibilityTol: 1e-9}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveNonlinearSQP(hs100, cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFilterSQPRosenbrockMaratos(b *testing.B) {
	rosen, x0 := BuildCurvedRosenbrockNonlinearProgram()
	cfg := NonlinearSQPConfig{InitialX: x0, StationarityTol: 1e-8, FeasibilityTol: 1e-9}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveNonlinearSQP(rosen, cfg); err != nil {
			b.Fatal(err)
		}
	}
}
