package goldbergtarjanradix

import (
	"math/rand"
	"testing"
)

func TestRandom250CostNetworksMatchBellmanFordOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(5902026))
	for trial := 0; trial < 250; trial++ {
		n := 4 + rng.Intn(10) // 4..13 nodes
		s := 0
		sink := n - 1
		arcCount := n + 2 + rng.Intn(n*3)
		arcs := make([]CostArc, 0, arcCount)
		for e := 0; e < arcCount; e++ {
			u := rng.Intn(n)
			v := rng.Intn(n)
			if u == v {
				v = (u + 1) % n
			}
			capVal := int64(1 + rng.Intn(40))
			costVal := int64(rng.Intn(55) - 12) // includes negative, zero, and positive arc costs!
			arcs = append(arcs, CostArc{
				From:     u,
				To:       v,
				Capacity: capVal,
				UnitCost: costVal,
			})
		}
		target := int64(rng.Intn(60)) // 0 means full max-flow; >0 means bounded target demand
		gotFlow, gotCost, _, phases, epsOK, noNegOK, err := SolveCostScalingMinCostFlow(n, s, sink, target, arcs)
		if err != nil {
			t.Fatalf("trial %d SolveCostScalingMinCostFlow: %v", trial, err)
		}
		if !epsOK || !noNegOK {
			t.Fatalf("trial %d invariants failed: epsOK=%v noNegOK=%v phases=%+v", trial, epsOK, noNegOK, phases)
		}
		wantFlow, wantCost := BellmanFordMinCostFlowOracle(n, s, sink, target, arcs)
		if gotFlow != wantFlow || gotCost != wantCost {
			t.Fatalf("trial %d mismatch: got=(flow=%d, cost=%d) want=(flow=%d, cost=%d)",
				trial, gotFlow, gotCost, wantFlow, wantCost)
		}
	}
}

func TestPresetsAnd590thMilestone(t *testing.T) {
	if PrimitiveOrdinal != 590 {
		t.Fatalf("expected PrimitiveOrdinal=590, got %d", PrimitiveOrdinal)
	}
	opt, err := CertifyGoldbergTarjanRadix(PresetGoldbergTarjanRadixSpec("goldberg_tarjan_radix_590th_optimal", "test-590"))
	if err != nil {
		t.Fatalf("CertifyGoldbergTarjanRadix optimal: %v", err)
	}
	if !opt.Milestone590Reached || !opt.GateGoldbergTarjanRadixSafe || opt.Verdict != "GOLDBERG_TARJAN_590TH_OPTIMAL" {
		t.Fatalf("unexpected 590th optimal report: %+v", opt)
	}

	warnRep, err := CertifyGoldbergTarjanRadix(PresetGoldbergTarjanRadixSpec("goldberg_tarjan_cost_drift_warn", "test-590"))
	if err != nil || warnRep.GateGoldbergTarjanRadixSafe || warnRep.Verdict != "GOLDBERG_TARJAN_BUDGET_WARN" {
		t.Fatalf("unexpected warn report: %+v err=%v", warnRep, err)
	}

	breach, err := CertifyGoldbergTarjanRadix(PresetGoldbergTarjanRadixSpec("goldberg_tarjan_congestion_breach", "test-590"))
	if err != nil || breach.GateGoldbergTarjanRadixSafe || breach.Verdict != "GOLDBERG_TARJAN_COST_BREACH" {
		t.Fatalf("unexpected breach report: %+v err=%v", breach, err)
	}
}
