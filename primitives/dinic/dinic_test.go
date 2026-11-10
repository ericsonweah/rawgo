package dinic

import (
	"math"
	"testing"
)

func TestDinicBlockingFlowStrongDualityAndKonigCover(t *testing.T) {
	req := BuildDinicLayeredNetworkBenchmark()
	res, err := SolveMaxFlow(req)
	if err != nil {
		t.Fatalf("SolveMaxFlow failed: %v", err)
	}
	if !res.CapacityBoundsVerified || !res.FlowConservationVerified || !res.NoAugmentingPathVerified || !res.MaxFlowMinCutStrongDualityVerified {
		t.Fatalf("expected all Dinic max-flow min-cut certificates verified, got %+v", res)
	}
	if math.Abs(res.MaxFlowValue-23.0) > 1e-9 || math.Abs(res.MinCutCapacity-23.0) > 1e-9 {
		t.Fatalf("expected max-flow = min-cut = 23.0, got flow=%g cut=%g", res.MaxFlowValue, res.MinCutCapacity)
	}
	if res.KonigBipartite == nil || !res.KonigBipartite.KonigDualityVerified || !res.KonigBipartite.AllEdgesCoveredVerified {
		t.Fatalf("expected König bipartite duality verified, got %+v", res.KonigBipartite)
	}

	// Verify unscaled and capacity-scaled Dinic agree identically
	reqUnscaled := req
	reqUnscaled.CapacityScaling = false
	resUnscaled, err := SolveMaxFlow(reqUnscaled)
	if err != nil {
		t.Fatalf("unscaled SolveMaxFlow failed: %v", err)
	}
	if math.Abs(resUnscaled.MaxFlowValue-res.MaxFlowValue) > 1e-11 {
		t.Fatalf("scaled vs unscaled mismatch: %g vs %g", res.MaxFlowValue, resUnscaled.MaxFlowValue)
	}
}
