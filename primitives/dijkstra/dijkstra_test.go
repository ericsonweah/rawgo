package dijkstra

import (
	"math"
	"testing"
)

func TestCertifyDijkstraArborescencePresets(t *testing.T) {
	cert, err := CertifyDijkstraArborescence(PresetDijkstraSpec("certified_dijkstra_arborescence_optimal", "test-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_DIJKSTRA_ARBORESCENCE_OPTIMAL" || !cert.GateArborescenceSafe {
		t.Fatalf("expected CERTIFIED_DIJKSTRA_ARBORESCENCE_OPTIMAL, got %+v", cert)
	}
	if !cert.DualFeasibilityVerified || !cert.TreeTightnessVerified || !cert.AllNodesReachable {
		t.Fatalf("expected LP dual feasibility and tree tightness verified, got %+v", cert)
	}
	if cert.PairingDecreaseKeyOps < 3 || cert.ArborescenceEdges != cert.NodesCount-1 {
		t.Fatalf("expected Pairing-Heap decrease-key exercises and V-1 tree edges, got %+v", cert)
	}
	if math.Abs(cert.OutEccentricityMS-68.0) > 1e-6 {
		t.Fatalf("expected 68.0ms farthest eccentricity, got %.3f", cert.OutEccentricityMS)
	}

	warn, err := CertifyDijkstraArborescence(PresetDijkstraSpec("transpacific_eccentricity_graze_warn", "test-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.Verdict != "WARN_ECCENTRICITY_NEAR_SLA_BUDGET" || !warn.GateArborescenceSafe {
		t.Fatalf("expected WARN_ECCENTRICITY_NEAR_SLA_BUDGET, got %+v", warn)
	}

	breach, err := CertifyDijkstraArborescence(PresetDijkstraSpec("negative_credit_or_partition_breach", "test-breach"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_NEGATIVE_EDGE_OR_UNREACHABLE" || breach.GateArborescenceSafe || breach.NonNegativeWeightsOK || breach.AllNodesReachable {
		t.Fatalf("expected VIOLATED_NEGATIVE_EDGE_OR_UNREACHABLE, got %+v", breach)
	}
}

func TestCertifyDijkstraValidationAndDeterminism(t *testing.T) {
	if _, err := CertifyDijkstraArborescence(DijkstraSpec{Nodes: []string{"only_one"}}); err == nil {
		t.Fatal("expected error for <2 nodes")
	}
	a, err := CertifyDijkstraArborescence(PresetDijkstraSpec("", "det-tree"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := CertifyDijkstraArborescence(PresetDijkstraSpec("", "det-tree"))
	if err != nil {
		t.Fatal(err)
	}
	if a.ProofDigestSHA256 != b.ProofDigestSHA256 || a.ProofID != b.ProofID {
		t.Fatalf("non-deterministic digest: %s vs %s", a.ProofDigestSHA256, b.ProofDigestSHA256)
	}
}
