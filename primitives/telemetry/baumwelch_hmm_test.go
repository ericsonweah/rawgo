package telemetry

import "testing"

func TestLearnTelemetryRegimeHMMBaumWelch(t *testing.T) {
	rep, err := LearnTelemetryRegimeHMMBaumWelch(2, 2, []int{
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
	}, 30)
	if err != nil {
		t.Fatalf("LearnTelemetryRegimeHMMBaumWelch failed: %v", err)
	}
	if !rep.MonotonicAscentVerified || rep.LogLikelihoodImprovement <= 0 {
		t.Fatalf("unexpected Baum-Welch report: %+v", rep)
	}
}
