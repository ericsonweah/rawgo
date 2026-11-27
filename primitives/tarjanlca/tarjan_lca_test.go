package tarjanlca

import "testing"

func TestCertifyTarjanLCAPresets(t *testing.T) {
	cert, err := CertifyTarjanLCA(PresetTarjanLCASpec("certified_tarjan_offline_lca_blast_contained", "prod-lca-tree"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_TARJAN_OFFLINE_LCA_BLAST_CONTAINED" || !cert.GateTarjanLCASafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if !cert.AllQueriesAnsweredOK || !cert.ParentClimbAgreementOK || !cert.TreeMetricIdentityOK {
		t.Fatalf("expected Union-Find LCA invariants to hold: %+v", cert)
	}
	if cert.RootEscalationQueries != 0 || cert.UnionByRankMerges != cert.UnitsCount-1 {
		t.Fatalf("unexpected root escalations or union count: %+v", cert)
	}

	warnRep, err := CertifyTarjanLCA(PresetTarjanLCASpec("shallow_hub_blast_near_cap_warn", "warn-lca-tree"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SHALLOW_LCA_NEAR_ROOT_BLAST_CAP" || !warnRep.GateTarjanLCASafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}
	if warnRep.BlastUtilizationPct < 85.0 || warnRep.BlastUtilizationPct > 100.0 {
		t.Fatalf("expected warn utilization in [85, 100], got %.2f", warnRep.BlastUtilizationPct)
	}

	breach, err := CertifyTarjanLCA(PresetTarjanLCASpec("root_supervisor_blast_escalation_breach", "breach-lca-tree"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_TARJAN_ROOT_LCA_BLAST_BREACH" || breach.GateTarjanLCASafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
	if breach.RootEscalationQueries == 0 || !breach.ParentClimbAgreementOK {
		t.Fatalf("expected root escalations > 0 with exact parent-climb agreement: %+v", breach)
	}
}
