package tardosmincost

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

func TestRandom250CapacitatedCirculationNetworksMatchSSPOracle(t *testing.T) {
	rng := rand.New(rand.NewPCG(598, 1985))
	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.IntN(6) // 5..10 vertices
		supply := int64(15 + rng.IntN(45))
		supplies := make([]int64, n)
		supplies[0] = supply
		supplies[n-1] = -supply

		arcs := make([]CirculationArcSpec, 0, 3*n)
		// Guaranteed feasible spine 0 -> 1 -> ... -> n-1 with high cost so Tardos cancels cycles!
		for i := 0; i < n-1; i++ {
			arcs = append(arcs, CirculationArcSpec{
				ArcID:    fmt.Sprintf("spine-%d", i),
				From:     i,
				To:       i + 1,
				Capacity: supply + int64(10+rng.IntN(20)),
				UnitCost: int64(25 + rng.IntN(30)),
			})
		}
		// Add random shortcuts INCLUDING negative-cost arcs and directed cycles!
		extra := 2*n + rng.IntN(n+3)
		for e := 0; e < extra; e++ {
			u := rng.IntN(n)
			v := rng.IntN(n)
			if u == v {
				v = (u + 1) % n
			}
			cost := int64(rng.IntN(45)) - 12 // includes negative-cost arcs and negative cycles!
			arcs = append(arcs, CirculationArcSpec{
				ArcID:    fmt.Sprintf("shortcut-%d-%d", trial, e),
				From:     u,
				To:       v,
				Capacity: int64(5 + rng.IntN(35)),
				UnitCost: cost,
			})
		}

		rep, err := CertifyTardosMinCost(TardosMinCostSpec{
			TopologyName: fmt.Sprintf("rand-%d", trial),
			NodeCount:    n,
			Supplies:     supplies,
			Arcs:         arcs,
			BudgetCapUSD: 1_000_000,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyTardosMinCost error: %v", trial, err)
		}
		if !rep.FlowConservationVerified || !rep.NonNegativeMinMeanVerified || !rep.ComplementarySlacknessVerified || !rep.SSPOracleMatched {
			t.Fatalf("trial %d failed Tardos optimality invariants: %+v", trial, rep)
		}
		if rep.MinimumTotalCostUSD != rep.OracleTotalCostUSD {
			t.Fatalf("trial %d cost mismatch: tardos=%d ssp_oracle=%d", trial, rep.MinimumTotalCostUSD, rep.OracleTotalCostUSD)
		}
	}
}

func TestPresetsCertifyTardosMinCost(t *testing.T) {
	opt, err := CertifyTardosMinCost(PresetTardosMinCostSpec("tardos_strongly_poly_optimal", "t-opt"))
	if err != nil || !opt.GateTardosMinCostSafe || opt.Verdict != "TARDOS_STRONGLY_POLY_OPTIMAL" || opt.PrimitiveOrdinal != 598 {
		t.Fatalf("unexpected optimal report: %+v err=%v", opt, err)
	}
	warn, err := CertifyTardosMinCost(PresetTardosMinCostSpec("tardos_tariff_drift_warn", "t-warn"))
	if err != nil || warn.GateTardosMinCostSafe || warn.Verdict != "TARDOS_TARIFF_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := CertifyTardosMinCost(PresetTardosMinCostSpec("tardos_congestion_breach", "t-breach"))
	if err != nil || breach.GateTardosMinCostSafe || breach.Verdict != "TARDOS_COST_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
