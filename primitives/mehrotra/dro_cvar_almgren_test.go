package mehrotra

import (
	"math"
	"testing"
)

func TestCorrelatedMarkowitzDenseQPAndIndefiniteRejection(t *testing.T) {
	req := BuildCorrelatedMarkowitzBenchmark()
	res, err := SolveCorrelatedMarkowitzQP(req)
	if err != nil {
		t.Fatalf("SolveCorrelatedMarkowitzQP failed: %v", err)
	}
	cert := res.SolverCertificate
	if !cert.PrimalFeasibilityVerified || !cert.DualFeasibilityVerified ||
		!cert.ComplementarySlacknessVerified || !cert.StrongDualityZeroGapVerified {
		t.Fatalf("KKT / Strong Duality certificate failed: %+v", cert)
	}

	var sumW float64
	for _, w := range res.Weights {
		if w < -1e-10 || w > 0.70+1e-8 {
			t.Fatalf("weight %v violates [0, 0.70] bounds", w)
		}
		sumW += w
	}
	if math.Abs(sumW-1.0) > 1e-9 {
		t.Fatalf("simplex sum = %.12f, want 1.0", sumW)
	}
	// Negatively correlated hedge Asset 3 must receive substantial positive allocation.
	if res.Weights[2] < 0.25 {
		t.Fatalf("expected negatively correlated hedge asset weight > 0.25, got %.6f", res.Weights[2])
	}

	// Verify indefinite QDense is rejected with ErrInvalidProgram.
	_, err = Solve(SolveRequest{
		C:      []float64{-1, -1},
		QDense: [][]float64{{1, 2}, {2, 1}}, // eigenvalues 3 and -1
		AEq:    [][]float64{{1, 1}},
		BEq:    []float64{1},
	})
	if err == nil {
		t.Fatalf("expected indefinite QDense to be rejected")
	}
}

func TestWassersteinDROCVaRMonotonicityAndEqualWeightAsymptotic(t *testing.T) {
	// 3 assets across 12 stress + normal scenarios:
	// Asset 0: high mean, severe crash in tail scenario 0 (-35%)
	// Asset 1: moderate mean, crash in scenario 1 (-22%)
	// Asset 2: defensive bond-like asset, mild fluctuations
	scenarios := [][]float64{
		{-0.35, -0.05, +0.02},
		{-0.04, -0.22, +0.01},
		{-0.12, -0.10, -0.02},
		{+0.08, +0.05, +0.01},
		{+0.09, +0.06, +0.015},
		{+0.07, +0.04, +0.012},
		{+0.06, +0.05, +0.008},
		{+0.10, +0.07, +0.010},
		{+0.05, +0.03, +0.009},
		{+0.04, +0.04, +0.011},
		{-0.02, +0.01, +0.005},
		{+0.11, +0.06, +0.014},
	}

	epsGrid := []float64{0.0, 0.005, 0.02, 0.10, 1.0}
	prevWorstCVaR := -1e9
	var resLarge WassersteinDROCVaRResult

	for _, eps := range epsGrid {
		res, err := OptimizeWassersteinDROCVaR(WassersteinDROCVaRRequest{
			ScenarioReturns: scenarios,
			Alpha:           0.85,
			WassersteinEps:  eps,
			ReturnTradeoff:  0.15,
			GroundNorm:      "l1",
			Tolerance:       1e-10,
		})
		if err != nil {
			t.Fatalf("OptimizeWassersteinDROCVaR(eps=%v) failed: %v", eps, err)
		}
		if !res.SolverCertificate.PrimalFeasibilityVerified ||
			!res.SolverCertificate.DualFeasibilityVerified ||
			!res.SolverCertificate.StrongDualityZeroGapVerified {
			t.Fatalf("eps=%v KKT certificate failed: %+v", eps, res.SolverCertificate)
		}
		if res.WorstCaseDROCVaR+1e-9 < prevWorstCVaR {
			t.Fatalf("worst-case DRO-CVaR not monotone in eps: eps=%v got %.8f < prev %.8f",
				eps, res.WorstCaseDROCVaR, prevWorstCVaR)
		}
		prevWorstCVaR = res.WorstCaseDROCVaR
		resLarge = res
	}

	// Pflug-Pichler-Wozabal asymptotic property: under l1 ground norm (dual l_inf),
	// large Wasserstein radius drives weights toward 1/d = 1/3 equal-weighting!
	for j, w := range resLarge.Weights {
		if math.Abs(w-1.0/3.0) > 1e-4 {
			t.Fatalf("expected asymptotic 1/3 equal weight at eps=1.0, got w[%d]=%.6f", j, w)
		}
	}
}

func TestAlmgrenChrissHyperbolicParityAndParticipationCap(t *testing.T) {
	// 1. Unconstrained liquidation: dense QP must match Almgren-Chriss (2000) exact hyperbolic formula!
	req := AlmgrenChrissRequest{
		ParentShares:    100_000,
		Horizon:         1.0,
		NumIntervals:    10,
		Volatility:      0.30,
		TemporaryImpact: 2.5e-6,
		PermanentImpact: 5.0e-7,
		FixedSpreadCost: 0.01,
		RiskAversion:    1.0e-5,
		Tolerance:       1e-11,
	}
	res, err := SolveAlmgrenChrissExecution(req)
	if err != nil {
		t.Fatalf("SolveAlmgrenChrissExecution failed: %v", err)
	}
	if !res.SolverCertificate.StrongDualityZeroGapVerified {
		t.Fatalf("expected certified zero duality gap, got %+v", res.SolverCertificate)
	}
	if res.MaxClosedFormDeviation > 1e-2 { // < 0.01 shares out of 100,000 (< 1e-7 relative)
		t.Fatalf("max closed-form hyperbolic deviation too large: %.8f shares", res.MaxClosedFormDeviation)
	}
	// Front-loaded liquidation under risk aversion > 0: first trade strictly larger than last trade,
	// and optimal utility strictly beats uniform TWAP.
	if res.TradeSchedule[0] <= res.TradeSchedule[len(res.TradeSchedule)-1] {
		t.Fatalf("expected front-loaded schedule under risk aversion, got n_1=%.2f <= n_N=%.2f",
			res.TradeSchedule[0], res.TradeSchedule[len(res.TradeSchedule)-1])
	}
	if res.MeanVarianceUtilityCost >= res.TWAPUtilityCost {
		t.Fatalf("expected optimal AC utility cost %.4f < TWAP utility cost %.4f",
			res.MeanVarianceUtilityCost, res.TWAPUtilityCost)
	}

	// 2. Participation-capped liquidation: cap each slice at 10,500 shares (whereas unconstrained n_1 > 11,000).
	caps := make([]float64, 10)
	for i := range caps {
		caps[i] = 10_500
	}
	reqCapped := req
	reqCapped.MaxSliceShares = caps
	resCapped, err := SolveAlmgrenChrissExecution(reqCapped)
	if err != nil {
		t.Fatalf("capped SolveAlmgrenChrissExecution failed: %v", err)
	}
	for k, nk := range resCapped.TradeSchedule {
		if nk > 10_500+1e-4 {
			t.Fatalf("slice %d exceeded cap: %.6f > 10500", k, nk)
		}
	}
	if math.Abs(resCapped.TradeSchedule[0]-10_500) > 1e-2 {
		t.Fatalf("expected binding cap 10500 on slice 0, got %.4f", resCapped.TradeSchedule[0])
	}
}

func BenchmarkWassersteinDROCVaR50Scenarios(b *testing.B) {
	scenarios := make([][]float64, 50)
	for s := 0; s < 50; s++ {
		row := make([]float64, 5)
		for j := 0; j < 5; j++ {
			row[j] = 0.01*float64((s*7+j*13)%11-5) - 0.002*float64(j)
		}
		scenarios[s] = row
	}
	req := WassersteinDROCVaRRequest{
		ScenarioReturns: scenarios,
		Alpha:           0.95,
		WassersteinEps:  0.01,
		ReturnTradeoff:  0.10,
		GroundNorm:      "l1",
		Tolerance:       1e-9,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := OptimizeWassersteinDROCVaR(req); err != nil {
			b.Fatal(err)
		}
	}
}
