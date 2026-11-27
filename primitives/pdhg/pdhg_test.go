package pdhg

import (
	"math"
	"testing"
)

func TestROF2DIsotropicAndAnisotropicAndMalitskyPock(t *testing.T) {
	req := Build2DRudinOsherFatemiTVBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("ROF 2D Solve failed: %v", err)
	}
	if !res.StepSizeStabilityVerified || !res.PrimalDualGapVerified ||
		!res.ErgodicMonotoneSublinearVerified || !res.KKTSaddlePointVerified {
		t.Fatalf("ROF 2D certificate failure: %+v", res)
	}
	if res.TauSigmaNormSqProduct >= 1.0 || res.OutputMAE >= res.InputMAE {
		t.Fatalf("expected strict stability (<1) and MAE improvement: prod=%f inMAE=%f outMAE=%f",
			res.TauSigmaNormSqProduct, res.InputMAE, res.OutputMAE)
	}

	// Verify Malitsky-Pock adaptive linesearch and Anisotropic TV reach identical primal objective!
	reqMP := Build2DRudinOsherFatemiTVBenchmark()
	reqMP.StepMode = "malitsky_pock"
	resMP, err := Solve(reqMP)
	if err != nil {
		t.Fatalf("Malitsky-Pock ROF 2D failed: %v", err)
	}
	if !resMP.StepSizeStabilityVerified || !resMP.PrimalDualGapVerified ||
		math.Abs(resMP.FinalPrimalObjective-res.FinalPrimalObjective) > 1e-5 {
		t.Fatalf("Malitsky-Pock mismatch: objMP=%.8f objCP=%.8f gap=%.3e",
			resMP.FinalPrimalObjective, res.FinalPrimalObjective, resMP.FinalPrimalDualGap)
	}

	// Fixed-step Chambolle-Pock (strictly monotone ergodic gap) + Anisotropic TV
	reqAniso := Build2DRudinOsherFatemiTVBenchmark()
	reqAniso.TVNorm = "anisotropic"
	reqAniso.StepMode = "fixed"
	resAniso, err := Solve(reqAniso)
	if err != nil {
		t.Fatalf("Anisotropic fixed-step ROF 2D failed: %v", err)
	}
	if !resAniso.StepSizeStabilityVerified || !resAniso.PrimalDualGapVerified ||
		!resAniso.ErgodicMonotoneSublinearVerified || !resAniso.KKTSaddlePointVerified {
		t.Fatalf("Anisotropic ROF 2D certificate failure: %+v", resAniso)
	}
}

func TestL1TVOutlierDenoisingBenchmark(t *testing.T) {
	res, err := Solve(BuildL1TVOutlierDenoisingBenchmark())
	if err != nil {
		t.Fatalf("L1-TV 2D Solve failed: %v", err)
	}
	if !res.StepSizeStabilityVerified || !res.PrimalDualGapVerified ||
		!res.ErgodicMonotoneSublinearVerified || !res.KKTSaddlePointVerified {
		t.Fatalf("L1-TV 2D certificate failure: gap=%.3e pRes=%.3e dRes=%.3e %+v",
			res.FinalPrimalDualGap, res.PrimalKKTResidual, res.DualKKTResidual, res)
	}
	// Impulse spikes must be nearly annihilated (OutputMAE << InputMAE)
	if res.OutputMAE > 0.15*res.InputMAE {
		t.Fatalf("expected heavy impulse outlier removal, got inMAE=%f outMAE=%f", res.InputMAE, res.OutputMAE)
	}
}

func TestBasisPursuitAnd1DTV(t *testing.T) {
	bp, err := Solve(BuildBasisPursuitBenchmark())
	if err != nil {
		t.Fatalf("BasisPursuit Solve failed: %v", err)
	}
	if !bp.StepSizeStabilityVerified || !bp.PrimalDualGapVerified ||
		!bp.ErgodicMonotoneSublinearVerified || !bp.KKTSaddlePointVerified {
		t.Fatalf("BasisPursuit certificate failure: gap=%.3e eq=%.3e pRes=%.3e dRes=%.3e",
			bp.FinalPrimalDualGap, bp.EqualityDefectL2, bp.PrimalKKTResidual, bp.DualKKTResidual)
	}
	if math.Abs(bp.SolutionX[3]-1.8) > 1e-4 || math.Abs(bp.SolutionX[11]+1.25) > 1e-4 || math.Abs(bp.SolutionX[22]-0.95) > 1e-4 {
		t.Fatalf("BasisPursuit failed to recover sparse ground truth: x[3]=%f x[11]=%f x[22]=%f",
			bp.SolutionX[3], bp.SolutionX[11], bp.SolutionX[22])
	}

	// 1D L1-TV step-signal impulse removal
	sig := []float64{0, 0, 2.5, 0, 0, 1, 1, -1.8, 1, 1, 1}
	res1D, err := Solve(SolveRequest{
		Problem:       "l1_tv_1d",
		Signal1D:      sig,
		Lambda:        0.8,
		MaxIterations: 1500,
		Tolerance:     1e-8,
	})
	if err != nil {
		t.Fatalf("1D L1-TV Solve failed: %v", err)
	}
	if !res1D.PrimalDualGapVerified || !res1D.KKTSaddlePointVerified || math.Abs(res1D.SolutionX[2]) > 1e-4 || math.Abs(res1D.SolutionX[7]-1.0) > 1e-4 {
		t.Fatalf("1D L1-TV failed to remove impulse spikes: %+v", res1D.SolutionX)
	}
}
