package orlinscaling

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestRandomNetworksOrlinScalingExactMatchEdmondsKarp(t *testing.T) {
	rng := rand.New(rand.NewSource(582_2026))
	for trial := 0; trial < 250; trial++ {
		vCount := 5 + rng.Intn(14)
		eCount := vCount + rng.Intn(vCount*3)
		var arcs []DirectedArc
		for e := 0; e < eCount; e++ {
			u := rng.Intn(vCount)
			v := rng.Intn(vCount)
			if u == v {
				continue
			}
			capGbps := int64(1 + rng.Intn(500))
			arcs = append(arcs, DirectedArc{
				FromNode:     fmt.Sprintf("n%02d", u),
				ToNode:       fmt.Sprintf("n%02d", v),
				CapacityGbps: capGbps,
			})
		}
		if len(arcs) == 0 {
			continue
		}
		rep, err := CertifyOrlinScaling(OrlinScalingSpec{
			TopologyName:    fmt.Sprintf("rand-%d", trial),
			Preset:          "custom",
			SourceNode:      "n00",
			SinkNode:        fmt.Sprintf("n%02d", vCount-1),
			DemandFloorGbps: 1,
			DirectedArcs:    arcs,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.DeltaResidualOptimalityOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d invariant failure: %+v", trial, rep)
		}
	}
}

func TestPresetsWave90OrlinScaling(t *testing.T) {
	opt, err := CertifyOrlinScaling(PresetOrlinScalingSpec("orlin_abundant_arc_scaling_optimal", "opt-582"))
	if err != nil || !opt.GateOrlinScalingSafe || opt.Verdict != "OPTIMAL" || opt.PrimitiveOrdinal != 582 || opt.AbundantArcMerges == 0 {
		t.Fatalf("expected OPTIMAL with abundant-arc merges, got %+v err=%v", opt, err)
	}
	marg, err := CertifyOrlinScaling(PresetOrlinScalingSpec("orlin_abundant_arc_marginal_headroom", "marg-582"))
	if err != nil || !marg.GateOrlinScalingSafe || marg.Verdict != "MARGINAL_CUT_HEADROOM" {
		t.Fatalf("expected MARGINAL_CUT_HEADROOM, got %+v err=%v", marg, err)
	}
	choke, err := CertifyOrlinScaling(PresetOrlinScalingSpec("orlin_abundant_arc_cut_choke_breach", "choke-582"))
	if err != nil || choke.GateOrlinScalingSafe || choke.Verdict != "CUT_SATURATED_BREACH" {
		t.Fatalf("expected CUT_SATURATED_BREACH, got %+v err=%v", choke, err)
	}
}
