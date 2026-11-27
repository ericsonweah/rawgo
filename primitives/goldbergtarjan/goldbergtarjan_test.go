package goldbergtarjan_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
)

func TestGoldbergTarjanRandomDirectedNetworksDualityAndConservation(t *testing.T) {
	rng := rand.New(rand.NewSource(510_1988))
	for trial := 0; trial < 30; trial++ {
		n := 8 + (trial % 7)
		nodes := make([]string, n)
		for i := 0; i < n; i++ {
			nodes[i] = fmt.Sprintf("v-%d", i)
		}
		var arcs []goldbergtarjan.GoldbergTarjanArc
		for i := 0; i < n-1; i++ {
			arcs = append(arcs, goldbergtarjan.GoldbergTarjanArc{
				From:          nodes[i],
				To:            nodes[i+1],
				Capacity:      1 + rng.Intn(20),
				Bidirectional: rng.Intn(2) == 0,
			})
		}
		extra := n + rng.Intn(2*n)
		for e := 0; e < extra; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				continue
			}
			arcs = append(arcs, goldbergtarjan.GoldbergTarjanArc{
				From:          nodes[u],
				To:            nodes[v],
				Capacity:      1 + rng.Intn(30),
				Bidirectional: rng.Intn(3) == 0,
			})
		}
		rep, err := goldbergtarjan.CertifyGoldbergTarjan(goldbergtarjan.GoldbergTarjanSpec{
			TopologyName:   fmt.Sprintf("gt-rand-%02d", trial),
			Preset:         "custom",
			SourceNode:     nodes[0],
			SinkNode:       nodes[n-1],
			TargetFlowGbps: 1,
			Nodes:          nodes,
			Arcs:           arcs,
		})
		if err != nil {
			t.Fatalf("trial %d err: %v", trial, err)
		}
		if !rep.FlowConservationExactOK || !rep.MaxFlowMinCutStrongDualityOK || !rep.EdmondsKarpOracleExactOK {
			t.Fatalf("trial %d failed HLPP invariants: %+v", trial, rep)
		}
	}
}

func TestCertifyGoldbergTarjanPresets(t *testing.T) {
	okRep, err := goldbergtarjan.CertifyGoldbergTarjan(goldbergtarjan.PresetGoldbergTarjanSpec("certified_goldbergtarjan_hlpp_resilient", "gt-ok"))
	if err != nil || !okRep.GateGoldbergTarjanSafe || okRep.Verdict != "CERTIFIED_GOLDBERGTARJAN_HLPP_MAXFLOW" || okRep.PrimitiveOrdinal != 510 {
		t.Fatalf("unexpected ok report: %+v err=%v", okRep, err)
	}

	warnRep, err := goldbergtarjan.CertifyGoldbergTarjan(goldbergtarjan.PresetGoldbergTarjanSpec("elevated_goldbergtarjan_margin_warn", "gt-warn"))
	if err != nil || !warnRep.GateGoldbergTarjanSafe || warnRep.Verdict != "WARN_GOLDBERGTARJAN_FLOW_MARGIN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := goldbergtarjan.CertifyGoldbergTarjan(goldbergtarjan.PresetGoldbergTarjanSpec("degraded_goldbergtarjan_cut_choke", "gt-crit"))
	if err != nil || critRep.GateGoldbergTarjanSafe || critRep.Verdict != "CRITICAL_GOLDBERGTARJAN_CUT_CHOKE" {
		t.Fatalf("unexpected crit report: %+v err=%v", critRep, err)
	}
}
