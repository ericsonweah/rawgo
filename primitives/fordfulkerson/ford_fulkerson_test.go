package fordfulkerson

import "testing"

func TestCertifyFordFulkersonScalingPresets(t *testing.T) {
	t.Run("certified_scaling_maxflow_surplus", func(t *testing.T) {
		spec := PresetFordFulkersonSpec("certified_scaling_maxflow_surplus", "prod-wan-scaling")
		rep, err := CertifyFordFulkersonScaling(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_SCALING_MAXFLOW_SURPLUS" || !rep.GateMaxFlowSafe {
			t.Fatalf("expected CERTIFIED_SCALING_MAXFLOW_SURPLUS, got %+v", rep)
		}
		if !rep.FlowConservationVerified || !rep.StrongMaxFlowMinCutVerified || !rep.CutSaturationVerified {
			t.Fatalf("expected conservation, max-flow=min-cut, and cut saturation verified: %+v", rep)
		}
	})

	t.Run("tight_mincut_headroom_warn", func(t *testing.T) {
		spec := PresetFordFulkersonSpec("tight_mincut_headroom_warn", "tight-wan-scaling")
		rep, err := CertifyFordFulkersonScaling(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_MINCUT_HEADROOM_TIGHT" || !rep.GateMaxFlowSafe {
			t.Fatalf("expected WARN_MINCUT_HEADROOM_TIGHT, got %+v", rep)
		}
	})

	t.Run("severed_cutset_deficit_breach", func(t *testing.T) {
		spec := PresetFordFulkersonSpec("severed_cutset_deficit_breach", "severed-wan-scaling")
		rep, err := CertifyFordFulkersonScaling(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_MINCUT_BOTTLENECK_DEFICIT" || rep.GateMaxFlowSafe {
			t.Fatalf("expected VIOLATED_MINCUT_BOTTLENECK_DEFICIT, got %+v", rep)
		}
	})

	t.Run("anti_zigzag_large_capacity_polynomial_bound", func(t *testing.T) {
		// Classical Ford-Fulkerson worst-case diamond (1_000_000_000 capacities + 1-unit bridge):
		// naive DFS FF takes 2_000_000_000 augmentations; Gabow Delta-scaling solves in <= 4 augmentations!
		spec := FordFulkersonSpec{
			NetworkName: "diamond-1e9-anti-zigzag",
			Preset:      "custom",
			Nodes:       []string{"s", "u", "v", "t"},
			SourceNode:  "s",
			SinkNode:    "t",
			Pipes: []CapacityPipe{
				{PipeLabel: "s_u", FromNode: "s", ToNode: "u", CapacityGbps: 1e9},
				{PipeLabel: "s_v", FromNode: "s", ToNode: "v", CapacityGbps: 1e9},
				{PipeLabel: "u_v_bridge", FromNode: "u", ToNode: "v", CapacityGbps: 1},
				{PipeLabel: "u_t", FromNode: "u", ToNode: "t", CapacityGbps: 1e9},
				{PipeLabel: "v_t", FromNode: "v", ToNode: "t", CapacityGbps: 1e9},
			},
			RequiredDemandGbps: 1.5e9,
		}
		rep, err := CertifyFordFulkersonScaling(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.MaxFlowGbps != 2e9 || rep.AugmentingPathsFound > 6 {
			t.Fatalf("expected exact 2e9 flow in <= 6 Delta-scaling paths, got flow=%v paths=%d", rep.MaxFlowGbps, rep.AugmentingPathsFound)
		}
	})
}
