package edmondsbranching

import (
	"math"
	"testing"
)

func TestCertifyEdmondsBranchingPresets(t *testing.T) {
	okSpec := PresetEdmondsBranchingSpec("certified_edmonds_arborescence_cycle_contracted", "test-edb-ok")
	okRep, err := CertifyEdmondsBranching(okSpec)
	if err != nil {
		t.Fatalf("CertifyEdmondsBranching optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_EDMONDS_ARBORESCENCE_OPTIMAL" || !okRep.GateEdmondsBranchingSafe {
		t.Fatalf("expected CERTIFIED_EDMONDS_ARBORESCENCE_OPTIMAL, got %+v", okRep)
	}
	if !okRep.ValidArborescenceVerified || !okRep.ExactOptimalityVerified || okRep.CycleContractionsCount < 1 || math.Abs(okRep.TotalArborescenceCostMS-16.0) > 1e-6 {
		t.Fatalf("unexpected Chu-Liu/Edmonds invariants (expected 16.0ms & >=1 contraction): %+v", okRep)
	}

	warnSpec := PresetEdmondsBranchingSpec("nested_cycle_contraction_near_cap_warn", "test-edb-warn")
	warnRep, err := CertifyEdmondsBranching(warnSpec)
	if err != nil {
		t.Fatalf("CertifyEdmondsBranching warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_DEEP_CYCLE_CONTRACTION_NEAR_COST_CAP" || !warnRep.GateEdmondsBranchingSafe || warnRep.CycleContractionsCount < 2 {
		t.Fatalf("expected WARN_DEEP_CYCLE_CONTRACTION_NEAR_COST_CAP with >=2 contractions, got %+v", warnRep)
	}

	brkSpec := PresetEdmondsBranchingSpec("disconnected_quorum_or_cost_breach", "test-edb-breach")
	brkRep, err := CertifyEdmondsBranching(brkSpec)
	if err != nil {
		t.Fatalf("CertifyEdmondsBranching breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_ARBORESCENCE_UNREACHABLE_OR_BUDGET_BREACH" || brkRep.GateEdmondsBranchingSafe {
		t.Fatalf("expected VIOLATED_ARBORESCENCE_UNREACHABLE_OR_BUDGET_BREACH, got %+v", brkRep)
	}
}
