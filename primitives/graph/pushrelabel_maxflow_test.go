package graph

import "testing"

func TestComputeGraphMaxFlowMinCutPushRelabel(t *testing.T) {
	caps := [][]int64{
		{0, 16, 13, 0, 0, 0},
		{0, 0, 10, 12, 0, 0},
		{0, 4, 0, 0, 14, 0},
		{0, 0, 9, 0, 0, 20},
		{0, 0, 0, 7, 0, 4},
		{0, 0, 0, 0, 0, 0},
	}
	rep, err := ComputeGraphMaxFlowMinCutPushRelabel(caps, 0, 5)
	if err != nil {
		t.Fatalf("ComputeGraphMaxFlowMinCutPushRelabel failed: %v", err)
	}
	if rep.MaxFlow != 23 || rep.MinCutCapacity != 23 || !rep.MaxFlowMinCutDualityValid {
		t.Fatalf("expected MaxFlow=23 MinCutCapacity=23, got %+v", rep)
	}
}
