package main

import "testing"

func TestPushRelabelShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.MaxFlow != 23 || !res.MaxFlowMinCutDualityValid || !res.FlowConservationValid {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
