package karzanovflow_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
)

func TestKarzanovFlowAgainstEdmondsKarpRandomGraphs(t *testing.T) {
	rng := rand.New(rand.NewSource(554_1974))
	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.Intn(14)
		var arcs []karzanovflow.DirectedArc
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if i == j {
					continue
				}
				if rng.Float64() < 0.36 {
					arcs = append(arcs, karzanovflow.DirectedArc{
						FromNode:     fmt.Sprintf("v%02d", i),
						ToNode:       fmt.Sprintf("v%02d", j),
						CapacityGbps: int64(1 + rng.Intn(90)),
					})
				}
			}
		}
		if len(arcs) == 0 {
			arcs = append(arcs, karzanovflow.DirectedArc{FromNode: "v00", ToNode: fmt.Sprintf("v%02d", n-1), CapacityGbps: 25})
		}
		rep, err := karzanovflow.CertifyKarzanovFlow(karzanovflow.KarzanovFlowSpec{
			TopologyName:     fmt.Sprintf("trial-%d", trial),
			Preset:           "custom",
			SourceNode:       "v00",
			SinkNode:         fmt.Sprintf("v%02d", n-1),
			MinCutTargetGbps: 1,
			Arcs:             arcs,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.CubicWaveBoundOK || !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d invariant failed: %+v", trial, rep)
		}
	}
}

func TestKarzanovFlowPresets(t *testing.T) {
	opt, err := karzanovflow.CertifyKarzanovFlow(karzanovflow.PresetKarzanovFlowSpec("karzanov_wave_fabric_optimal", "test-opt"))
	if err != nil || !opt.GateKarzanovFlowSafe || opt.Verdict != "PASS" || opt.PrimitiveOrdinal != 554 {
		t.Fatalf("optimal preset failed: %+v err=%v", opt, err)
	}
	warn, err := karzanovflow.CertifyKarzanovFlow(karzanovflow.PresetKarzanovFlowSpec("warn_karzanov_wave_margin", "test-warn"))
	if err != nil || warn.GateKarzanovFlowSafe || warn.Verdict != "WARN_KARZANOVFLOW_CUT_MARGIN" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	choke, err := karzanovflow.CertifyKarzanovFlow(karzanovflow.PresetKarzanovFlowSpec("choke_karzanov_wave_cut", "test-choke"))
	if err != nil || choke.GateKarzanovFlowSafe || choke.Verdict != "BLOCK_KARZANOVFLOW_CHOKE_CUT" {
		t.Fatalf("choke preset failed: %+v err=%v", choke, err)
	}
}
