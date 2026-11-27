package goldbergblocking_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
)

func TestRandomCapacitatedNetworksMatchEdmondsKarp(t *testing.T) {
	rng := rand.New(rand.NewSource(88574))
	for trial := 0; trial < 250; trial++ {
		vCnt := 4 + rng.Intn(11)
		eCnt := vCnt + rng.Intn(vCnt*3)
		arcs := make([]goldbergblocking.DirectedArc, 0, eCnt)
		for e := 0; e < eCnt; e++ {
			u := rng.Intn(vCnt)
			v := rng.Intn(vCnt)
			if u == v {
				v = (u + 1) % vCnt
			}
			capGbps := int64(1 + rng.Intn(160))
			arcs = append(arcs, goldbergblocking.DirectedArc{
				FromNode:     fmt.Sprintf("n%02d", u),
				ToNode:       fmt.Sprintf("n%02d", v),
				CapacityGbps: capGbps,
			})
		}
		rep, err := goldbergblocking.CertifyGoldbergBlocking(goldbergblocking.GoldbergBlockingSpec{
			TopologyName:    fmt.Sprintf("rand-%03d", trial),
			Preset:          "custom",
			SourceNode:      "n00",
			SinkNode:        fmt.Sprintf("n%02d", vCnt-1),
			DemandFloorGbps: 10,
			DirectedArcs:    arcs,
		})
		if err != nil {
			t.Fatalf("trial %d unexpected error: %v", trial, err)
		}
		if !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.BinaryLengthInvariantsAllOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d failed Goldberg-Rao invariants: %+v", trial, rep)
		}
	}
}

func TestPresetsAndOrdinal(t *testing.T) {
	opt, err := goldbergblocking.CertifyGoldbergBlocking(
		goldbergblocking.PresetGoldbergBlockingSpec("goldberg_rao_binary_blocking_optimal", "opt"),
	)
	if err != nil || opt.Verdict != "PASS" || !opt.GateGoldbergBlockingSafe || opt.PrimitiveOrdinal != 574 || opt.ContractedZeroLengthSCCs < 1 {
		t.Fatalf("optimal preset failed: %+v err=%v", opt, err)
	}

	warn, err := goldbergblocking.CertifyGoldbergBlocking(
		goldbergblocking.PresetGoldbergBlockingSpec("warn_goldberg_blocking_margin", "warn"),
	)
	if err != nil || warn.Verdict != "WARN_GOLDBERGBLOCKING_BINARY_MARGIN" || warn.GateGoldbergBlockingSafe {
		t.Fatalf("warn preset failed: %+v err=%v", warn, err)
	}

	choke, err := goldbergblocking.CertifyGoldbergBlocking(
		goldbergblocking.PresetGoldbergBlockingSpec("choke_goldberg_blocking_cut_breach", "choke"),
	)
	if err != nil || choke.Verdict != "BLOCK_GOLDBERGBLOCKING_CHOKE_CUT" || choke.GateGoldbergBlockingSafe {
		t.Fatalf("choke preset failed: %+v err=%v", choke, err)
	}
}
