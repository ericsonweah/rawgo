package anomaly

import "testing"

func TestTrackNonlinearMetricParticleFilter(t *testing.T) {
	obs := []float64{0.2, 0.25, 0.22, 0.18, 0.21, 4.5, 0.20, 0.19}
	rep, err := TrackNonlinearMetricParticleFilter(obs, 256, 0.02, 0.05, 2.5)
	if err != nil {
		t.Fatalf("TrackNonlinearMetricParticleFilter failed: %v", err)
	}
	if len(rep.AnomalyIndices) == 0 || rep.AnomalyIndices[0] != 5 {
		t.Fatalf("expected spike at index 5 to be flagged, got %v", rep.AnomalyIndices)
	}
	if rep.MeanEffectiveN <= 0 {
		t.Fatalf("expected positive MeanEffectiveN, got %f", rep.MeanEffectiveN)
	}
}
