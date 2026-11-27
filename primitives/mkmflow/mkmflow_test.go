package mkmflow_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mkmflow"
)

func TestMKMFlow550thMilestoneAgainstEdmondsKarp(t *testing.T) {
	if mkmflow.PrimitiveOrdinal != 550 {
		t.Fatalf("expected 550th Milestone ordinal, got %d", mkmflow.PrimitiveOrdinal)
	}
	rng := rand.New(rand.NewSource(5502026))
	for trial := 0; trial < 240; trial++ {
		vCnt := 5 + rng.Intn(10)
		var arcs []mkmflow.DirectedArc
		for u := 0; u < vCnt; u++ {
			for v := 0; v < vCnt; v++ {
				if u == v {
					continue
				}
				if rng.Float64() < 0.38 {
					arcs = append(arcs, mkmflow.DirectedArc{
						FromNode:     fmt.Sprintf("n%02d", u),
						ToNode:       fmt.Sprintf("n%02d", v),
						CapacityGbps: int64(1 + rng.Intn(95)),
					})
				}
			}
		}
		if len(arcs) == 0 {
			arcs = append(arcs, mkmflow.DirectedArc{FromNode: "n00", ToNode: fmt.Sprintf("n%02d", vCnt-1), CapacityGbps: 25})
		}
		rep, err := mkmflow.CertifyMKMFlow(mkmflow.MKMFlowSpec{
			TopologyName:     fmt.Sprintf("rand-%d", trial),
			Preset:           "custom",
			SourceNode:       "n00",
			SinkNode:         fmt.Sprintf("n%02d", vCnt-1),
			MinCutTargetGbps: 1,
			Arcs:             arcs,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyMKMFlow error: %v", trial, err)
		}
		if !rep.IsMilestone550 || !rep.CubicPhaseBoundOK || !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d invariant failure: %+v", trial, rep)
		}
	}
}

func TestMKMFlowPresets(t *testing.T) {
	opt, err := mkmflow.CertifyMKMFlow(mkmflow.PresetMKMFlowSpec("mkm_potential_fabric_optimal", "opt-550"))
	if err != nil || !opt.GateMKMFlowSafe || opt.Verdict != "PASS" || !opt.IsMilestone550 || opt.PrimitiveOrdinal != 550 {
		t.Fatalf("optimal preset failed: %+v err=%v", opt, err)
	}
	warn, err := mkmflow.CertifyMKMFlow(mkmflow.PresetMKMFlowSpec("warn_mkm_potential_margin", "warn-550"))
	if err != nil || warn.GateMKMFlowSafe || warn.Verdict != "WARN_MKMFLOW_CUT_MARGIN" {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}
	choke, err := mkmflow.CertifyMKMFlow(mkmflow.PresetMKMFlowSpec("choke_mkm_potential_cut", "choke-550"))
	if err != nil || choke.GateMKMFlowSafe || choke.Verdict != "BLOCK_MKMFLOW_CHOKE_CUT" {
		t.Fatalf("choke preset failed: %+v err=%v", choke, err)
	}
}
