package monitor

import "testing"

func TestEvaluateJointMetricSLATailRiskInMonitor(t *testing.T) {
	lat := []float64{10, 12, 15, 19, 24, 31, 45, 90, 150}
	cpu := []float64{25, 28, 32, 38, 44, 52, 68, 88, 98}

	rep, err := EvaluateJointMetricSLATailRisk(lat, cpu, 0.95)
	if err != nil {
		t.Fatalf("EvaluateJointMetricSLATailRisk failed: %v", err)
	}
	if rep.KendallsTau < 0.95 || rep.UpperTailLambdaU < 0.70 || rep.RiskAmplification <= 5.0 {
		t.Fatalf("unexpected joint SLA copula report: %+v", rep)
	}
}
