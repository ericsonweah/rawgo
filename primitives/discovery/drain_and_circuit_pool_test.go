package discovery

import (
	"slices"
	"testing"
	"time"
)

func TestHostPoolCoordinatorCordonDrainAndCircuitEjection(t *testing.T) {
	now := time.Date(2026, 11, 19, 15, 0, 0, 0, time.UTC)
	pool := NewHostPoolCoordinator(PoolCircuitConfig{
		FailureThreshold: 2,
		OpenCooldown:     30 * time.Second,
	})

	// Admit an in-flight request on srv_a, then cordon srv_a for OS maintenance
	releaseA, ok := pool.AcquireRequest("srv_a", now)
	if !ok {
		t.Fatalf("expected initial admission onto srv_a")
	}
	stCordoned := pool.Cordon("srv_a", "kernel upgrade", now)
	if !stCordoned.Cordoned || stCordoned.Drained || stCordoned.ActiveInFlight != 1 {
		t.Fatalf("expected cordoned node with 1 active in-flight request (not yet drained), got %+v", stCordoned)
	}
	if _, ok2 := pool.AcquireRequest("srv_a", now); ok2 {
		t.Fatalf("expected new admissions rejected while srv_a is cordoned")
	}

	// Finish in-flight request -> srv_a transitions to Drained == true
	releaseA(false, now.Add(time.Second))
	stDrained := pool.InspectNode("srv_a", now.Add(time.Second))
	if !stDrained.Drained || stDrained.ActiveInFlight != 0 {
		t.Fatalf("expected Drained=true once ActiveInFlight reaches 0, got %+v", stDrained)
	}

	// Trip circuit breaker on srv_b after 2 consecutive failures
	pool.RecordProbeOutcome("srv_b", false, now)
	stTrip := pool.RecordProbeOutcome("srv_b", false, now.Add(time.Second))
	if !stTrip.CircuitOpen || stTrip.Eligible {
		t.Fatalf("expected srv_b circuit open after 2 consecutive failures, got %+v", stTrip)
	}

	// SelectEligibleNodes across [srv_a (cordoned), srv_b (circuit open), srv_c (healthy)] -> only [srv_c]
	eligible, _ := pool.SelectEligibleNodes([]string{"srv_a", "srv_b", "srv_c"}, now.Add(2*time.Second))
	if !slices.Equal(eligible, []string{"srv_c"}) {
		t.Fatalf("expected only [srv_c] eligible, got %v", eligible)
	}

	// Uncordon srv_a -> eligible becomes [srv_a, srv_c]
	pool.Uncordon("srv_a", now.Add(3*time.Second))
	eligible2, _ := pool.SelectEligibleNodes([]string{"srv_a", "srv_b", "srv_c"}, now.Add(3*time.Second))
	if !slices.Equal(eligible2, []string{"srv_a", "srv_c"}) {
		t.Fatalf("expected [srv_a, srv_c] after uncordoning srv_a, got %v", eligible2)
	}
}
