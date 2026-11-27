package biconnected

import "testing"

func TestCertifyBiconnectedPresets(t *testing.T) {
	cert, err := CertifyBiconnected(PresetBiconnectedSpec("certified_hopcroft_tarjan_2vertex_mesh", "prod-bcc"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_HOPCROFT_TARJAN_2VERTEX_BICONNECTED" || !cert.GateBiconnectedSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if cert.BlocksCount != 1 || cert.ArticulationCutCount != 0 || !cert.EdgePartitionExactVerified || !cert.BlockCutTreeAcyclicVerified || !cert.VertexRemovalAgreementOK {
		t.Fatalf("expected 1 biconnected block, 0 cut vertices, and exact invariants: %+v", cert)
	}

	warnRep, err := CertifyBiconnected(PresetBiconnectedSpec("peripheral_leaf_cut_vertex_near_cap_warn", "warn-bcc"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_PERIPHERAL_CUT_VERTEX_LEAF_BLOCK" || !warnRep.GateBiconnectedSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}
	if warnRep.ArticulationCutCount != 1 || warnRep.BlocksCount != 2 || !warnRep.BlockCutTreeAcyclicVerified {
		t.Fatalf("expected 1 cut vertex and 2 blocks with acyclic BCT: %+v", warnRep)
	}

	breach, err := CertifyBiconnected(PresetBiconnectedSpec("central_articulation_spof_split_breach", "breach-bcc"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_CRITICAL_ARTICULATION_SPOF_BREACH" || breach.GateBiconnectedSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
	if breach.WorstCutDisconnectedNodes < 3 || !breach.VertexRemovalAgreementOK {
		t.Fatalf("expected hourglass SPOF disconnection >= 3: %+v", breach)
	}
}
