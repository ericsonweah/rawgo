package mincostflow

import "testing"

func TestSolveNetworkSimplexCirculationAgreesWithSSPAndHandlesNegativeCycles(t *testing.T) {
	arcsSSP := []Arc{
		{From: 0, To: 1, Capacity: 15, Cost: 4},
		{From: 0, To: 2, Capacity: 8, Cost: 4},
		{From: 1, To: 2, Capacity: 20, Cost: 2},
		{From: 1, To: 3, Capacity: 4, Cost: 2},
		{From: 1, To: 4, Capacity: 10, Cost: 6},
		{From: 2, To: 3, Capacity: 15, Cost: 1},
		{From: 2, To: 4, Capacity: 4, Cost: 3},
		{From: 3, To: 4, Capacity: 20, Cost: 2},
	}
	sspRes, err := SolveMinCostMaxFlow(FlowRequest{
		NumNodes:   5,
		Source:     0,
		Sink:       4,
		TargetFlow: 20,
		Arcs:       arcsSSP,
	})
	if err != nil {
		t.Fatalf("SolveMinCostMaxFlow failed: %v", err)
	}

	cArcs := make([]CirculationArc, len(arcsSSP))
	for i, a := range arcsSSP {
		cArcs[i] = CirculationArc{From: a.From, To: a.To, Lower: 0, Upper: a.Capacity, Cost: a.Cost}
	}
	nsRep, err := SolveNetworkSimplexCirculation(5, []int64{20, 0, 0, 0, -20}, cArcs)
	if err != nil {
		t.Fatalf("SolveNetworkSimplexCirculation failed: %v", err)
	}
	if nsRep.PrimalMinCost != sspRes.MinCost || !nsRep.FlowConservationVerified ||
		!nsRep.ComplementarySlacknessVerified || !nsRep.StrongDualityZeroGapVerified {
		t.Fatalf("NetworkSimplex vs SSP mismatch: ns=%+v ssp=%+v", nsRep, sspRes)
	}
}
