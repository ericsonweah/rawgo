package cheriyanflow_test

import (
	"fmt"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
)

func TestCheriyanFlowRandomNetworksAndPresets(t *testing.T) {
	if cheriyanflow.PrimitiveOrdinal != 558 {
		t.Fatalf("expected PrimitiveOrdinal=558, got %d", cheriyanflow.PrimitiveOrdinal)
	}

	state := uint64(0xC4E217A9F108558)
	nextRand := func() uint64 {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		return state
	}

	for trial := 0; trial < 250; trial++ {
		vCnt := 5 + int(nextRand()%10)
		var arcs []cheriyanflow.DirectedArc
		for u := 0; u < vCnt; u++ {
			for v := 0; v < vCnt; v++ {
				if u == v {
					continue
				}
				if nextRand()%100 < 38 {
					capGbps := int64(1 + nextRand()%45)
					arcs = append(arcs, cheriyanflow.DirectedArc{
						FromNode:     fmt.Sprintf("n%02d", u),
						ToNode:       fmt.Sprintf("n%02d", v),
						CapacityGbps: capGbps,
					})
				}
			}
		}
		if len(arcs) == 0 {
			arcs = append(arcs, cheriyanflow.DirectedArc{FromNode: "n00", ToNode: fmt.Sprintf("n%02d", vCnt-1), CapacityGbps: 15})
		}
		rep, err := cheriyanflow.CertifyCheriyanFlow(cheriyanflow.CheriyanFlowSpec{
			TopologyName:     fmt.Sprintf("rand-%03d", trial),
			Preset:           "random_trial",
			SourceNode:       "n00",
			SinkNode:         fmt.Sprintf("n%02d", vCnt-1),
			MinCutTargetGbps: 1,
			Arcs:             arcs,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.CheriyanSubcubicBoundOK || !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d invariant failure: %+v", trial, rep)
		}
	}

	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"cheriyan_highest_label_optimal", "PASS", true},
		{"warn_cheriyan_gap_margin", "WARN_CHERIYANFLOW_GAP_MARGIN", true},
		{"choke_cheriyan_mincut_breach", "BLOCK_CHERIYANFLOW_CHOKE_CUT", false},
	} {
		rep, err := cheriyanflow.CertifyCheriyanFlow(cheriyanflow.PresetCheriyanFlowSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("CertifyCheriyanFlow(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateCheriyanFlowSafe != tc.safe || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("unexpected preset %s report: %+v", tc.preset, rep)
		}
	}
}
