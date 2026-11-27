package haoorlin

import (
	"math/rand"
	"testing"
)

func TestHaoOrlinPresetsAndRandomDirectedDigraphOracle(t *testing.T) {
	t.Parallel()

	cases := []struct {
		preset      string
		wantVerdict string
		wantSafe    bool
	}{
		{"certified_haoorlin_dircut_resilient", "CERTIFIED_HAOORLIN_DIRECTED_MINCUT", true},
		{"elevated_haoorlin_asymmetric_warn", "WARN_HAOORLIN_ASYMMETRIC_MARGIN", true},
		{"degraded_haoorlin_bottleneck", "CRITICAL_HAOORLIN_DIRECTED_BOTTLENECK", false},
	}

	for _, tc := range cases {
		rep, err := CertifyHaoOrlin(PresetHaoOrlinSpec(tc.preset, "test-"+tc.preset))
		if err != nil {
			t.Fatalf("CertifyHaoOrlin(%s): %v", tc.preset, err)
		}
		if rep.Verdict != tc.wantVerdict || rep.GateHaoOrlinSafe != tc.wantSafe {
			t.Fatalf("preset %s: got verdict=%s safe=%v (lambda=%d hop=%d), want verdict=%s safe=%v",
				tc.preset, rep.Verdict, rep.GateHaoOrlinSafe, rep.GlobalDirMinCutLambda, rep.MaxShortestDirectedHopMS, tc.wantVerdict, tc.wantSafe)
		}
		if !rep.Rooted2NMinus2CompletenessOK || !rep.WitnessCutSumMatchesFlowOK || !rep.EdmondsKarpOracleExactOK {
			t.Fatalf("preset %s failed Hao-Orlin invariants: %+v", tc.preset, rep)
		}
		if tc.preset == "degraded_haoorlin_bottleneck" {
			if rep.GlobalDirMinCutLambda != 1 || rep.UndirectedSumAtWitnessCut < 8 {
				t.Fatalf("expected asymmetric bottleneck lambda_dir=1 with undirected sum >= 8, got lambda=%d sum=%d",
					rep.GlobalDirMinCutLambda, rep.UndirectedSumAtWitnessCut)
			}
		}
	}

	// Deterministic randomized stress: 80 asymmetric digraphs on 4..9 vertices cross-checked against Edmonds-Karp
	rng := rand.New(rand.NewSource(497_2026))
	for trial := 0; trial < 80; trial++ {
		vCnt := 4 + rng.Intn(6)
		nodes := make([]string, vCnt)
		for i := 0; i < vCnt; i++ {
			nodes[i] = string(rune('A' + i))
		}
		var arcs []DirectedArc
		for i := 0; i < vCnt; i++ {
			for j := 0; j < vCnt; j++ {
				if i != j && rng.Float64() < 0.45 {
					arcs = append(arcs, DirectedArc{
						From:      nodes[i],
						To:        nodes[j],
						Capacity:  1 + rng.Intn(9),
						LatencyMS: 5 + rng.Intn(20),
					})
				}
			}
		}
		rep, err := CertifyHaoOrlin(HaoOrlinSpec{
			TopologyName:    "rand-digraph",
			Preset:          "custom",
			Nodes:           nodes,
			Arcs:            arcs,
			TargetDirLambda: 2,
			WarnHopMS:       50,
			MaxHopMSCap:     120,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.Rooted2NMinus2CompletenessOK || !rep.WitnessCutSumMatchesFlowOK || !rep.EdmondsKarpOracleExactOK {
			t.Fatalf("trial %d invariant failure: %+v", trial, rep)
		}
	}
}
