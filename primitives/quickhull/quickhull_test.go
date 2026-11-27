package quickhull

import "testing"

func TestCertifyQuickhullPresets(t *testing.T) {
	cert, err := CertifyQuickhull(PresetQuickhullSpec("certified_quickhull_farthest_apex_safe", "prod-qh"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_QUICKHULL_FARTHEST_APEX_OPTIMAL" || !cert.GateQuickhullSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if cert.HullVerticesH != 6 || cert.TriangleInteriorPrunedCount != 14 || !cert.AllPointsEnclosedOK || !cert.StrictCCWHullOK || !cert.FacetOutwardNormalsOK {
		t.Fatalf("expected 6-vertex CCW hull pruning 14 interior points: %+v", cert)
	}

	warnRep, err := CertifyQuickhull(PresetQuickhullSpec("farthest_apex_flare_near_sla_warn", "warn-qh"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_QUICKHULL_APEX_FLARE_NEAR_SLA_CAP" || !warnRep.GateQuickhullSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}

	breach, err := CertifyQuickhull(PresetQuickhullSpec("quickhull_outlier_apex_sla_breach", "breach-qh"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_QUICKHULL_ENVELOPE_SLA_BREACH" || breach.GateQuickhullSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
}
