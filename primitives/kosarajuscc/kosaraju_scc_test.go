package kosarajuscc

import "testing"

func TestCertifyKosarajuSCCPresets(t *testing.T) {
	okSpec := PresetKosarajuSCCSpec("certified_kosaraju_acyclic_boot_dag", "test-ksj-ok")
	okRep, err := CertifyKosarajuSCC(okSpec)
	if err != nil {
		t.Fatalf("CertifyKosarajuSCC optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_KOSARAJU_ACYCLIC_CONDENSATION_DAG" || !okRep.GateKosarajuSafe {
		t.Fatalf("expected CERTIFIED_KOSARAJU_ACYCLIC_CONDENSATION_DAG, got %+v", okRep)
	}
	if !okRep.TransposeTopologicalOK || !okRep.MutualReachabilityVerified || okRep.SCCsCount != 8 || okRep.CondensationCriticalDepth != 5 {
		t.Fatalf("unexpected DAG invariants: %+v", okRep)
	}

	warnSpec := PresetKosarajuSCCSpec("coupled_twin_scc_deep_chain_warn", "test-ksj-warn")
	warnRep, err := CertifyKosarajuSCC(warnSpec)
	if err != nil {
		t.Fatalf("CertifyKosarajuSCC warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_COUPLED_SCC_OR_DEEP_BOOT_CHAIN" || !warnRep.GateKosarajuSafe || warnRep.NonTrivialSCCsCount != 1 {
		t.Fatalf("expected WARN_COUPLED_SCC_OR_DEEP_BOOT_CHAIN, got %+v", warnRep)
	}

	brkSpec := PresetKosarajuSCCSpec("deadlock_multi_service_cycle_breach", "test-ksj-breach")
	brkRep, err := CertifyKosarajuSCC(brkSpec)
	if err != nil {
		t.Fatalf("CertifyKosarajuSCC breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_DEADLOCK_SCC_CYCLE_BREACH" || brkRep.GateKosarajuSafe || brkRep.MaxSCCSize != 4 {
		t.Fatalf("expected VIOLATED_DEADLOCK_SCC_CYCLE_BREACH (size 4), got %+v", brkRep)
	}
}
