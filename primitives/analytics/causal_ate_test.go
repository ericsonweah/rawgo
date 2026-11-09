package analytics

import (
	"math"
	"testing"
)

func TestComputeBackdoorCausalAttributionInAnalytics(t *testing.T) {
	var obs []ConfoundedObservation
	for i := 0; i < 40; i++ {
		obs = append(obs, ConfoundedObservation{Stratum: "mobile", Treatment: 0, Outcome: 0.70})
	}
	for i := 0; i < 10; i++ {
		obs = append(obs, ConfoundedObservation{Stratum: "mobile", Treatment: 1, Outcome: 0.90})
	}
	for i := 0; i < 10; i++ {
		obs = append(obs, ConfoundedObservation{Stratum: "enterprise", Treatment: 0, Outcome: 0.20})
	}
	for i := 0; i < 40; i++ {
		obs = append(obs, ConfoundedObservation{Stratum: "enterprise", Treatment: 1, Outcome: 0.40})
	}

	rep, err := ComputeBackdoorCausalAttribution(obs)
	if err != nil {
		t.Fatalf("ComputeBackdoorCausalAttribution failed: %v", err)
	}
	if !rep.SimpsonsParadox || math.Abs(rep.BackdoorCausalATE-0.20) > 1e-9 {
		t.Fatalf("expected Simpson's paradox reversal with ATE=+0.20, got %+v", rep)
	}
}
