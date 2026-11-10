package pushrelabel

import "testing"

func TestSolvePushRelabelMaxFlowAndMinCutDuality(t *testing.T) {
	// CLRS 6-node maximum flow network:
	// 0->1 (16), 0->2 (13), 1->2 (10), 2->1 (4), 1->3 (12), 3->2 (9), 2->4 (14), 4->3 (7), 3->5 (20), 4->5 (4)
	// Max flow = 23, Min cut S = {0, 1, 2, 4}, T = {3, 5}, cut capacity = 12 + 7 + 4 = 23
	res, err := SolvePushRelabelMaxFlow(MaxFlowRequest{
		NumNodes: 6,
		Source:   0,
		Sink:     5,
		Edges: []Edge{
			{From: 0, To: 1, Capacity: 16},
			{From: 0, To: 2, Capacity: 13},
			{From: 1, To: 2, Capacity: 10},
			{From: 2, To: 1, Capacity: 4},
			{From: 1, To: 3, Capacity: 12},
			{From: 3, To: 2, Capacity: 9},
			{From: 2, To: 4, Capacity: 14},
			{From: 4, To: 3, Capacity: 7},
			{From: 3, To: 5, Capacity: 20},
			{From: 4, To: 5, Capacity: 4},
		},
	})
	if err != nil {
		t.Fatalf("SolvePushRelabelMaxFlow failed: %v", err)
	}
	if res.MaxFlow != 23 || res.MinCutCapacity != 23 {
		t.Fatalf("expected MaxFlow=23 MinCutCapacity=23, got %+v", res)
	}
	if !res.MaxFlowMinCutDualityValid || !res.FlowConservationValid {
		t.Fatalf("expected Max-Flow Min-Cut strong duality and flow conservation valid: %+v", res)
	}
}
