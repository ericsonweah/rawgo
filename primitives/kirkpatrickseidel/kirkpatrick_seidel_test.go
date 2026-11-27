package kirkpatrickseidel

import "testing"

func TestCertifyKirkpatrickSeidelPresets(t *testing.T) {
	cert, err := CertifyKirkpatrickSeidel(PresetKirkpatrickSeidelSpec("certified_kirkpatrick_seidel_bridge_safe", "prod-ks-cloud"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_KIRKPATRICK_SEIDEL_BRIDGE_OPTIMAL" || !cert.GateKSBridgeSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if cert.HullVerticesH != 6 || !cert.AllPointsEnclosedOK || !cert.StrictCCWHullOK || !cert.BridgeHalfspaceOptimalOK {
		t.Fatalf("expected 6-vertex strictly convex bridge hull enclosing all 20 points: %+v", cert)
	}
	if cert.PrunedBridgePointsCount == 0 || cert.MedianSlopeStepsCount == 0 {
		t.Fatalf("expected prune-and-search eliminations > 0: %+v", cert)
	}

	warnRep, err := CertifyKirkpatrickSeidel(PresetKirkpatrickSeidelSpec("steep_bridge_slope_flare_near_sla_warn", "warn-ks-cloud"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BRIDGE_SLOPE_FLARE_NEAR_SLA_CAP" || !warnRep.GateKSBridgeSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}
	if warnRep.EnvelopeUtilizationPct < 85.0 || warnRep.EnvelopeUtilizationPct > 100.0 {
		t.Fatalf("expected warn utilization in [85, 100], got %.2f", warnRep.EnvelopeUtilizationPct)
	}

	breach, err := CertifyKirkpatrickSeidel(PresetKirkpatrickSeidelSpec("kirkpatrick_bridge_outlier_sla_breach", "breach-ks-cloud"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_KIRKPATRICK_SEIDEL_SLA_BREACH" || breach.GateKSBridgeSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
}
