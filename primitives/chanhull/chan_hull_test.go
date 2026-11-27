package chanhull

import "testing"

func TestCertifyChanHullPresets(t *testing.T) {
	okSpec := PresetChanHullSpec("certified_chan_shattered_subhull_safe", "test-chn-ok")
	okRep, err := CertifyChanHull(okSpec)
	if err != nil {
		t.Fatalf("CertifyChanHull optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_CHAN_SHATTERED_HULL_OPTIMAL" || !okRep.GateChanHullSafe {
		t.Fatalf("expected CERTIFIED_CHAN_SHATTERED_HULL_OPTIMAL, got %+v", okRep)
	}
	if !okRep.SupportHalfspaceVerified || !okRep.SubhullClosureVerified || okRep.HullVerticesH != 5 || okRep.SquaringTrialsRun != 2 || okRep.ConvergedGuessM != 16 {
		t.Fatalf("unexpected Chan O(n log h) squaring schedule (expected h=5, trials=2, m*=16): %+v", okRep)
	}

	warnSpec := PresetChanHullSpec("subhull_tangent_flare_near_sla_warn", "test-chn-warn")
	warnRep, err := CertifyChanHull(warnSpec)
	if err != nil {
		t.Fatalf("CertifyChanHull warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_CHAN_SUBHULL_FLARE_NEAR_SLA_CAP" || !warnRep.GateChanHullSafe {
		t.Fatalf("expected WARN_CHAN_SUBHULL_FLARE_NEAR_SLA_CAP, got %+v", warnRep)
	}

	brkSpec := PresetChanHullSpec("chan_outlier_burst_sla_breach", "test-chn-breach")
	brkRep, err := CertifyChanHull(brkSpec)
	if err != nil {
		t.Fatalf("CertifyChanHull breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_CHAN_ENVELOPE_SLA_BREACH" || brkRep.GateChanHullSafe {
		t.Fatalf("expected VIOLATED_CHAN_ENVELOPE_SLA_BREACH, got %+v", brkRep)
	}
}
