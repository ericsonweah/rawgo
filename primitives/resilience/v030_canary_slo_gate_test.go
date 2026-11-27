package resilience_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/resilience"
)

func TestEvaluateCanarySLOGateProgressionAndAutoRollback(t *testing.T) {
	pol := resilience.CanarySLOPolicy{
		Steps:                  []int{10, 50, 100},
		MinSampleCount:         4,
		MinAbortSampleCount:    2,
		MaxErrorRate:           0.05,
		MaxP95LatencyMS:        250,
		MaxConsecutiveFailures: 2,
	}

	// 1. Warmup hold when samples < MinSampleCount and healthy
	hold := resilience.EvaluateCanarySLOGate(pol, resilience.CanaryObservationWindow{
		CurrentWeightPct: 10,
		TotalRequests:    2,
		ErrorCount:       0,
		LatenciesMS:      []float64{18, 22},
	})
	if hold.Action != resilience.CanaryActionHold || hold.NextWeightPct != 10 {
		t.Fatalf("expected hold at 10%%, got %+v", hold)
	}

	// 2. Healthy 10% window advances to 50%
	adv := resilience.EvaluateCanarySLOGate(pol, resilience.CanaryObservationWindow{
		CurrentWeightPct: 10,
		TotalRequests:    5,
		ErrorCount:       0,
		LatenciesMS:      []float64{15, 20, 25, 30, 42},
	})
	if adv.Action != resilience.CanaryActionAdvance || adv.NextWeightPct != 50 {
		t.Fatalf("expected advance 10%% -> 50%%, got %+v", adv)
	}

	// 3. Healthy 50% window promotes to 100% complete
	prom := resilience.EvaluateCanarySLOGate(pol, resilience.CanaryObservationWindow{
		CurrentWeightPct: 50,
		TotalRequests:    6,
		ErrorCount:       0,
		LatenciesMS:      []float64{19, 21, 24, 28, 35, 45},
	})
	if prom.Action != resilience.CanaryActionPromoteComplete || prom.NextWeightPct != 100 {
		t.Fatalf("expected promote_complete to 100%%, got %+v", prom)
	}

	// 4. Error-rate SLO breach triggers immediate rollback even before full MinSampleCount
	rbErr := resilience.EvaluateCanarySLOGate(pol, resilience.CanaryObservationWindow{
		CurrentWeightPct: 25,
		TotalRequests:    3,
		ErrorCount:       1, // 33.3% > 5%
		LatenciesMS:      []float64{20, 25, 30},
	})
	if rbErr.Action != resilience.CanaryActionRollback || !rbErr.SLOBreached || rbErr.NextWeightPct != 0 {
		t.Fatalf("expected rollback on error-rate breach, got %+v", rbErr)
	}

	// 5. Tail p95 latency breach triggers immediate rollback
	rbLat := resilience.EvaluateCanarySLOGate(pol, resilience.CanaryObservationWindow{
		CurrentWeightPct: 50,
		TotalRequests:    4,
		ErrorCount:       0,
		LatenciesMS:      []float64{30, 40, 55, 620}, // p95 = 620 ms > 250 ms
	})
	if rbLat.Action != resilience.CanaryActionRollback || !rbLat.SLOBreached {
		t.Fatalf("expected rollback on p95 latency breach, got %+v", rbLat)
	}
}
