package kuhnmunkres

import (
	"math"
	"testing"
)

func TestCertifyKuhnMunkresAssignmentPresetsAndRectangular(t *testing.T) {
	okSpec := PresetKuhnMunkresSpec("certified_kuhn_munkres_numa_bijection_optimal", "test-kmk-ok")
	okRep, err := CertifyKuhnMunkresAssignment(okSpec)
	if err != nil {
		t.Fatalf("CertifyKuhnMunkresAssignment optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_KUHN_MUNKRES_PRIMAL_DUAL_OPTIMAL" || !okRep.GateKuhnMunkresSafe {
		t.Fatalf("expected CERTIFIED_KUHN_MUNKRES_PRIMAL_DUAL_OPTIMAL, got %+v", okRep)
	}
	if !okRep.BijectionVerified || !okRep.StrongDualityVerified || math.Abs(okRep.TotalPrimalCostMS-38.5) > 1e-9 || okRep.PrimalDualGapAbs > 1e-10 {
		t.Fatalf("unexpected primal-dual gap or cost: %+v", okRep)
	}

	warnSpec := PresetKuhnMunkresSpec("near_degenerate_tight_ceiling_assignment_warn", "test-kmk-warn")
	warnRep, err := CertifyKuhnMunkresAssignment(warnSpec)
	if err != nil {
		t.Fatalf("CertifyKuhnMunkresAssignment warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_NEAR_DEGENERATE_ASSIGNMENT_OR_COST_TIGHT" || !warnRep.GateKuhnMunkresSafe || warnRep.AlternateTightEdgesCount < 2 {
		t.Fatalf("expected WARN_NEAR_DEGENERATE_ASSIGNMENT_OR_COST_TIGHT with alternate tight edges, got %+v", warnRep)
	}

	brkSpec := PresetKuhnMunkresSpec("forbidden_affinity_or_ceiling_breach", "test-kmk-breach")
	brkRep, err := CertifyKuhnMunkresAssignment(brkSpec)
	if err != nil {
		t.Fatalf("CertifyKuhnMunkresAssignment breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_FORBIDDEN_SLOT_OR_COST_CEILING_BREACH" || brkRep.GateKuhnMunkresSafe || brkRep.ForbiddenPairsAssigned < 1 {
		t.Fatalf("expected VIOLATED_FORBIDDEN_SLOT_OR_COST_CEILING_BREACH, got %+v", brkRep)
	}

	// Rectangular 3x5 test verifying strong primal-dual equality when N < M
	rectRep, err := CertifyKuhnMunkresAssignment(KuhnMunkresSpec{
		AssignmentName: "rect-3x5",
		WorkloadLabels: []string{"w0", "w1", "w2"},
		SlotLabels:     []string{"s0", "s1", "s2", "s3", "s4"},
		CostMatrixMS: [][]float64{
			{12.0, 4.0, 9.0, 15.0, 11.0},
			{8.0, 10.0, 3.5, 14.0, 13.0},
			{11.0, 9.5, 12.0, 5.0, 16.0},
		},
		CostCeilingCap: 25.0,
	})
	if err != nil {
		t.Fatalf("rectangular Kuhn-Munkres failed: %v", err)
	}
	if !rectRep.StrongDualityVerified || math.Abs(rectRep.TotalPrimalCostMS-12.5) > 1e-9 || rectRep.PrimalDualGapAbs > 1e-10 {
		t.Fatalf("rectangular primal-dual mismatch: %+v", rectRep)
	}
}
