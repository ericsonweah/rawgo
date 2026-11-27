package eulerian

import "testing"

func TestCertifyEulerianPresetsAndUndirected(t *testing.T) {
	okRep, err := CertifyEulerian(PresetEulerianSpec("certified_hierholzer_closed_eulerian_ring", "prod-ring"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT" || !okRep.GateEulerianSafe {
		t.Fatalf("expected CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT, got %+v", okRep)
	}
	if !okRep.ExactEdgeBijectionOK || !okRep.WalkContinuityOK || !okRep.ClosedRingVerified || len(okRep.WalkSteps) != 12 || okRep.HierholzerSubtourSplice < 1 {
		t.Fatalf("expected 12-edge closed Hierholzer circuit with subtour splices, got %+v", okRep)
	}

	warnRep, err := CertifyEulerian(PresetEulerianSpec("semi_eulerian_open_trail_near_cap_warn", "warn-trail"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SEMI_EULERIAN_OPEN_TRAIL_ENDPOINT_SKEW" || !warnRep.GateEulerianSafe {
		t.Fatalf("expected WARN_SEMI_EULERIAN_OPEN_TRAIL_ENDPOINT_SKEW, got %+v", warnRep)
	}
	if !warnRep.ExactEdgeBijectionOK || !warnRep.WalkContinuityOK || warnRep.ClosedRingVerified || len(warnRep.WalkSteps) != 11 {
		t.Fatalf("expected 11-edge open Eulerian trail, got %+v", warnRep)
	}

	brkRep, err := CertifyEulerian(PresetEulerianSpec("degree_imbalance_non_eulerian_breach", "breach-fan"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_EULERIAN_DEGREE_OR_COMPONENT_BREACH" || brkRep.GateEulerianSafe {
		t.Fatalf("expected VIOLATED_EULERIAN_DEGREE_OR_COMPONENT_BREACH, got %+v", brkRep)
	}

	// Verify undirected K_5 (every vertex degree 4 = even) produces an exact 10-edge closed Eulerian circuit
	k5Nodes := []string{"n0", "n1", "n2", "n3", "n4"}
	var k5Links []RingLink
	id := 0
	for i := 0; i < len(k5Nodes); i++ {
		for j := i + 1; j < len(k5Nodes); j++ {
			k5Links = append(k5Links, RingLink{EdgeID: id, From: k5Nodes[i], To: k5Nodes[j]})
			id++
		}
	}
	undirRep, err := CertifyEulerian(EulerianSpec{
		RingName:        "undirected-k5",
		Preset:          "custom_k5",
		Directed:        false,
		AllowOpenTrail:  false,
		MaxImbalanceCap: 0,
		Nodes:           k5Nodes,
		Links:           k5Links,
	})
	if err != nil {
		t.Fatalf("undirected K5 failed: %v", err)
	}
	if undirRep.Verdict != "CERTIFIED_HIERHOLZER_EULERIAN_CIRCUIT" || len(undirRep.WalkSteps) != 10 || !undirRep.ClosedRingVerified {
		t.Fatalf("expected 10-edge closed undirected circuit on K5, got %+v", undirRep)
	}
}
