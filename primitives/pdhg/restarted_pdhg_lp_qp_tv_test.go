package pdhg

import (
	"math"
	"testing"
)

func buildSparseSupplyAllocationLP() LPProblem {
	// Sparse ill-conditioned resource allocation LP:
	//   min c^T x   s.t.   RowLower <= A x <= RowUpper,   0 <= x <= VarUpper
	// Row scales span [1e-2, 1e3] to exercise Ruiz + Pock-Chambolle equilibration.
	const numFacilities = 6
	const numCustomers = 6
	n := numFacilities * numCustomers // 36 routing variables
	m := numFacilities + numCustomers // 6 capacity upper bounds + 6 exact demand equalities

	denseA := make([][]float64, m)
	for r := 0; r < m; r++ {
		denseA[r] = make([]float64, n)
	}
	rowLo := make([]float64, m)
	rowHi := make([]float64, m)

	supplyCaps := []float64{18.0, 22.0, 15.0, 25.0, 20.0, 16.0}
	demands := []float64{14.0, 19.0, 12.0, 17.0, 15.0, 13.0}
	rowScales := []float64{1000.0, 0.05, 250.0, 0.02, 80.0, 500.0, 0.01, 400.0, 0.1, 120.0, 0.04, 600.0}

	// Facility supply constraints: sum_j x_{f,j} <= supplyCaps[f]
	for f := 0; f < numFacilities; f++ {
		s := rowScales[f]
		for j := 0; j < numCustomers; j++ {
			denseA[f][f*numCustomers+j] = s
		}
		rowLo[f] = math.Inf(-1)
		rowHi[f] = s * supplyCaps[f]
	}
	// Customer demand equality constraints: sum_f x_{f,j} == demands[j]
	for j := 0; j < numCustomers; j++ {
		r := numFacilities + j
		s := rowScales[r]
		for f := 0; f < numFacilities; f++ {
			denseA[r][f*numCustomers+j] = s
		}
		rowLo[r] = s * demands[j]
		rowHi[r] = s * demands[j]
	}

	c := make([]float64, n)
	varLo := make([]float64, n)
	varHi := make([]float64, n)
	for f := 0; f < numFacilities; f++ {
		for j := 0; j < numCustomers; j++ {
			idx := f*numCustomers + j
			dist := math.Abs(float64(f-j)) + 1.0
			c[idx] = 1.8*dist + 0.65*math.Cos(float64(f*7+j*11+1)*0.83) + 1.0
			varLo[idx] = 0.0
			varHi[idx] = 10.0
		}
	}

	return LPProblem{
		A:        DenseToCSR(denseA),
		C:        c,
		RowLower: rowLo,
		RowUpper: rowHi,
		VarLower: varLo,
		VarUpper: varHi,
	}
}

func TestSolveLPRestartedPDHGLinearConvergenceVsUnrestarted(t *testing.T) {
	// 1. Equal-iteration head-to-head comparison (budget = 1500 iterations, tiny tolerance so neither stops early)
	lpRestarted := buildSparseSupplyAllocationLP()
	lpRestarted.Config = RestartedPDHGConfig{
		MaxIterations:    1500,
		Tolerance:        1e-15,
		DisableRestarts:  false,
		AveragingMode:    "ergodic",
		RestartCheckFreq: 20,
	}
	resRest, err := SolveLPRestartedPDHG(lpRestarted)
	if err != nil {
		t.Fatalf("SolveLPRestartedPDHG(restarted) error: %v", err)
	}

	lpUnrestarted := buildSparseSupplyAllocationLP()
	lpUnrestarted.Config = RestartedPDHGConfig{
		MaxIterations:    1500,
		Tolerance:        1e-15,
		DisableRestarts:  true,
		AveragingMode:    "ergodic",
		RestartCheckFreq: 20,
	}
	resUnrest, err := SolveLPRestartedPDHG(lpUnrestarted)
	if err != nil {
		t.Fatalf("SolveLPRestartedPDHG(unrestarted) error: %v", err)
	}

	t.Logf("1500 iters: rest KKT=%e (restarts=%d, omega=%g, pRes=%e, dRes=%e, gap=%e) vs unrest KKT=%e\nhist=%v",
		resRest.KKTResidual, resRest.Restarts, resRest.FinalPrimalWeight,
		resRest.RelativePrimalResidual, resRest.RelativeDualResidual, resRest.RelativeDualityGap,
		resUnrest.KKTResidual, resRest.KKTHistory)
	if resRest.Restarts == 0 {
		t.Fatalf("expected adaptive restarts to trigger, got 0 restarts")
	}
	if resRest.KKTResidual*25.0 > resUnrest.KKTResidual {
		t.Fatalf("expected rPDHG >= 25x tighter KKT residual than un-restarted PDHG at 1500 iters: rPDHG=%e vs un-restarted=%e",
			resRest.KKTResidual, resUnrest.KKTResidual)
	}

	// 2. Full convergence check for both "ergodic" and "halpern" averaging modes
	lpErg := buildSparseSupplyAllocationLP()
	lpErg.Config = RestartedPDHGConfig{MaxIterations: 3000, Tolerance: 1e-8, AveragingMode: "ergodic"}
	convErg, err := SolveLPRestartedPDHG(lpErg)
	if err != nil {
		t.Fatalf("SolveLPRestartedPDHG(ergodic) error: %v", err)
	}
	if !convErg.Converged || convErg.KKTResidual > 1e-8 {
		t.Fatalf("expected ergodic rPDHG KKT <= 1e-8, got %+v", convErg)
	}

	lpHalp := buildSparseSupplyAllocationLP()
	lpHalp.Config = RestartedPDHGConfig{MaxIterations: 3000, Tolerance: 1e-8, AveragingMode: "halpern"}
	convHalp, err := SolveLPRestartedPDHG(lpHalp)
	if err != nil {
		t.Fatalf("SolveLPRestartedPDHG(halpern) error: %v", err)
	}
	if !convHalp.Converged || convHalp.KKTResidual > 1e-8 {
		t.Fatalf("expected halpern rPDHG KKT <= 1e-8, got %+v", convHalp)
	}
	if math.Abs(convErg.PrimalObjective-convHalp.PrimalObjective) > 1e-6*(1.0+math.Abs(convErg.PrimalObjective)) {
		t.Fatalf("ergodic vs halpern LP objective mismatch: %.9f vs %.9f", convErg.PrimalObjective, convHalp.PrimalObjective)
	}
}

func TestSolveBoxQPRestartedPDHGPureBoxAndMarkowitzPortfolio(t *testing.T) {
	// 1. Coupled 1D Poisson obstacle variational-inequality Box-Constrained QP (m == 0, cond(Q) ~ 200)
	const n = 32
	denseQ := make([][]float64, n)
	c := make([]float64, n)
	lo := make([]float64, n)
	hi := make([]float64, n)
	scales := make([]float64, n)
	for i := 0; i < n; i++ {
		scales[i] = 1.0 + 50.0*float64(i)/float64(n-1)
	}
	for i := 0; i < n; i++ {
		denseQ[i] = make([]float64, n)
		denseQ[i][i] = 2.02 * scales[i]
		if i > 0 {
			off := -1.0 * math.Sqrt(scales[i]*scales[i-1])
			denseQ[i][i-1] = off
			denseQ[i-1][i] = off
		}
		c[i] = math.Sin(float64(i+1)*0.45) * math.Sqrt(scales[i])
		lo[i] = -0.35
		hi[i] = 0.45
	}
	qCSR := DenseToCSR(denseQ)

	qpRest, err := SolveBoxQPRestartedPDHG(BoxQPProblem{
		Q: qCSR, C: c, VarLower: lo, VarUpper: hi,
		Config: RestartedPDHGConfig{MaxIterations: 300, Tolerance: 1e-15, DisableRestarts: false},
	})
	if err != nil {
		t.Fatalf("SolveBoxQPRestartedPDHG(restarted) error: %v", err)
	}
	qpUnrest, err := SolveBoxQPRestartedPDHG(BoxQPProblem{
		Q: qCSR, C: c, VarLower: lo, VarUpper: hi,
		Config: RestartedPDHGConfig{MaxIterations: 300, Tolerance: 1e-15, DisableRestarts: true},
	})
	if err != nil {
		t.Fatalf("SolveBoxQPRestartedPDHG(unrestarted) error: %v", err)
	}
	if qpRest.KKTResidual > 1e-8 || qpRest.KKTResidual*50.0 > qpUnrest.KKTResidual {
		t.Fatalf("expected BoxQP rPDHG KKT < 1e-8 and >= 50x tighter than un-restarted: rest=%e unrest=%e",
			qpRest.KKTResidual, qpUnrest.KKTResidual)
	}

	// 2. Markowitz Long-Only Box-Bounded Portfolio QP with linear budget constraint 1^T x == 1
	const assets = 8
	cov := make([][]float64, assets)
	muNeg := make([]float64, assets)
	ones := make([][]float64, 1)
	ones[0] = make([]float64, assets)
	vLo := make([]float64, assets)
	vHi := make([]float64, assets)
	for i := 0; i < assets; i++ {
		cov[i] = make([]float64, assets)
		ones[0][i] = 1.0
		vLo[i] = 0.0
		vHi[i] = 0.30
		muNeg[i] = -0.04 - 0.015*float64(i)
		for j := 0; j < assets; j++ {
			cov[i][j] = 0.08 * math.Exp(-0.4*math.Abs(float64(i-j)))
			if i == j {
				cov[i][j] += 0.05 * float64(i+1)
			}
		}
	}

	markowitz, err := SolveBoxQPRestartedPDHG(BoxQPProblem{
		DenseQ:   cov,
		C:        muNeg,
		VarLower: vLo,
		VarUpper: vHi,
		DenseA:   ones,
		B:        []float64{1.0},
		Config:   RestartedPDHGConfig{MaxIterations: 2500, Tolerance: 1e-8},
	})
	if err != nil {
		t.Fatalf("Markowitz QP SolveBoxQPRestartedPDHG error: %v", err)
	}
	if !markowitz.Converged || markowitz.KKTResidual > 1e-8 {
		t.Fatalf("Markowitz QP failed to converge to KKT <= 1e-8: %+v", markowitz)
	}
	sumW := 0.0
	for _, wi := range markowitz.X {
		sumW += wi
		if wi < -1e-9 || wi > 0.30+1e-9 {
			t.Fatalf("portfolio weight %f violates [0, 0.30]", wi)
		}
	}
	if math.Abs(sumW-1.0) > 1e-8 {
		t.Fatalf("portfolio weights sum to %.10f, want 1.0", sumW)
	}
}

func TestDenoise2DTVPDHGDualProjectionAndROFConsistency(t *testing.T) {
	bench := Build2DRudinOsherFatemiTVBenchmark()
	tvRes, err := Denoise2DTVPDHG(TV2DDenoiseConfig{
		NoisyImage:    bench.Image2D,
		CleanImage:    bench.CleanImage2D,
		Lambda:        bench.Lambda,
		MaxIterations: 1200,
		Tolerance:     1e-9,
	})
	if err != nil {
		t.Fatalf("Denoise2DTVPDHG error: %v", err)
	}
	if !tvRes.Converged || tvRes.RelativeDualityGap > 1e-8 {
		t.Fatalf("expected Denoise2DTVPDHG relative gap <= 1e-8, got %+v", tvRes)
	}
	if tvRes.MaxDualBallNorm > bench.Lambda+1e-12 {
		t.Fatalf("dual ball norm %f exceeds Lambda=%f", tvRes.MaxDualBallNorm, bench.Lambda)
	}
	if tvRes.FinalTV >= tvRes.InitialTV || tvRes.OutputPSNR <= tvRes.InputPSNR+1.8 {
		t.Fatalf("expected strong TV reduction and PSNR gain: TV %f->%f, PSNR %.2f->%.2f dB",
			tvRes.InitialTV, tvRes.FinalTV, tvRes.InputPSNR, tvRes.OutputPSNR)
	}

	// Cross-verify against v0.1 Solve("rof_tv_2d")
	refRes, err := Solve(bench)
	if err != nil {
		t.Fatalf("reference Solve error: %v", err)
	}
	if math.Abs(tvRes.PrimalObjective-refRes.FinalPrimalObjective) > 1e-6 {
		t.Fatalf("ROF objective mismatch: Denoise2DTVPDHG=%.8f vs Solve=%.8f",
			tvRes.PrimalObjective, refRes.FinalPrimalObjective)
	}
}

func BenchmarkSolveLPRestartedPDHG(b *testing.B) {
	lp := buildSparseSupplyAllocationLP()
	lp.Config = RestartedPDHGConfig{MaxIterations: 2000, Tolerance: 1e-8}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveLPRestartedPDHG(lp); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSolveBoxQPRestartedPDHG(b *testing.B) {
	const n = 32
	diag := make([]float64, n)
	c := make([]float64, n)
	lo := make([]float64, n)
	hi := make([]float64, n)
	ones := make([][]float64, 1)
	ones[0] = make([]float64, n)
	for i := 0; i < n; i++ {
		diag[i] = 1.0 + 0.5*float64(i)
		c[i] = -0.2 * float64((i%5)+1)
		lo[i] = 0.0
		hi[i] = 0.15
		ones[0][i] = 1.0
	}
	prob := BoxQPProblem{
		DiagQ: diag, C: c, VarLower: lo, VarUpper: hi,
		A: DenseToCSR(ones), B: []float64{1.0},
		Config: RestartedPDHGConfig{MaxIterations: 1500, Tolerance: 1e-8},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveBoxQPRestartedPDHG(prob); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDenoise2DTVPDHG(b *testing.B) {
	bench := Build2DRudinOsherFatemiTVBenchmark()
	cfg := TV2DDenoiseConfig{
		NoisyImage:    bench.Image2D,
		Lambda:        bench.Lambda,
		MaxIterations: 400,
		Tolerance:     1e-8,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Denoise2DTVPDHG(cfg); err != nil {
			b.Fatal(err)
		}
	}
}
