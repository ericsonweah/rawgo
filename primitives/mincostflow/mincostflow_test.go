package mincostflow

import "testing"

func TestSolveMinCostMaxFlowAndComplementarySlackness(t *testing.T) {
	// Classic 4-node network:
	// 0 -> 1 (cap 4, cost 1)
	// 0 -> 2 (cap 2, cost 2)
	// 1 -> 2 (cap 2, cost 1)
	// 1 -> 3 (cap 2, cost 3)
	// 2 -> 3 (cap 4, cost 1)
	// Max flow = 6:
	// Path 0->1->2->3 pushes 2 at cost 1+1+1 = 3 -> cost 6
	// Path 0->2->3 pushes 2 at cost 2+1 = 3 -> cost 6
	// Path 0->1->3 pushes 2 at cost 1+3 = 4 -> cost 8
	// Total MinCost = 20, MaxFlow = 6
	res, err := SolveMinCostMaxFlow(FlowRequest{
		NumNodes: 4,
		Source:   0,
		Sink:     3,
		Arcs: []Arc{
			{From: 0, To: 1, Capacity: 4, Cost: 1},
			{From: 0, To: 2, Capacity: 2, Cost: 2},
			{From: 1, To: 2, Capacity: 2, Cost: 1},
			{From: 1, To: 3, Capacity: 2, Cost: 3},
			{From: 2, To: 3, Capacity: 4, Cost: 1},
		},
	})
	if err != nil {
		t.Fatalf("SolveMinCostMaxFlow failed: %v", err)
	}
	if res.MaxFlow != 6 || res.MinCost != 20 {
		t.Fatalf("expected MaxFlow=6 MinCost=20, got MaxFlow=%d MinCost=%d", res.MaxFlow, res.MinCost)
	}
	if !res.FlowConservationVerified || !res.ComplementarySlacknessVerified {
		t.Fatalf("expected flow conservation and complementary slackness verified: %+v", res)
	}
}
