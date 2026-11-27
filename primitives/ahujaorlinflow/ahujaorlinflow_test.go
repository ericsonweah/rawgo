package ahujaorlinflow_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
)

func TestRandomCapacitatedNetworksMatchEdmondsKarp(t *testing.T) {
	rng := rand.New(rand.NewSource(562085))
	for trial := 0; trial < 250; trial++ {
		n := 4 + rng.Intn(16)
		g := ahujaorlinflow.NewGraph(n)
		edgeCount := n*2 + rng.Intn(n*3)
		maxCap := int64(1 << uint(2+rng.Intn(14)))
		for e := 0; e < edgeCount; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				continue
			}
			capVal := int64(1 + rng.Int63n(maxCap))
			if err := g.AddEdge(u, v, capVal); err != nil {
				t.Fatalf("AddEdge: %v", err)
			}
		}
		cert, err := g.MaxFlow(0, n-1)
		if err != nil {
			t.Fatalf("trial %d MaxFlow: %v", trial, err)
		}
		if !cert.EdmondsKarpExactMatchOK || !cert.MaxFlowEqualsMinCutOK || !cert.FlowConservationValidOK || !cert.ExcessInvariantAllOK || !cert.LargeNonsatPushAllOK || !cert.ScalingBoundOK {
			t.Fatalf("trial %d invariant failure: %+v", trial, cert)
		}
	}
}

func TestPresetsAndVerdicts(t *testing.T) {
	opt, err := ahujaorlinflow.CertifyAhujaOrlinFlow(ahujaorlinflow.PresetAhujaOrlinFlowSpec("ahuja_orlin_excess_scaling_optimal", "opt-562"))
	if err != nil || opt.Verdict != "PASS" || !opt.GateAhujaOrlinFlowSafe || opt.PrimitiveOrdinal != 562 || opt.CertifiedMinCutGbps != 164 {
		t.Fatalf("unexpected opt report: %+v err=%v", opt, err)
	}
	warn, err := ahujaorlinflow.CertifyAhujaOrlinFlow(ahujaorlinflow.PresetAhujaOrlinFlowSpec("warn_ahuja_orlin_scaling_margin", "warn-562"))
	if err != nil || warn.Verdict != "WARN_AHUJAORLINFLOW_SCALING_MARGIN" || !warn.GateAhujaOrlinFlowSafe || warn.CertifiedMinCutGbps != 100 {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	choke, err := ahujaorlinflow.CertifyAhujaOrlinFlow(ahujaorlinflow.PresetAhujaOrlinFlowSpec("choke_ahuja_orlin_mincut_breach", "choke-562"))
	if err != nil || choke.Verdict != "BLOCK_AHUJAORLINFLOW_CHOKE_CUT" || choke.GateAhujaOrlinFlowSafe || choke.CertifiedMinCutGbps != 36 {
		t.Fatalf("unexpected choke report: %+v err=%v", choke, err)
	}
}
