package telemetry

import (
	"math"
	"testing"
)

func TestMTLSLOMonitorInTelemetry(t *testing.T) {
	mon := NewMTLSLOMonitor(100.0, 2.0, 50.0)
	samples := []MTLSample{
		{TimestampSec: 0.0, Metrics: map[string]float64{"latency_ms": 40.0}},
		{TimestampSec: 1.0, Metrics: map[string]float64{"latency_ms": 135.0}}, // spike > 100ms
		{TimestampSec: 2.0, Metrics: map[string]float64{"latency_ms": 38.0}},  // recovers <= 50ms within 1s <= 2.0s window!
	}
	rho := mon.EvaluateRobustness(samples)
	// At t=0: max(60, 10) = 60
	// At t=1: max(-35, max(-85, 12)) = 12
	// At t=2: max(62, 12) = 62
	// Overall Always robustness = 12.0 > 0
	if math.Abs(rho-12.0) > 1e-9 {
		t.Fatalf("expected quantitative SLO robustness +12.0, got %f", rho)
	}
}
