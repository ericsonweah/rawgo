package tda

import "testing"

func TestDetectMetricPhaseShiftTDA(t *testing.T) {
	steadyRep, err := DetectMetricPhaseShiftTDA(TopologicalAnomalySpec{
		Preset: "steady_contractible_cloud",
	})
	if err != nil {
		t.Fatalf("steady_contractible_cloud: %v", err)
	}
	if steadyRep.AnomalyDetected || steadyRep.Verdict != "TOPOLOGY_CONTRACTIBLE_HEALTHY" {
		t.Fatalf("expected TOPOLOGY_CONTRACTIBLE_HEALTHY, got %+v", steadyRep)
	}

	loopRep, err := DetectMetricPhaseShiftTDA(TopologicalAnomalySpec{
		Preset: "phase_coupled_limit_cycle_oscillation",
	})
	if err != nil {
		t.Fatalf("phase_coupled_limit_cycle_oscillation: %v", err)
	}
	if !loopRep.AnomalyDetected || !loopRep.MarginalThresholdMissed || loopRep.Verdict != "ANOMALY_H1_LIMIT_CYCLE_DETECTED" || loopRep.MaxH1LoopLifetime < 0.22 {
		t.Fatalf("expected ANOMALY_H1_LIMIT_CYCLE_DETECTED catching mean-invariant loop, got %+v", loopRep)
	}

	bifRep, err := DetectMetricPhaseShiftTDA(TopologicalAnomalySpec{
		Preset: "bimodal_cluster_bifurcation",
	})
	if err != nil {
		t.Fatalf("bimodal_cluster_bifurcation: %v", err)
	}
	if !bifRep.AnomalyDetected || bifRep.Verdict != "ANOMALY_H0_REGIME_BIFURCATION" {
		t.Fatalf("expected ANOMALY_H0_REGIME_BIFURCATION, got %+v", bifRep)
	}
}
