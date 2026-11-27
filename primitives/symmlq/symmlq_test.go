package symmlq

import (
	"math"
	"testing"
)

func TestScanSYMMLQPresetsAndZeroPivotBypass(t *testing.T) {
	okSpec := PresetSYMMLQSpec("certified_symmlq_indefinite_lanczos_converged", "test-slq-ok")
	okRep, err := ScanSYMMLQ(okSpec)
	if err != nil {
		t.Fatalf("ScanSYMMLQ optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SYMMLQ_ORTHOGONAL_LQ_CONVERGED" || !okRep.GateSYMMLQSafe {
		t.Fatalf("expected CERTIFIED_SYMMLQ_ORTHOGONAL_LQ_CONVERGED, got %+v", okRep)
	}
	if !okRep.IndefiniteSpectrumVerified || !okRep.MonotoneErrorNormVerified || !okRep.MonotoneSolutionNormOK || !okRep.ResidualConvergedVerified {
		t.Fatalf("unexpected SYMMLQ invariants: %+v", okRep)
	}

	warnSpec := PresetSYMMLQSpec("near_zero_lanczos_pivot_high_kappa_warn", "test-slq-warn")
	warnRep, err := ScanSYMMLQ(warnSpec)
	if err != nil {
		t.Fatalf("ScanSYMMLQ warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_NEAR_ZERO_PIVOT_OR_HIGH_KAPPA" || !warnRep.GateSYMMLQSafe || warnRep.NearZeroPivotsBypassed < 1 {
		t.Fatalf("expected WARN_NEAR_ZERO_PIVOT_OR_HIGH_KAPPA with bypassed pivot, got %+v", warnRep)
	}

	brkSpec := PresetSYMMLQSpec("singular_indefinite_kernel_inconsistent_breach", "test-slq-breach")
	brkRep, err := ScanSYMMLQ(brkSpec)
	if err != nil {
		t.Fatalf("ScanSYMMLQ breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SINGULAR_KERNEL_OR_LQ_STAGNATION" || brkRep.GateSYMMLQSafe || brkRep.ZeroEigenCount < 1 {
		t.Fatalf("expected VIOLATED_SINGULAR_KERNEL_OR_LQ_STAGNATION, got %+v", brkRep)
	}

	// Exact 2x2 zero-diagonal pivot test A = [[0, 1], [1, 0]], b = [1, 0]^T where CG divides by zero at step 1
	zpRep, err := ScanSYMMLQ(SYMMLQSpec{
		ScannerName:       "zero-pivot-2x2",
		StateLabels:       []string{"x0", "x1"},
		OperatorA:         [][]float64{{0, 1}, {1, 0}},
		RightHandSideB:    []float64{1, 0},
		ResidualTolerance: 1e-12,
		MaxIterations:     4,
		MaxConditionCap:   10,
	})
	if err != nil {
		t.Fatalf("zero-pivot 2x2 SYMMLQ failed: %v", err)
	}
	if !zpRep.ResidualConvergedVerified || math.Abs(zpRep.Variables[0].SolvedLQCoord-0.0) > 1e-10 || math.Abs(zpRep.Variables[1].SolvedLQCoord-1.0) > 1e-10 {
		t.Fatalf("expected exact solution [0, 1] on zero-pivot system, got %+v", zpRep)
	}
}
