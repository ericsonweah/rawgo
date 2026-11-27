package egraph

import "testing"

func TestOptimizeEdgeRoutingAndWAFPlan(t *testing.T) {
	wafRep, err := OptimizeEdgeRoutingAndWAFPlan(EdgeRoutingOptimizerSpec{
		Preset: "redundant_waf_regex_and_route_chain",
	})
	if err != nil {
		t.Fatalf("redundant_waf_regex_and_route_chain: %v", err)
	}
	if !wafRep.EquivalenceVerified || wafRep.Verdict != "OPTIMIZED_CONGRUENCE_VERIFIED" || wafRep.LatencyReductionPct < 45.0 {
		t.Fatalf("expected >=45%% latency reduction with verified congruence, got %+v", wafRep)
	}

	canRep, err := OptimizeEdgeRoutingAndWAFPlan(EdgeRoutingOptimizerSpec{
		Preset: "multi_region_header_canary_router",
	})
	if err != nil {
		t.Fatalf("multi_region_header_canary_router: %v", err)
	}
	if !canRep.EquivalenceVerified || canRep.LatencyReductionPct < 60.0 {
		t.Fatalf("expected >=60%% canary dispatch optimization, got %+v", canRep)
	}

	minRep, err := OptimizeEdgeRoutingAndWAFPlan(EdgeRoutingOptimizerSpec{
		Preset: "already_minimal_fastpath",
	})
	if err != nil {
		t.Fatalf("already_minimal_fastpath: %v", err)
	}
	if !minRep.EquivalenceVerified || minRep.Verdict != "ALREADY_CANONICAL_OPTIMAL" {
		t.Fatalf("expected ALREADY_CANONICAL_OPTIMAL, got %+v", minRep)
	}
}
