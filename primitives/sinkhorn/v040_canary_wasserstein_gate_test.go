package sinkhorn

import "testing"

func TestEvaluateCanaryWassersteinDriftHealthyAndBimodal(t *testing.T) {
	okRep, err := EvaluateCanaryWassersteinDrift(CanaryLatencyDriftSpec{
		ReleaseLabel:     "rel-v22-healthy",
		Preset:           "healthy_canary_shift",
		MaxWassersteinMS: 35,
	})
	if err != nil {
		t.Fatalf("EvaluateCanaryWassersteinDrift(healthy): %v", err)
	}
	if !okRep.GatePassed || okRep.Verdict != "PROMOTE_CANARY" || !okRep.StrongDualityVerified || !okRep.MarginalsVerified {
		t.Fatalf("expected PROMOTE_CANARY with verified strong duality, got %+v", okRep)
	}

	badRep, err := EvaluateCanaryWassersteinDrift(CanaryLatencyDriftSpec{
		ReleaseLabel:     "rel-v22-bimodal-convoy",
		Preset:           "bimodal_lock_convoy_regression",
		MaxWassersteinMS: 35,
	})
	if err != nil {
		t.Fatalf("EvaluateCanaryWassersteinDrift(bimodal): %v", err)
	}
	if badRep.GatePassed || badRep.Verdict != "ROLLBACK_BIMODAL_DRIFT" || !badRep.BimodalAnomalyDetected {
		t.Fatalf("expected ROLLBACK_BIMODAL_DRIFT with bimodal anomaly flagged, got %+v", badRep)
	}
	if badRep.Wasserstein1MS <= 35 || badRep.TailMassShiftPct <= 5 {
		t.Fatalf("expected elevated W1 and tail mass shift, got W1=%.2f tail=%.2f%%", badRep.Wasserstein1MS, badRep.TailMassShiftPct)
	}
}
