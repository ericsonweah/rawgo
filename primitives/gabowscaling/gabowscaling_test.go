package gabowscaling_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
)

func TestRandom250CapacitatedNetworksMatchEdmondsKarpAndPhaseBound(t *testing.T) {
	rng := rand.New(rand.NewSource(566_1985))
	for trial := 0; trial < 250; trial++ {
		n := 4 + rng.Intn(16)
		m := n + rng.Intn(n*4)
		g := gabowscaling.NewGraph(n)
		maxCapRange := int64(1 << uint(1+rng.Intn(18)))
		for e := 0; e < m; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			cap := rng.Int63n(maxCapRange + 1)
			if err := g.AddEdge(u, v, cap); err != nil {
				t.Fatalf("trial %d AddEdge: %v", trial, err)
			}
		}
		cert, err := g.MaxFlow(0, n-1)
		if err != nil {
			t.Fatalf("trial %d MaxFlow: %v", trial, err)
		}
		if !cert.EdmondsKarpExactMatchOK || !cert.MaxFlowEqualsMinCutOK || !cert.FlowConservationValidOK || !cert.PhaseAugmentAtMostEdgesAllOK {
			t.Fatalf("trial %d invariant failed: %+v", trial, cert)
		}
	}
}

func TestPresetsAndCertificates(t *testing.T) {
	opt, err := gabowscaling.CertifyGabowScaling(gabowscaling.PresetGabowScalingSpec("gabow_bit_scaling_optimal", "test-opt"))
	if err != nil || opt.Verdict != "PASS" || !opt.GateGabowScalingSafe || opt.PrimitiveOrdinal != 566 || opt.CertifiedMinCutGbps != 172 {
		t.Fatalf("unexpected optimal report: %+v err=%v", opt, err)
	}

	warn, err := gabowscaling.CertifyGabowScaling(gabowscaling.PresetGabowScalingSpec("warn_gabow_bit_scaling_margin", "test-warn"))
	if err != nil || warn.Verdict != "WARN_GABOWSCALING_BIT_MARGIN" || !warn.GateGabowScalingSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	choke, err := gabowscaling.CertifyGabowScaling(gabowscaling.PresetGabowScalingSpec("choke_gabow_bit_scaling_cut", "test-choke"))
	if err != nil || choke.Verdict != "BLOCK_GABOWSCALING_CHOKE_CUT" || choke.GateGabowScalingSafe {
		t.Fatalf("unexpected choke report: %+v err=%v", choke, err)
	}
}
