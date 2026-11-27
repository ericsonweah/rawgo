package orlinlinmincost_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
)

func TestOrlinLinMinCost250RandomNetworksAndPresets(t *testing.T) {
	if orlinlinmincost.PrimitiveOrdinal != 594 {
		t.Fatalf("expected PrimitiveOrdinal=594, got %d", orlinlinmincost.PrimitiveOrdinal)
	}

	rng := rand.New(rand.NewPCG(5942026, 1993041))
	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.IntN(7)
		supplies := make([]int64, n)
		var total int64
		for i := 0; i < n/2; i++ {
			s := int64(10 + rng.IntN(90))
			supplies[i] = s
			total += s
		}
		rem := total
		for i := n / 2; i < n-1; i++ {
			take := rem / int64(n-i)
			supplies[i] = -take
			rem -= take
		}
		supplies[n-1] = -rem

		var arcs []orlinlinmincost.ArcSpec
		// Guarantee feasibility with high-cost direct spine + random lower-cost shortcuts
		for i := 0; i < n-1; i++ {
			arcs = append(arcs, orlinlinmincost.ArcSpec{
				ArcID:    fmt.Sprintf("spine-%d", i),
				From:     i,
				To:       i + 1,
				Capacity: total + 50,
				UnitCost: int64(25 + rng.IntN(30)),
			})
		}
		extra := 8 + rng.IntN(12)
		for e := 0; e < extra; e++ {
			u := rng.IntN(n)
			v := rng.IntN(n)
			if u == v {
				continue
			}
			cost := int64(4*n + rng.IntN(25))
			if u < v {
				// Allow negative-cost forward rebates while keeping all directed cycles strictly positive-cost!
				cost = int64(-3 + rng.IntN(25))
			}
			arcs = append(arcs, orlinlinmincost.ArcSpec{
				ArcID:    fmt.Sprintf("shortcut-%d", e),
				From:     u,
				To:       v,
				Capacity: int64(5 + rng.IntN(85)),
				UnitCost: cost,
			})
		}

		rep, err := orlinlinmincost.CertifyOrlinLinMinCost(orlinlinmincost.OrlinLinMinCostSpec{
			TopologyName: fmt.Sprintf("rand-%d", trial),
			Preset:       "random",
			NumNodes:     n,
			Supplies:     supplies,
			Arcs:         arcs,
			BudgetCapUSD: 1_000_000_000,
		})
		if err != nil {
			t.Fatalf("trial %d failed: %v", trial, err)
		}
		if !rep.FlowConservationVerified || !rep.ComplementarySlacknessVerified || !rep.BellmanFordOracleMatched {
			t.Fatalf("trial %d failed optimality invariants: %+v", trial, rep)
		}
	}

	opt, err := orlinlinmincost.CertifyOrlinLinMinCost(orlinlinmincost.PresetOrlinLinMinCostSpec("orlin_strongly_poly_optimal", "ol-opt"))
	if err != nil || !opt.GateOrlinLinMinCostSafe || opt.Verdict != "ORLIN_STRONGLY_POLY_OPTIMAL" {
		t.Fatalf("unexpected optimal report: %+v err=%v", opt, err)
	}
	warn, err := orlinlinmincost.CertifyOrlinLinMinCost(orlinlinmincost.PresetOrlinLinMinCostSpec("orlin_backbone_tariff_warn", "ol-warn"))
	if err != nil || !warn.GateOrlinLinMinCostSafe || warn.Verdict != "ORLIN_TARIFF_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}
	breach, err := orlinlinmincost.CertifyOrlinLinMinCost(orlinlinmincost.PresetOrlinLinMinCostSpec("orlin_trunk_congestion_breach", "ol-breach"))
	if err != nil || breach.GateOrlinLinMinCostSafe || breach.Verdict != "ORLIN_COST_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
