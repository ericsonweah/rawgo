package main

import "testing"

func TestMinCostFlowShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.MaxFlow != 9 || !res.FlowConservationVerified || !res.ComplementarySlacknessVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
