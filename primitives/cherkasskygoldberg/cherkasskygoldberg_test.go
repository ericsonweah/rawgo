package cherkasskygoldberg

import (
	"math/rand"
	"testing"
)

func TestRandomCapacitatedGraphsMatchEdmondsKarpAndConserveFlow(t *testing.T) {
	rng := rand.New(rand.NewSource(5341997))
	for trial := 0; trial < 250; trial++ {
		n := 6 + rng.Intn(22)
		m := n + rng.Intn(n*3)
		edges := make([][3]int64, 0, m)
		for e := 0; e < m; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				continue
			}
			capGbps := int64(1 + rng.Intn(95))
			edges = append(edges, [3]int64{int64(u), int64(v), capGbps})
		}
		mf, mc, sideS, _, _, _, _, glob, _, _, consOK := SolveHighestLabelPushRelabel(n, 0, n-1, edges)
		ek := SolveEdmondsKarpOracle(n, 0, n-1, edges)
		if !consOK {
			t.Fatalf("trial %d: internal flow conservation failed", trial)
		}
		if mf != mc || mf != ek {
			t.Fatalf("trial %d: mf=%d mc=%d ek=%d mismatch", trial, mf, mc, ek)
		}
		if !sideS[0] || sideS[n-1] {
			t.Fatalf("trial %d: invalid cut endpoints sideS[0]=%v sideS[n-1]=%v", trial, sideS[0], sideS[n-1])
		}
		if glob < 1 {
			t.Fatalf("trial %d: expected global relabeling to execute", trial)
		}
	}
}

func TestPresetsPassWarnAndChokeAndGapRelabeling(t *testing.T) {
	pass, err := CertifyCherkasskyGoldberg(PresetCherkasskyGoldbergSpec("resilient_anycast_mesh", "mesh-534"))
	if err != nil || pass.Verdict != "PASS" || !pass.GateCherkasskyGoldbergSafe || pass.PrimitiveOrdinal != 534 || pass.CertifiedMinCutGbps != 120 {
		t.Fatalf("unexpected pass report: %+v err=%v", pass, err)
	}

	warn, err := CertifyCherkasskyGoldberg(PresetCherkasskyGoldbergSpec("warn_trunk_margin_squeeze", "warn-534"))
	if err != nil || warn.Verdict != "WARN_CHERKASSKYGOLDBERG_TRUNK_MARGIN" || !warn.GateCherkasskyGoldbergSafe || warn.CertifiedMinCutGbps != 84 {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	choke, err := CertifyCherkasskyGoldberg(PresetCherkasskyGoldbergSpec("choke_severed_backbone_cut", "choke-534"))
	if err != nil || choke.Verdict != "BLOCK_CHERKASSKYGOLDBERG_TRUNK_CHOKE" || choke.GateCherkasskyGoldbergSafe || choke.CertifiedMinCutGbps != 46 {
		t.Fatalf("unexpected choke report: %+v err=%v", choke, err)
	}
}
