package sleatortarjanflow

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestRandomNetworksExactParityWithEdmondsKarp(t *testing.T) {
	rng := rand.New(rand.NewSource(570_1983))
	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.Intn(14)
		var arcs []DirectedArc
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if i == j {
					continue
				}
				if rng.Float64() < 0.34 {
					capVal := int64(1 + rng.Intn(95))
					arcs = append(arcs, DirectedArc{
						FromNode:     fmt.Sprintf("v%02d", i),
						ToNode:       fmt.Sprintf("v%02d", j),
						CapacityGbps: capVal,
					})
				}
			}
		}
		if len(arcs) == 0 {
			arcs = append(arcs, DirectedArc{FromNode: "v00", ToNode: fmt.Sprintf("v%02d", n-1), CapacityGbps: 25})
		}

		rep, err := CertifySleatorTarjanFlow(SleatorTarjanFlowSpec{
			TopologyName:    fmt.Sprintf("rand-570-%d", trial),
			Preset:          "random_trial",
			SourceNode:      "v00",
			SinkNode:        fmt.Sprintf("v%02d", n-1),
			DemandFloorGbps: 10,
			DirectedArcs:    arcs,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.DynamicTreeInvariantsAllOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d violated dynamic-tree / max-flow / min-cut invariant: %+v", trial, rep)
		}
	}
}

func TestWave87Milestone570Presets(t *testing.T) {
	opt, err := CertifyIngressDynamicTree("sleator_tarjan_dynamic_tree_optimal")
	if err != nil {
		t.Fatalf("optimal preset: %v", err)
	}
	if opt.PrimitiveOrdinal != 570 || !opt.GateSleatorTarjanSafe || opt.Verdict != "PASS" || opt.CertifiedMinCutGbps < opt.DemandFloorGbps {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warn, err := CertifyIngressDynamicTree("warn_sleator_tarjan_tree_margin")
	if err != nil || warn.GateSleatorTarjanSafe || warn.Verdict != "WARN_SLEATORTARJAN_TREE_MARGIN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	choke, err := CertifyIngressDynamicTree("choke_sleator_tarjan_cut_breach")
	if err != nil || choke.GateSleatorTarjanSafe || choke.Verdict != "BLOCK_SLEATORTARJAN_CHOKE_CUT" {
		t.Fatalf("unexpected choke report: %+v err=%v", choke, err)
	}
}
