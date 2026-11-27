package cherkasskyblocking

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestRandomNetworksExactMatchEdmondsKarpAndGapHeuristic(t *testing.T) {
	rng := rand.New(rand.NewSource(578_2026))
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
			capGbps := int64(1 + rng.Intn(95))
			arcs = append(arcs, DirectedArc{
				FromNode:     fmt.Sprintf("n%02d", u),
				ToNode:       fmt.Sprintf("n%02d", v),
				CapacityGbps: capGbps,
			})
		}
		if len(arcs) == 0 {
			continue
		}
		rep, err := CertifyCherkasskyBlocking(CherkasskyBlockingSpec{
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
		if !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.ValidDistanceLabelingAllOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d invariant failure: %+v", trial, rep)
		}
	}
}

func TestPresetsWave89CherkasskyBlocking(t *testing.T) {
	opt, err := CertifyCherkasskyBlocking(PresetCherkasskyBlockingSpec("cherkassky_goldberg_push_relabel_optimal", "opt-578"))
	if err != nil || !opt.GateCherkasskyBlockingSafe || opt.Verdict != "OPTIMAL" || opt.PrimitiveOrdinal != 578 || opt.GapEvictedVertices == 0 {
		t.Fatalf("expected OPTIMAL with non-zero gap evictions on dead_island, got %+v err=%v", opt, err)
	}
	marg, err := CertifyCherkasskyBlocking(PresetCherkasskyBlockingSpec("cherkassky_goldberg_marginal_headroom_drift", "marg-578"))
	if err != nil || !marg.GateCherkasskyBlockingSafe || marg.Verdict != "MARGINAL_CUT_HEADROOM" {
		t.Fatalf("expected MARGINAL_CUT_HEADROOM, got %+v err=%v", marg, err)
	}
	breach, err := CertifyCherkasskyBlocking(PresetCherkasskyBlockingSpec("cherkassky_goldberg_cut_saturation_breach", "breach-578"))
	if err != nil || breach.GateCherkasskyBlockingSafe || breach.Verdict != "CUT_SATURATED_BREACH" {
		t.Fatalf("expected CUT_SATURATED_BREACH, got %+v err=%v", breach, err)
	}
}
