package dialshortest

import "testing"

func TestCertifyDialShortestPresets(t *testing.T) {
	okRep, err := CertifyDialShortest(PresetDialShortestSpec("certified_dial_modulo_bucket_linear_optimal", "prod-dial"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_DIAL_MODULO_BUCKET_OPTIMAL" || !okRep.GateDialSafe || !okRep.DijkstraAgreementOK || !okRep.OptimalityBellmanOK {
		t.Fatalf("expected CERTIFIED_DIAL_MODULO_BUCKET_OPTIMAL, got %+v", okRep)
	}
	if okRep.MaxShortestTicks != 148 || okRep.CircularBucketRingSize != 85 {
		t.Fatalf("expected 148 ticks across 85 circular buckets, got %+v", okRep)
	}

	warnRep, err := CertifyDialShortest(PresetDialShortestSpec("high_span_bucket_sweep_near_sla_warn", "warn-dial"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_DIAL_BUCKET_HORIZON_NEAR_SLA_CAP" || !warnRep.GateDialSafe || !warnRep.DijkstraAgreementOK {
		t.Fatalf("expected WARN_DIAL_BUCKET_HORIZON_NEAR_SLA_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyDialShortest(PresetDialShortestSpec("dial_congestion_horizon_or_unreachable_breach", "breach-dial"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_DIAL_SLA_CAP_OR_REACHABILITY_BREACH" || brkRep.GateDialSafe {
		t.Fatalf("expected VIOLATED_DIAL_SLA_CAP_OR_REACHABILITY_BREACH, got %+v", brkRep)
	}
}
