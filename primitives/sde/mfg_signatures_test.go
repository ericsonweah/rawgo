package sde

import (
	"math"
	"testing"
)

func TestSolveMeanFieldGame1DMassConservationNashAndCrowdAversion(t *testing.T) {
	baseCfg := MeanFieldGame1DConfig{
		XMin:               -2.0,
		XMax:               2.0,
		Nx:                 64,
		HorizonT:           1.0,
		Nt:                 40,
		Sigma:              0.25,
		Kappa:              1.0,
		StateCostWeight:    1.5,
		TerminalCostWeight: 2.0,
		TargetX:            0.35,
		CrowdAversion:      0.05,
		PeriodicBC:         false,
		Damping:            0.5,
		Tolerance:          1e-7,
		MaxIterations:      250,
	}

	resLow, err := SolveMeanFieldGame1D(baseCfg)
	if err != nil {
		t.Fatalf("SolveMeanFieldGame1D low crowd aversion: %v", err)
	}
	if !resLow.Converged || resLow.FinalFixedPointResidualL1 > 1e-7 {
		t.Fatalf("expected low-aversion MFG convergence, got conv=%v res=%.3e",
			resLow.Converged, resLow.FinalFixedPointResidualL1)
	}
	if resLow.MassConservationMaxErr >= 1e-12 || resLow.MinDensity < 0 {
		t.Fatalf("expected mass err < 1e-12 and non-negative density, got massErr=%.3e minDens=%.3e",
			resLow.MassConservationMaxErr, resLow.MinDensity)
	}
	if !resLow.NashSingleAgentDeviationSuboptimalOK || resLow.MinPerturbedCostGap <= 0 {
		t.Fatalf("expected Nash best-response optimality, got ok=%v minGap=%.3e",
			resLow.NashSingleAgentDeviationSuboptimalOK, resLow.MinPerturbedCostGap)
	}

	// High crowd-aversion must strictly decongest peak crowd density relative to low crowd-aversion!
	highCfg := baseCfg
	highCfg.CrowdAversion = 2.50
	resHigh, err := SolveMeanFieldGame1D(highCfg)
	if err != nil {
		t.Fatalf("SolveMeanFieldGame1D high crowd aversion: %v", err)
	}
	if !resHigh.Converged || resHigh.MassConservationMaxErr >= 1e-12 || resHigh.MinDensity < 0 {
		t.Fatalf("high-aversion MFG failed invariants: conv=%v massErr=%.3e minDens=%.3e",
			resHigh.Converged, resHigh.MassConservationMaxErr, resHigh.MinDensity)
	}
	if !resHigh.NashSingleAgentDeviationSuboptimalOK || resHigh.MinPerturbedCostGap <= 0 {
		t.Fatalf("high-aversion MFG failed Nash optimality: ok=%v gap=%.3e",
			resHigh.NashSingleAgentDeviationSuboptimalOK, resHigh.MinPerturbedCostGap)
	}
	if resHigh.PeakTerminalCongestion >= resLow.PeakTerminalCongestion ||
		resHigh.PeakDensityAllTime >= resLow.PeakDensityAllTime {
		t.Fatalf("expected high crowd aversion to strictly reduce peak congestion: high(term=%.4f, all=%.4f) vs low(term=%.4f, all=%.4f)",
			resHigh.PeakTerminalCongestion, resHigh.PeakDensityAllTime,
			resLow.PeakTerminalCongestion, resLow.PeakDensityAllTime)
	}

	// Verify explicit unilateral single-agent deviation via EvaluateSingleAgentCostMFG1D
	deviantCtrl := make([][]float64, highCfg.Nt)
	for n := 0; n < highCfg.Nt; n++ {
		deviantCtrl[n] = make([]float64, highCfg.Nx)
		for i := 0; i < highCfg.Nx; i++ {
			deviantCtrl[n][i] = resHigh.OptimalControlGrid[n][i] + 0.30*math.Cos(float64(i)*0.2)
		}
	}
	devCost, err := EvaluateSingleAgentCostMFG1D(highCfg, resHigh, deviantCtrl)
	if err != nil {
		t.Fatalf("EvaluateSingleAgentCostMFG1D: %v", err)
	}
	if devCost <= resHigh.EquilibriumSingleAgentCost {
		t.Fatalf("expected unilateral deviation cost %.8f > Nash equilibrium cost %.8f",
			devCost, resHigh.EquilibriumSingleAgentCost)
	}

	// Also verify PeriodicBC mode preserves exact mass conservation and Nash equilibrium optimality
	perCfg := highCfg
	perCfg.PeriodicBC = true
	resPer, err := SolveMeanFieldGame1D(perCfg)
	if err != nil {
		t.Fatalf("SolveMeanFieldGame1D periodic: %v", err)
	}
	if !resPer.Converged || resPer.MassConservationMaxErr >= 1e-12 || resPer.MinDensity < 0 || !resPer.NashSingleAgentDeviationSuboptimalOK {
		t.Fatalf("periodic MFG failed invariants: %+v", resPer)
	}
}

func TestLyonsChenPathSignatureChenReparamReversalAndShuffle(t *testing.T) {
	// 1. Exact Levy area on a closed 2D rectangle [0, W] x [0, H] traversed counter-clockwise: signed area == W*H!
	rect := [][]float64{
		{0, 0}, {1.5, 0}, {1.5, 0.8}, {0, 0.8}, {0, 0},
	}
	sigRect, err := ComputePathSignature(rect, 3)
	if err != nil {
		t.Fatalf("ComputePathSignature rect: %v", err)
	}
	wantArea := 1.5 * 0.8
	if math.Abs(sigRect.LevyArea[0][1]-wantArea) > 1e-14 || math.Abs(sigRect.LevyArea[1][0]+wantArea) > 1e-14 {
		t.Fatalf("expected LevyArea[0][1]=+%.4f, [1][0]=-%.4f, got %+v", wantArea, wantArea, sigRect.LevyArea)
	}

	// 2. Build two 3D Brownian-like rough paths sharing junction X_end == Y_start and verify up to level M = 5!
	rng := NewBoxMullerPRNG(20261115)
	build3DPath := func(start []float64, steps int) [][]float64 {
		p := make([][]float64, steps+1)
		p[0] = append([]float64(nil), start...)
		for k := 1; k <= steps; k++ {
			prev := p[k-1]
			p[k] = []float64{
				prev[0] + 0.04 + 0.12*rng.NextNormal(),
				prev[1] - 0.02 + 0.15*rng.NextNormal(),
				prev[2] + 0.01 + 0.10*rng.NextNormal(),
			}
		}
		return p
	}

	pathA := build3DPath([]float64{0.2, -0.3, 0.5}, 12)
	pathB := build3DPath(pathA[len(pathA)-1], 10)
	const maxLevel = 5

	// Level-1 increment identity: S^{(1)}(X) == X_T - X_0
	sigA, err := ComputePathSignature(pathA, maxLevel)
	if err != nil {
		t.Fatalf("ComputePathSignature pathA: %v", err)
	}
	if sigA.Coord() != 1.0 {
		t.Fatalf("expected level-0 Coord() == 1.0, got %v", sigA.Coord())
	}
	for j := 0; j < 3; j++ {
		wantDisp := pathA[len(pathA)-1][j] - pathA[0][j]
		if math.Abs(sigA.Coord(j)-wantDisp) > 1e-14 {
			t.Fatalf("level-1 coord %d mismatch: got %.15f want %.15f", j, sigA.Coord(j), wantDisp)
		}
	}

	// Chen's Identity: ||S^{<=5}(X * Y) - S^{<=5}(X) (x)_{<=5} S^{<=5}(Y)||_inf < 1e-13
	chenErr, chenOK, err := VerifyChenIdentity(pathA, pathB, maxLevel)
	if err != nil || !chenOK || chenErr >= 1e-13 {
		t.Fatalf("VerifyChenIdentity failed: err=%v ok=%v maxErr=%.3e", err, chenOK, chenErr)
	}

	// Time-Reparameterization Invariance: < 1e-13
	repErr, repOK, err := VerifyTimeReparameterizationInvariance(pathA, maxLevel)
	if err != nil || !repOK || repErr >= 1e-13 {
		t.Fatalf("VerifyTimeReparameterizationInvariance failed: err=%v ok=%v maxErr=%.3e", err, repOK, repErr)
	}

	// Hambly-Lyons Tree-Like Reversal Cancellation: ||S^{<=5}(X * X_rev) - (1, 0, ..., 0)||_inf < 1e-13
	revErr, revOK, err := VerifyTreeLikeReversalCancellation(pathA, maxLevel)
	if err != nil || !revOK || revErr >= 1e-13 {
		t.Fatalf("VerifyTreeLikeReversalCancellation failed: err=%v ok=%v maxErr=%.3e", err, revOK, revErr)
	}

	// Ree's Shuffle Product Universal Nonlinearity:
	// First check combinatorial count |I |_| J| = (2+3 choose 2) = 10
	shuffles := ShuffleMultiIndices([]int{0, 2}, []int{1, 0, 2})
	if len(shuffles) != 10 {
		t.Fatalf("expected (5 choose 2) == 10 riffle shuffles, got %d", len(shuffles))
	}
	lhs, rhs, pairErr, err := VerifyShuffleIdentity(sigA, []int{0, 2}, []int{1, 0, 2})
	if err != nil || pairErr >= 1e-13 {
		t.Fatalf("VerifyShuffleIdentity([0,2], [1,0,2]) failed: lhs=%.15f rhs=%.15f absErr=%.3e err=%v",
			lhs, rhs, pairErr, err)
	}

	// Exhaustive sweep across ALL multi-index pairs |I| + |J| <= 5
	shufMaxErr, shufOK, err := VerifyShuffleProduct(pathA, maxLevel)
	if err != nil || !shufOK || shufMaxErr >= 1e-13 {
		t.Fatalf("VerifyShuffleProduct(level=5) failed: err=%v ok=%v maxErr=%.3e", err, shufOK, shufMaxErr)
	}
}

func BenchmarkMeanFieldGameAndPathSignature(b *testing.B) {
	cfg := MeanFieldGame1DConfig{
		XMin:               -2.0,
		XMax:               2.0,
		Nx:                 48,
		HorizonT:           1.0,
		Nt:                 24,
		Sigma:              0.25,
		Kappa:              1.0,
		StateCostWeight:    1.2,
		TerminalCostWeight: 1.5,
		TargetX:            0.3,
		CrowdAversion:      0.8,
		Damping:            0.5,
		Tolerance:          1e-6,
		MaxIterations:      80,
	}
	rng := NewBoxMullerPRNG(99)
	path := make([][]float64, 32)
	path[0] = []float64{0, 0, 0}
	for k := 1; k < len(path); k++ {
		path[k] = []float64{
			path[k-1][0] + 0.1*rng.NextNormal(),
			path[k-1][1] + 0.1*rng.NextNormal(),
			path[k-1][2] + 0.1*rng.NextNormal(),
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mfg, err := SolveMeanFieldGame1D(cfg)
		if err != nil || !mfg.Converged {
			b.Fatalf("SolveMeanFieldGame1D failed: err=%v conv=%v", err, mfg.Converged)
		}
		if _, err := ComputePathSignature(path, 4); err != nil {
			b.Fatal(err)
		}
	}
}
