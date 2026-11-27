package outofkilter_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/outofkilter"
)

func TestOutOfKilterPresetsAndOrdinal602(t *testing.T) {
	if outofkilter.PrimitiveOrdinal != 602 {
		t.Fatalf("expected PrimitiveOrdinal 602, got %d", outofkilter.PrimitiveOrdinal)
	}

	opt, err := outofkilter.CertifyOutOfKilter(outofkilter.PresetOutOfKilterSpec("out_of_kilter_primal_dual_optimal", "ook-opt"))
	if err != nil {
		t.Fatalf("CertifyOutOfKilter(optimal): %v", err)
	}
	if opt.Verdict != "OUT_OF_KILTER_OPTIMAL" || !opt.GateOutOfKilterSafe || !opt.KilterMonotonicityVerified || !opt.AllArcsInKilterVerified || !opt.SSPOracleMatched || opt.FinalTotalKilter != 0 {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warn, err := outofkilter.CertifyOutOfKilter(outofkilter.PresetOutOfKilterSpec("out_of_kilter_tariff_warn", "ook-warn"))
	if err != nil || warn.Verdict != "OUT_OF_KILTER_TARIFF_WARN" || warn.GateOutOfKilterSafe || !warn.SSPOracleMatched {
		t.Fatalf("unexpected warn report: %+v err=%v", warn, err)
	}

	breach, err := outofkilter.CertifyOutOfKilter(outofkilter.PresetOutOfKilterSpec("out_of_kilter_cost_breach", "ook-breach"))
	if err != nil || breach.Verdict != "OUT_OF_KILTER_COST_BREACH" || breach.GateOutOfKilterSafe || !breach.SSPOracleMatched {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}

func TestOutOfKilterRandomLowerBoundedAndNegativeCostCirculations(t *testing.T) {
	rng := rand.New(rand.NewSource(6021961))

	for trial := 0; trial < 250; trial++ {
		n := 4 + rng.Intn(6)
		// Construct a guaranteed-feasible circulation by generating a random true flow first!
		m := n + 3 + rng.Intn(8)
		arcs := make([]outofkilter.KilterArcSpec, m)
		supplies := make([]int64, n)

		for i := 0; i < m; i++ {
			u := rng.Intn(n)
			v := (u + 1 + rng.Intn(n-1)) % n
			low := int64(rng.Intn(5))
			trueFlow := low + int64(rng.Intn(12))
			up := trueFlow + int64(rng.Intn(12))
			cost := int64(rng.Intn(41)) - 15 // includes negative, zero, and positive costs!

			supplies[u] += trueFlow
			supplies[v] -= trueFlow
			arcs[i] = outofkilter.KilterArcSpec{
				ArcID:    fmt.Sprintf("e-%d", i),
				From:     u,
				To:       v,
				Lower:    low,
				Upper:    up,
				UnitCost: cost,
			}
		}

		rep, err := outofkilter.CertifyOutOfKilter(outofkilter.OutOfKilterSpec{
			TopologyName: fmt.Sprintf("rand-%d", trial),
			NodeCount:    n,
			Supplies:     supplies,
			Arcs:         arcs,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyOutOfKilter failed: %v", trial, err)
		}
		if !rep.KilterMonotonicityVerified || !rep.AllArcsInKilterVerified || !rep.FlowBoundsAndBalanceOK || !rep.SSPOracleMatched {
			t.Fatalf("trial %d failed invariants: %+v", trial, rep)
		}
	}
}
