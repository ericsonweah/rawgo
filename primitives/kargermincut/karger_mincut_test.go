package kargermincut

import (
	"math"
	"testing"
)

func TestCertifyGlobalMinCutPresets(t *testing.T) {
	okSpec := PresetKargerMinCutSpec("certified_stoer_wagner_backbone_mincut_safe", "test-kmc-ok")
	okRep, err := CertifyGlobalMinCut(okSpec)
	if err != nil {
		t.Fatalf("CertifyGlobalMinCut optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GLOBAL_MINCUT_FLOOR_RESILIENT" || !okRep.GateMinCutSafe {
		t.Fatalf("expected CERTIFIED_GLOBAL_MINCUT_FLOOR_RESILIENT, got %+v", okRep)
	}
	if !okRep.CutPartitionVerified || !okRep.StoerKargerAgreementOK || math.Abs(okRep.GlobalMinCutGbps-140.0) > 1e-9 {
		t.Fatalf("unexpected Stoer-Wagner/Karger min-cut: %+v", okRep)
	}

	warnSpec := PresetKargerMinCutSpec("narrow_bisection_bottleneck_near_floor_warn", "test-kmc-warn")
	warnRep, err := CertifyGlobalMinCut(warnSpec)
	if err != nil {
		t.Fatalf("CertifyGlobalMinCut warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_GLOBAL_MINCUT_NEAR_SLA_FLOOR" || !warnRep.GateMinCutSafe || math.Abs(warnRep.GlobalMinCutGbps-108.0) > 1e-9 {
		t.Fatalf("expected WARN_GLOBAL_MINCUT_NEAR_SLA_FLOOR (108 Gbps), got %+v", warnRep)
	}

	brkSpec := PresetKargerMinCutSpec("thin_transatlantic_cut_floor_breach", "test-kmc-breach")
	brkRep, err := CertifyGlobalMinCut(brkSpec)
	if err != nil {
		t.Fatalf("CertifyGlobalMinCut breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_GLOBAL_MINCUT_BELOW_SLA_FLOOR" || brkRep.GateMinCutSafe || math.Abs(brkRep.GlobalMinCutGbps-42.0) > 1e-9 {
		t.Fatalf("expected VIOLATED_GLOBAL_MINCUT_BELOW_SLA_FLOOR (42 Gbps), got %+v", brkRep)
	}
}
