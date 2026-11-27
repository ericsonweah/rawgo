package orlinmaxflow

import (
	"math/rand"
	"testing"
)

func TestRandomAndAbundantGraphsMatchEdmondsKarpAndConserveFlow(t *testing.T) {
	rng := rand.New(rand.NewSource(5382013))
	totalContractions := 0
	for trial := 0; trial < 220; trial++ {
		n := 6 + rng.Intn(16)
		m := n + rng.Intn(n*3)
		edges := make([][3]int64, 0, m+4)
		// Inject occasional high-capacity bidirectional abundant clusters
		if trial%3 == 0 && n >= 6 {
			edges = append(edges,
				[3]int64{1, 2, 5000},
				[3]int64{2, 1, 5000},
				[3]int64{2, 3, 5000},
				[3]int64{3, 2, 5000},
			)
		}
		for e := 0; e < m; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				continue
			}
			c := int64(1 + rng.Intn(80))
			edges = append(edges, [3]int64{int64(u), int64(v), c})
		}
		mf, mc, sideS, _, _, _, contr, _, consOK := SolveOrlinCompactScaling(n, 0, n-1, edges)
		ek := SolveEdmondsKarpOracle(n, 0, n-1, edges)
		totalContractions += contr
		if !consOK {
			t.Fatalf("trial %d: flow conservation failed", trial)
		}
		if mf != mc || mf != ek {
			t.Fatalf("trial %d: mf=%d mc=%d ek=%d", trial, mf, mc, ek)
		}
		if !sideS[0] || sideS[n-1] {
			t.Fatalf("trial %d: invalid s-t cut partition", trial)
		}
	}
	if totalContractions == 0 {
		t.Fatal("expected abundant-arc supernode contractions to trigger across abundant trials")
	}
}

func TestPresetsPassWarnAndChoke(t *testing.T) {
	pass, err := CertifyOrlinMaxFlow(PresetOrlinMaxFlowSpec("compact_abundant_fabric", "pass-538"))
	if err != nil || pass.Verdict != "PASS" || !pass.GateOrlinMaxFlowSafe || pass.PrimitiveOrdinal != 538 || pass.CertifiedMinCutGbps != 130 || pass.SupernodeContractionsCount == 0 {
		t.Fatalf("unexpected pass report: %+v err=%v", pass, err)
	}
	warn, err := CertifyOrlinMaxFlow(PresetOrlinMaxFlowSpec("warn_compact_edge_margin", "warn-538"))
	if err != nil || warn.Verdict != "WARN_ORLINMAXFLOW_FABRIC_MARGIN" || !warn.GateOrlinMaxFlowSafe || warn.CertifiedMinCutGbps != 96 {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	choke, err := CertifyOrlinMaxFlow(PresetOrlinMaxFlowSpec("choke_compact_fabric_cut", "choke-538"))
	if err != nil || choke.Verdict != "BLOCK_ORLINMAXFLOW_FABRIC_CHOKE" || choke.GateOrlinMaxFlowSafe || choke.CertifiedMinCutGbps != 54 {
		t.Fatalf("unexpected choke report: %+v err=%v", choke, err)
	}
}
