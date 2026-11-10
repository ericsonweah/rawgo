package main

import "testing"

func TestParticleFilterShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if res.PosteriorRMSE >= res.ObservationRMSE || res.MeanEffectiveN <= 0 {
		t.Fatalf("unexpected SMC summary: %+v", res)
	}
}
