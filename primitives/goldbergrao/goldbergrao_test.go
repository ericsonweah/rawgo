package goldbergrao

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestGoldbergRao530thMilestoneCrossCheckedAgainstEdmondsKarpAcross35RandomGraphs(t *testing.T) {
	rng := rand.New(rand.NewSource(5301998))
	for trial := 0; trial < 35; trial++ {
		n := 6 + rng.Intn(8) // 6..13 vertices
		srcName := "node-00"
		sinkName := fmt.Sprintf("node-%02d", n-1)

		var links []DirectedTrunkLink
		edgeCount := 2*n + rng.Intn(3*n)
		for e := 0; e < edgeCount; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				v = (u + 1) % n
			}
			// Mix large backbone capacities (1..500) and tight bottleneck capacities (1..15)
			capVal := 1 + rng.Intn(15)
			if e%3 == 0 {
				capVal = 50 + rng.Intn(450)
			}
			links = append(links, DirectedTrunkLink{
				FromNode:     fmt.Sprintf("node-%02d", u),
				ToNode:       fmt.Sprintf("node-%02d", v),
				CapacityGbps: capVal,
			})
		}
		// Ensure at least one s->...->t path
		for i := 0; i < n-1; i++ {
			links = append(links, DirectedTrunkLink{
				FromNode:     fmt.Sprintf("node-%02d", i),
				ToNode:       fmt.Sprintf("node-%02d", i+1),
				CapacityGbps: 5 + rng.Intn(40),
			})
		}

		rep, err := CertifyGoldbergRao(GoldbergRaoSpec{
			TopologyName:     fmt.Sprintf("rand-530-%02d", trial),
			Preset:           "random_trial",
			SourceNode:       srcName,
			SinkNode:         sinkName,
			Links:            links,
			MinCutTargetGbps: 50,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyGoldbergRao failed: %v", trial, err)
		}
		if !rep.MaxFlowEqualsMinCutOK || !rep.FlowConservationValidOK || !rep.EdmondsKarpExactMatchOK {
			t.Fatalf("trial %d invariant failed: grFlow=%d minCut=%d ekFlow=%d mfmc=%v cons=%v ek=%v",
				trial, rep.GoldbergRaoMaxFlowGbps, rep.GoldbergRaoMinCutGbps, rep.EdmondsKarpOracleFlowGbps,
				rep.MaxFlowEqualsMinCutOK, rep.FlowConservationValidOK, rep.EdmondsKarpExactMatchOK)
		}
	}
}

func TestGoldbergRaoPresetsAndDeterminism(t *testing.T) {
	passSpec := PresetGoldbergRaoSpec("resilient_binary_blocking_trunk", "gr-530-pass")
	passRep, err := CertifyGoldbergRao(passSpec)
	if err != nil {
		t.Fatalf("CertifyGoldbergRao(pass): %v", err)
	}
	if passRep.PrimitiveOrdinal != 530 || passRep.Verdict != "PASS" || !passRep.GateGoldbergRaoSafe || passRep.GoldbergRaoMinCutGbps != 150 {
		t.Fatalf("unexpected 530th milestone report: %+v", passRep)
	}
	passRep2, _ := CertifyGoldbergRao(passSpec)
	if passRep.ProofDigestSHA256 != passRep2.ProofDigestSHA256 {
		t.Fatalf("non-deterministic digest: %s vs %s", passRep.ProofDigestSHA256, passRep2.ProofDigestSHA256)
	}

	warnRep, err := CertifyGoldbergRao(PresetGoldbergRaoSpec("warn_binary_trunk_margin", "gr-530-warn"))
	if err != nil || warnRep.Verdict != "WARN_GOLDBERGRAO_TRUNK_MARGIN" || !warnRep.GateGoldbergRaoSafe {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	chokeRep, err := CertifyGoldbergRao(PresetGoldbergRaoSpec("choke_trunk_cut_breach", "gr-530-choke"))
	if err != nil || chokeRep.Verdict != "BLOCK_GOLDBERGRAO_TRUNK_CHOKE" || chokeRep.GateGoldbergRaoSafe || chokeRep.GoldbergRaoMinCutGbps != 35 {
		t.Fatalf("unexpected choke report: %+v err=%v", chokeRep, err)
	}
}
