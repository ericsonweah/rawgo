package kargerstein

import (
	"fmt"
	"testing"
)

func TestKargerSteinRandomBarbellsCyclesAndCactusVsEdmondsKarp(t *testing.T) {
	// 1. Cycle C_10 where every pair of edges forms a minimum cut of capacity 2 (C(10,2) = 45 distinct min-cuts!).
	cycleNodes := make([]string, 10)
	cycleEdges := make([]KargerSteinEdge, 10)
	for i := 0; i < 10; i++ {
		cycleNodes[i] = fmt.Sprintf("c-%d", i)
	}
	for i := 0; i < 10; i++ {
		cycleEdges[i] = KargerSteinEdge{
			From:     cycleNodes[i],
			To:       cycleNodes[(i+1)%10],
			Capacity: 1,
			HopMS:    3,
		}
	}
	cRep, err := CertifyKargerStein(KargerSteinSpec{
		TopologyName:  "cycle-10-cactus",
		Preset:        "custom",
		TargetLambda:  2,
		BoostedTrials: 12,
		Seed:          42,
		Nodes:         cycleNodes,
		Edges:         cycleEdges,
	})
	if err != nil {
		t.Fatalf("CertifyKargerStein(cycle-10): %v", err)
	}
	if cRep.GlobalMinCutLambda != 2 || cRep.DeterministicOracleLambda != 2 || !cRep.EdmondsKarpOracleExactOK || cRep.DistinctMinCutsEnumerated < 5 {
		t.Fatalf("unexpected cycle-10 report: %+v", cRep)
	}

	// 2. 25 deterministic random weighted multigraphs (n = 8..14) cross-checked against Edmonds-Karp.
	rng := &splitMix64{state: 0x123456789abcdef0}
	for gIdx := 0; gIdx < 25; gIdx++ {
		n := 8 + int(rng.int64n(7))
		nodes := make([]string, n)
		for i := 0; i < n; i++ {
			nodes[i] = fmt.Sprintf("v-%d", i)
		}
		var edges []KargerSteinEdge
		// Ring backbone + random chords + adversarial light cut
		for i := 0; i < n; i++ {
			capW := 1 + int(rng.int64n(9))
			edges = append(edges, KargerSteinEdge{
				From:     nodes[i],
				To:       nodes[(i+1)%n],
				Capacity: capW,
				HopMS:    5,
			})
		}
		for extra := 0; extra < n*2; extra++ {
			u := int(rng.int64n(int64(n)))
			v := int(rng.int64n(int64(n)))
			if u != v {
				edges = append(edges, KargerSteinEdge{
					From:     nodes[u],
					To:       nodes[v],
					Capacity: 1 + int(rng.int64n(12)),
					HopMS:    4,
				})
			}
		}

		rep, err := CertifyKargerStein(KargerSteinSpec{
			TopologyName:  fmt.Sprintf("rand-mesh-%02d", gIdx),
			Preset:        "custom",
			TargetLambda:  1,
			BoostedTrials: 10,
			Seed:          uint64(1000 + gIdx),
			Nodes:         nodes,
			Edges:         edges,
		})
		if err != nil {
			t.Fatalf("graph %d failed: %v", gIdx, err)
		}
		if !rep.SqrtTwoSplitThresholdOK || !rep.WitnessCutCapacityExactOK || !rep.EdmondsKarpOracleExactOK {
			t.Fatalf("graph %d invariant failure: %+v", gIdx, rep)
		}
	}
}

func TestCertifyKargerSteinPresets(t *testing.T) {
	okRep, err := CertifyKargerStein(PresetKargerSteinSpec("certified_kargerstein_fastcut_resilient", "ks-mesh-01"))
	if err != nil {
		t.Fatalf("resilient preset: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_KARGERSTEIN_FASTCUT_MINCUT" || !okRep.GateKargerSteinSafe || okRep.PrimitiveOrdinal != 502 {
		t.Fatalf("unexpected resilient report: %+v", okRep)
	}

	warnRep, err := CertifyKargerStein(PresetKargerSteinSpec("elevated_kargerstein_margin_warn", "ks-mesh-warn"))
	if err != nil || warnRep.Verdict != "WARN_KARGERSTEIN_CUT_MARGIN" || !warnRep.GateKargerSteinSafe || warnRep.GlobalMinCutLambda != 10 {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	critRep, err := CertifyKargerStein(PresetKargerSteinSpec("degraded_kargerstein_bridge_choke", "ks-mesh-crit"))
	if err != nil || critRep.Verdict != "CRITICAL_KARGERSTEIN_CUT_BOTTLENECK" || critRep.GateKargerSteinSafe || critRep.GlobalMinCutLambda != 2 {
		t.Fatalf("unexpected critical report: %+v err=%v", critRep, err)
	}
}
