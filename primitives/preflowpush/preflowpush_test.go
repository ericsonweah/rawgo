package preflowpush_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/preflowpush"
)

func TestPreflowPushExcessScalingAgainstEdmondsKarp(t *testing.T) {
	if preflowpush.PrimitiveOrdinal != 546 {
		t.Fatalf("expected ordinal 546, got %d", preflowpush.PrimitiveOrdinal)
	}
	rng := rand.New(rand.NewSource(546_1989))
	for trial := 0; trial < 250; trial++ {
		vCnt := 5 + rng.Intn(13)
		eCnt := vCnt + rng.Intn(vCnt*3)
		arcs := make([]preflowpush.DirectedArc, 0, eCnt)
		for e := 0; e < eCnt; e++ {
			u := rng.Intn(vCnt)
			v := rng.Intn(vCnt)
			if u == v {
				v = (u + 1) % vCnt
			}
			arcs = append(arcs, preflowpush.DirectedArc{
				FromNode:     fmt.Sprintf("v%02d", u),
				ToNode:       fmt.Sprintf("v%02d", v),
				CapacityGbps: int64(1 + rng.Intn(120)),
			})
		}
		rep, err := preflowpush.CertifyPreflowPush(preflowpush.PreflowPushSpec{
			TopologyName:     fmt.Sprintf("rand-%d", trial),
			Preset:           "custom",
			SourceNode:       "v00",
			SinkNode:         fmt.Sprintf("v%02d", vCnt-1),
			MinCutTargetGbps: 10,
			Arcs:             arcs,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.ExcessScalingBoundOK || !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d violated Ahuja-Orlin invariants: %+v", trial, rep)
		}
	}
}

func TestPreflowPushPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"excess_scaling_fabric_optimal", "PASS", true},
		{"warn_excess_scaling_margin", "WARN_PREFLOWPUSH_CUT_MARGIN", false},
		{"choke_excess_scaling_cut", "BLOCK_PREFLOWPUSH_CHOKE_CUT", false},
	} {
		rep, err := preflowpush.CertifyPreflowPush(preflowpush.PresetPreflowPushSpec(tc.preset, "pfp-"+tc.preset))
		if err != nil || rep.Verdict != tc.verdict || rep.GatePreflowPushSafe != tc.safe || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("unexpected report for %s: %+v err=%v", tc.preset, rep, err)
		}
	}
}
