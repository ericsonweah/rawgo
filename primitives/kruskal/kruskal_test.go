package kruskal

import "testing"

func TestKruskalPresetsAndMatroidInvariants(t *testing.T) {
	okRep, err := CertifyKruskalMatroid(PresetKruskalSpec("certified_kruskal_matroid_basis_optimal", "test-kruskal-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_KRUSKAL_MATROID_BASIS_OPTIMAL" || !okRep.GateMatroidSafe || !okRep.MatroidExchangeVerified || !okRep.SubmodularRankVerified || okRep.FundamentalCyclesBetti1 < 4 {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := CertifyKruskalMatroid(PresetKruskalSpec("sparse_cycle_space_redundancy_warn", "test-kruskal-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_CYCLE_RANK_REDUNDANCY_LOW" || !warnRep.GateMatroidSafe || warnRep.FundamentalCyclesBetti1 >= 4 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := CertifyKruskalMatroid(PresetKruskalSpec("rank_deficient_quorum_split_breach", "test-kruskal-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_MATROID_RANK_DEFICIENT" || brkRep.GateMatroidSafe || brkRep.FullSpanningRankVerified {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
