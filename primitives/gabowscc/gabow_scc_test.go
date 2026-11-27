package gabowscc

import "testing"

func TestCertifyGabowSCCPresets(t *testing.T) {
	okSpec := PresetGabowSCCSpec("certified_gabow_twostack_acyclic_dag", "test-gbw-ok")
	okRep, err := CertifyGabowSCC(okSpec)
	if err != nil {
		t.Fatalf("CertifyGabowSCC optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GABOW_PATH_STACK_CONDENSATION_SAFE" || !okRep.GateGabowSCCSafe {
		t.Fatalf("expected CERTIFIED_GABOW_PATH_STACK_CONDENSATION_SAFE, got %+v", okRep)
	}
	if !okRep.MutualReachabilityVerified || !okRep.CondensationTopoVerified || okRep.SCCsCount != 8 || okRep.BoundaryStackContractions != 0 {
		t.Fatalf("unexpected Gabow DAG invariants: %+v", okRep)
	}

	warnSpec := PresetGabowSCCSpec("merged_boundary_spine_coupled_scc_warn", "test-gbw-warn")
	warnRep, err := CertifyGabowSCC(warnSpec)
	if err != nil {
		t.Fatalf("CertifyGabowSCC warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BOUNDARY_STACK_CYCLE_OR_DEEP_STAGE" || !warnRep.GateGabowSCCSafe || warnRep.BoundaryStackContractions < 1 {
		t.Fatalf("expected WARN_BOUNDARY_STACK_CYCLE_OR_DEEP_STAGE with >=1 B_pop, got %+v", warnRep)
	}

	brkSpec := PresetGabowSCCSpec("multi_daemon_livelock_ring_breach", "test-gbw-breach")
	brkRep, err := CertifyGabowSCC(brkSpec)
	if err != nil {
		t.Fatalf("CertifyGabowSCC breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_GABOW_LIVELOCK_SCC_BREACH" || brkRep.GateGabowSCCSafe || brkRep.MaxSCCSize != 4 || brkRep.BoundaryStackContractions < 3 {
		t.Fatalf("expected VIOLATED_GABOW_LIVELOCK_SCC_BREACH (size 4, >=3 B_pops), got %+v", brkRep)
	}
}
