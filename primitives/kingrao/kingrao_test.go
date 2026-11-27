package kingrao_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/kingrao"
)

func TestKingRaoRandomTopologiesAgainstEdmondsKarp(t *testing.T) {
	if kingrao.PrimitiveOrdinal != 542 {
		t.Fatalf("expected ordinal 542, got %d", kingrao.PrimitiveOrdinal)
	}
	rng := rand.New(rand.NewSource(542_1994))
	for trial := 0; trial < 240; trial++ {
		vCnt := 5 + rng.Intn(14)
		eCnt := vCnt + rng.Intn(vCnt*3)
		arcs := make([]kingrao.DirectedArc, 0, eCnt)
		for e := 0; e < eCnt; e++ {
			u := rng.Intn(vCnt)
			v := rng.Intn(vCnt)
			if u == v {
				v = (u + 1) % vCnt
			}
			arcs = append(arcs, kingrao.DirectedArc{
				FromNode:     fmt.Sprintf("n%02d", u),
				ToNode:       fmt.Sprintf("n%02d", v),
				CapacityGbps: int64(1 + rng.Intn(85)),
			})
		}
		rep, err := kingrao.CertifyKingRao(kingrao.KingRaoSpec{
			TopologyName:     fmt.Sprintf("rand-%d", trial),
			Preset:           "custom",
			SourceNode:       "n00",
			SinkNode:         fmt.Sprintf("n%02d", vCnt-1),
			MinCutTargetGbps: 10,
			Arcs:             arcs,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d failed invariants: %+v", trial, rep)
		}
	}
}

func TestKingRaoPresets(t *testing.T) {
	for _, tc := range []struct {
		preset  string
		verdict string
		safe    bool
	}{
		{"designated_game_fabric_optimal", "PASS", true},
		{"warn_designated_edge_margin", "WARN_KINGRAO_CUT_MARGIN", false},
		{"choke_designated_fabric_cut", "BLOCK_KINGRAO_CHOKE_CUT", false},
	} {
		rep, err := kingrao.CertifyKingRao(kingrao.PresetKingRaoSpec(tc.preset, "kr-"+tc.preset))
		if err != nil {
			t.Fatalf("CertifyKingRao(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.verdict || rep.GateKingRaoSafe != tc.safe || !rep.EdmondsKarpExactMatchOK || !rep.MaxFlowEqualsMinCutOK {
			t.Fatalf("unexpected report for %s: %+v", tc.preset, rep)
		}
	}
}
