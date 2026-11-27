package mtl

import (
	"math"
	"testing"
)

func TestEvaluateSLARobustnessBatchAndSagaSpec(t *testing.T) {
	spec := BuildLinearSagaSLASpec(10.0, 250.0, 8.0)

	traces := []NamedSignalTrace{
		{
			TraceID: "saga_healthy_1",
			Samples: []SignalSample{
				{Time: 0.0, Values: map[string]float64{"latency_ms": 40, "unconsumed_tokens": 2}},
				{Time: 3.5, Values: map[string]float64{"latency_ms": 110, "unconsumed_tokens": 1}},
				{Time: 6.0, Values: map[string]float64{"latency_ms": 95, "unconsumed_tokens": 0}},
			},
		},
		{
			TraceID: "saga_healthy_2",
			Samples: []SignalSample{
				{Time: 0.0, Values: map[string]float64{"latency_ms": 50, "unconsumed_tokens": 1}},
				{Time: 4.0, Values: map[string]float64{"latency_ms": 180, "unconsumed_tokens": 0}},
			},
		},
		{
			TraceID: "saga_latency_breach",
			Samples: []SignalSample{
				{Time: 0.0, Values: map[string]float64{"latency_ms": 80, "unconsumed_tokens": 1}},
				{Time: 5.0, Values: map[string]float64{"latency_ms": 295, "unconsumed_tokens": 0}}, // exceeds 250 by 45ms -> rho = -45
			},
		},
	}

	rep := EvaluateSLARobustnessBatch(traces, spec)
	if rep.TraceCount != 3 || rep.SatisfiedCount != 2 || rep.BreachCount != 1 {
		t.Fatalf("unexpected SLA batch counts: %+v", rep)
	}
	if math.Abs(rep.MinRobustness-(-45.0)) > 1e-9 {
		t.Fatalf("expected MinRobustness = -45.0, got %.6f", rep.MinRobustness)
	}
}
