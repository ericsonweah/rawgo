package graph

import (
	"math"
	"testing"
)

func TestComputeGraphMaxFlowDinicVsPushRelabel(t *testing.T) {
	arcs := []DinicArc{
		{0, 1, 16}, {0, 2, 13}, {1, 2, 10}, {2, 1, 4},
		{1, 3, 12}, {3, 2, 9}, {2, 4, 14}, {4, 3, 7},
		{3, 5, 20}, {4, 5, 4},
	}
	rep, err := ComputeGraphMaxFlowDinic(6, 0, 5, arcs)
	if err != nil {
		t.Fatalf("ComputeGraphMaxFlowDinic failed: %v", err)
	}
	if !rep.CapacityBoundsVerified || !rep.FlowConservationVerified || !rep.MaxFlowMinCutStrongDualityVerified || math.Abs(rep.MaxFlowValue-23.0) > 1e-9 {
		t.Fatalf("unexpected Dinic report: %+v", rep)
	}
}
