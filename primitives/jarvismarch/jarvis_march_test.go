package jarvismarch

import "testing"

func TestCertifyJarvisMarchHullPresets(t *testing.T) {
	okSpec := PresetJarvisMarchSpec("certified_jarvis_giftwrap_compact_cloud", "test-jvm-ok")
	okRep, err := CertifyJarvisMarchHull(okSpec)
	if err != nil {
		t.Fatalf("CertifyJarvisMarchHull optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_JARVIS_GIFTWRAP_ENVELOPE_SAFE" || !okRep.GateJarvisSafe {
		t.Fatalf("expected CERTIFIED_JARVIS_GIFTWRAP_ENVELOPE_SAFE, got %+v", okRep)
	}
	if !okRep.SupportHyperplaneVerified || !okRep.StrictCCWWrapVerified || okRep.HullVerticesH != 5 || okRep.InteriorSkippedCount != 11 {
		t.Fatalf("unexpected Jarvis March gift-wrap counts: %+v", okRep)
	}

	warnSpec := PresetJarvisMarchSpec("outlier_flare_near_sla_boundary_warn", "test-jvm-warn")
	warnRep, err := CertifyJarvisMarchHull(warnSpec)
	if err != nil {
		t.Fatalf("CertifyJarvisMarchHull warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_HULL_FLARE_NEAR_SLA_BOUNDARY" || !warnRep.GateJarvisSafe {
		t.Fatalf("expected WARN_HULL_FLARE_NEAR_SLA_BOUNDARY, got %+v", warnRep)
	}

	brkSpec := PresetJarvisMarchSpec("extreme_jitter_spike_or_degenerate_breach", "test-jvm-breach")
	brkRep, err := CertifyJarvisMarchHull(brkSpec)
	if err != nil {
		t.Fatalf("CertifyJarvisMarchHull breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_GIFTWRAP_OUTLIER_SLA_BREACH" || brkRep.GateJarvisSafe {
		t.Fatalf("expected VIOLATED_GIFTWRAP_OUTLIER_SLA_BREACH, got %+v", brkRep)
	}
}
