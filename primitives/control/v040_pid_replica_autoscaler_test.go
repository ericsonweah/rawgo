package control

import (
	"testing"
	"time"
)

func TestReplicaAutoscalerPIDScaleOutCooldownAndScaleIn(t *testing.T) {
	reg := NewReplicaAutoscalerRegistry()
	reg.ConfigurePolicy(AutoscalerPolicy{
		ScopeID:                  "env_prod",
		Enabled:                  true,
		MinReplicas:              2,
		MaxReplicas:              8,
		TargetP95LatencyMS:       100,
		TargetInFlightPerReplica: 10,
		TargetQueueLag:           20,
		Kp:                       1.8,
		Ki:                       0.3,
		Kd:                       0.2,
		ScaleUpCooldownSec:       10,
		ScaleDownCooldownSec:     60,
		MaxStepUp:                3,
		MaxStepDown:              1,
	})

	t0 := time.Now().UTC()
	// Spike queue lag + p95 latency -> immediate PID scale-out from 2 -> >=4
	d1 := reg.EvaluateSample("env_prod", WorkloadLoadSample{
		CurrentReplicas: 2,
		P95LatencyMS:    260,
		ActiveInFlight:  45,
		QueueLag:        120,
		SampledAt:       t0,
	})
	if d1.Action != "scale_out" || d1.DesiredReplicas <= 2 {
		t.Fatalf("expected PID scale_out above 2 replicas, got %+v", d1)
	}

	// Second spike 2s later -> held by 10s ScaleUpCooldownSec
	d2 := reg.EvaluateSample("env_prod", WorkloadLoadSample{
		CurrentReplicas: d1.DesiredReplicas,
		P95LatencyMS:    280,
		ActiveInFlight:  60,
		QueueLag:        140,
		SampledAt:       t0.Add(2 * time.Second),
	})
	if d2.Action != "hold_cooldown" || d2.DesiredReplicas != d1.DesiredReplicas {
		t.Fatalf("expected hold_cooldown during scale-up window, got %+v", d2)
	}

	// Drain load completely after 120s -> conservative scale-in by MaxStepDown=1
	var dIn AutoscaleDecision
	for i := 0; i < 4; i++ {
		dIn = reg.EvaluateSample("env_prod", WorkloadLoadSample{
			P95LatencyMS:   12,
			ActiveInFlight: 1,
			QueueLag:       0,
			SampledAt:      t0.Add(time.Duration(120+i*70) * time.Second),
		})
	}
	if dIn.DesiredReplicas >= d1.DesiredReplicas || dIn.DesiredReplicas < 2 {
		t.Fatalf("expected conservative scale-in respecting MinReplicas=2, got %+v", dIn)
	}
}
