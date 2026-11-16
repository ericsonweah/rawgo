package mincostflow

import (
	"math/rand"
	"testing"
)

func TestSolveCostScalingCirculationAndCrossVerifyNetworkSimplex(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	t.Run("NegativeCycleBoundedCirculationAndLowerBounds", func(t *testing.T) {
		// 4-node network with a profitable negative-cost cycle 0->1->2->0 (-10 + 3 - 4 = -11)
		// plus non-zero lower bounds and external supplies.
		supplies := []int64{12, -5, 8, -15}
		csArcs := []CostScalingArc{
			{From: 0, To: 1, Lower: 2, Upper: 25, Cost: -10},
			{From: 1, To: 2, Lower: 0, Upper: 20, Cost: 3},
			{From: 2, To: 0, Lower: 1, Upper: 18, Cost: -4},
			{From: 0, To: 3, Lower: 0, Upper: 30, Cost: 7},
			{From: 1, To: 3, Lower: 3, Upper: 25, Cost: 2},
			{From: 2, To: 3, Lower: 0, Upper: 30, Cost: 5},
			{From: 3, To: 1, Lower: 0, Upper: 10, Cost: 9},
		}
		nsArcs := make([]CirculationArc, len(csArcs))
		for i, a := range csArcs {
			nsArcs[i] = CirculationArc{From: a.From, To: a.To, Lower: a.Lower, Upper: a.Upper, Cost: a.Cost}
		}

		for _, alpha := range []int64{2, 4, 8} {
			csRep, err := SolveCostScalingCirculation(CostScalingConfig{
				NumNodes: 4,
				Supplies: supplies,
				Arcs:     csArcs,
				Alpha:    alpha,
			})
			if err != nil {
				t.Fatalf("SolveCostScalingCirculation(alpha=%d) failed: %v", alpha, err)
			}
			nsRep, err := SolveNetworkSimplexCirculation(4, supplies, nsArcs)
			if err != nil {
				t.Fatalf("SolveNetworkSimplexCirculation failed: %v", err)
			}
			if csRep.MinTotalCost != nsRep.PrimalMinCost {
				t.Fatalf("alpha=%d MinTotalCost=%d != NetworkSimplex=%d", alpha, csRep.MinTotalCost, nsRep.PrimalMinCost)
			}
			if !csRep.FlowConservationVerified || !csRep.ComplementarySlacknessVerified || !csRep.StrongDualityZeroGapVerified {
				t.Fatalf("alpha=%d optimality certificates failed: %+v", alpha, csRep)
			}
			if csRep.ScaleFactor != 5 {
				t.Fatalf("expected ScaleFactor=5 (N+1), got %d", csRep.ScaleFactor)
			}
		}
	})

	t.Run("RandomizedEnsembleMatchesNetworkSimplexExactObjective", func(t *testing.T) {
		rng := rand.New(rand.NewSource(20261115))
		for trial := 0; trial < 60; trial++ {
			n := 6 + rng.Intn(35)
			mExtra := 2*n + rng.Intn(3*n)

			// Construct a guaranteed-feasible circulation by routing random base flows first.
			type rawEdge struct {
				u, v         int
				lower, upper int64
				cost         int64
			}
			edges := make([]rawEdge, 0, n+mExtra)
			supplies := make([]int64, n)

			// Base directed ring ensures strong connectivity.
			for i := 0; i < n; i++ {
				j := (i + 1) % n
				baseFlow := int64(5 + rng.Intn(20))
				low := int64(rng.Intn(4))
				up := baseFlow + int64(10+rng.Intn(40))
				cost := int64(rng.Intn(4001) - 2000)
				edges = append(edges, rawEdge{u: i, v: j, lower: low, upper: up, cost: cost})
				supplies[i] += baseFlow
				supplies[j] -= baseFlow
			}
			for e := 0; e < mExtra; e++ {
				u := rng.Intn(n)
				v := (u + 1 + rng.Intn(n-1)) % n
				baseFlow := int64(rng.Intn(15))
				low := int64(0)
				if baseFlow > 3 && rng.Intn(3) == 0 {
					low = int64(rng.Intn(int(baseFlow)))
				}
				up := baseFlow + int64(rng.Intn(35))
				cost := int64(rng.Intn(6001) - 3000)
				edges = append(edges, rawEdge{u: u, v: v, lower: low, upper: up, cost: cost})
				supplies[u] += baseFlow
				supplies[v] -= baseFlow
			}

			csArcs := make([]CostScalingArc, len(edges))
			nsArcs := make([]CirculationArc, len(edges))
			for i, e := range edges {
				csArcs[i] = CostScalingArc{From: e.u, To: e.v, Lower: e.lower, Upper: e.upper, Cost: e.cost}
				nsArcs[i] = CirculationArc{From: e.u, To: e.v, Lower: e.lower, Upper: e.upper, Cost: e.cost}
			}

			csRep, err := SolveCostScalingCirculation(CostScalingConfig{
				NumNodes: n,
				Supplies: supplies,
				Arcs:     csArcs,
				Alpha:    2,
			})
			if err != nil {
				t.Fatalf("trial %d SolveCostScalingCirculation failed: %v", trial, err)
			}
			nsRep, err := SolveNetworkSimplexCirculation(n, supplies, nsArcs)
			if err != nil {
				t.Fatalf("trial %d SolveNetworkSimplexCirculation failed: %v", trial, err)
			}
			if csRep.MinTotalCost != nsRep.PrimalMinCost {
				t.Fatalf("trial %d cost mismatch: cost_scaling=%d network_simplex=%d", trial, csRep.MinTotalCost, nsRep.PrimalMinCost)
			}
			if !csRep.FlowConservationVerified || !csRep.ComplementarySlacknessVerified || !csRep.StrongDualityZeroGapVerified {
				t.Fatalf("trial %d certificates failed: %+v", trial, csRep)
			}
		}
	})

	t.Run("ValidationAndInfeasibilityErrors", func(t *testing.T) {
		if _, err := SolveCostScalingCirculation(CostScalingConfig{NumNodes: 0}); err == nil {
			t.Fatal("expected error for NumNodes=0")
		}
		if _, err := SolveCostScalingCirculation(CostScalingConfig{
			NumNodes: 2,
			Supplies: []int64{10, -5},
			Arcs:     []CostScalingArc{{From: 0, To: 1, Lower: 0, Upper: 20, Cost: 1}},
		}); err == nil {
			t.Fatal("expected error for unbalanced supplies")
		}
		if _, err := SolveCostScalingCirculation(CostScalingConfig{
			NumNodes: 2,
			Supplies: []int64{25, -25},
			Arcs:     []CostScalingArc{{From: 0, To: 1, Lower: 0, Upper: 10, Cost: 1}},
		}); err == nil {
			t.Fatal("expected error for infeasible circulation")
		}
		if _, err := SolveCostScalingCirculation(CostScalingConfig{
			NumNodes: 2,
			Arcs:     []CostScalingArc{{From: 0, To: 1, Lower: 0, Upper: 10, Cost: 1}},
			Alpha:    1,
		}); err == nil {
			t.Fatal("expected error for Alpha=1")
		}
	})
}

func TestOptimizeMultilateralNettingFlowCompressionAndCollateralCorridors(t *testing.T) {
	t.Run("FullCyclicGridlockExtinguishes100Percent", func(t *testing.T) {
		obligations := []NettingObligation{
			{ObligationID: "OB-1", From: "BANK_A", To: "BANK_B", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-2", From: "BANK_B", To: "BANK_C", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-3", From: "BANK_C", To: "BANK_D", AmountMinor: 25_000_000_00},
			{ObligationID: "OB-4", From: "BANK_D", To: "BANK_A", AmountMinor: 25_000_000_00},
		}
		plan, err := OptimizeMultilateralNettingFlow(obligations, nil, 60)
		if err != nil {
			t.Fatalf("OptimizeMultilateralNettingFlow failed: %v", err)
		}
		if plan.CompressionBps != 10_000 {
			t.Fatalf("CompressionBps = %d, want 10000", plan.CompressionBps)
		}
		if plan.SurvivingSettlementMinor != 0 || plan.ExtinguishedMinor != 100_000_000_00 {
			t.Fatalf("unexpected surviving=%d extinguished=%d", plan.SurvivingSettlementMinor, plan.ExtinguishedMinor)
		}
		if len(plan.ExtinguishedCycles) != 1 || plan.ExtinguishedCycles[0].CycleFlowMinor != 25_000_000_00 {
			t.Fatalf("unexpected extinguished cycles: %+v", plan.ExtinguishedCycles)
		}
		// Gross Nostro cost = 100,000,000.00 * 60 / 10000 = 600,000.00 ($600,000.00 = 60_000_000 cents)
		if plan.GrossFundingCostMinor != 60_000_000 || plan.OptimizedFundingCostMinor != 0 || plan.FundingCostSavedMinor != 60_000_000 {
			t.Fatalf("unexpected funding cost metrics: gross=%d opt=%d saved=%d",
				plan.GrossFundingCostMinor, plan.OptimizedFundingCostMinor, plan.FundingCostSavedMinor)
		}
		if !plan.CirculationReport.ComplementarySlacknessVerified || !plan.CirculationReport.FlowConservationVerified {
			t.Fatalf("circulation certificates not verified: %+v", plan.CirculationReport)
		}
	})

	t.Run("MultilateralNettingWithBoundedCollateralCorridorsAndNostroSpillover", func(t *testing.T) {
		obligations := []NettingObligation{
			{ObligationID: "OB-AB", From: "BANK_A", To: "BANK_B", AmountMinor: 50_000_000_00},
			{ObligationID: "OB-BC", From: "BANK_B", To: "BANK_C", AmountMinor: 35_000_000_00},
			{ObligationID: "OB-CA", From: "BANK_C", To: "BANK_A", AmountMinor: 30_000_000_00},
			{ObligationID: "OB-AD", From: "BANK_A", To: "BANK_D", AmountMinor: 20_000_000_00},
			{ObligationID: "OB-DE", From: "BANK_D", To: "BANK_E", AmountMinor: 12_000_000_00},
			{ObligationID: "OB-EB", From: "BANK_E", To: "BANK_B", AmountMinor: 8_000_000_00},
		}
		// Net positions (Payable - Receivable):
		// BANK_A: (50M + 20M) - 30M = +40M (net payer)
		// BANK_B: 35M - (50M + 8M)  = -23M (net receiver)
		// BANK_C: 30M - 35M         = -5M  (net receiver)
		// BANK_D: 12M - 20M         = -8M  (net receiver)
		// BANK_E: 8M  - 12M         = -4M  (net receiver)
		// Sum of gross = 155M; minimum surviving net principal = 40M!
		corridors := []CreditLineCorridor{
			{CorridorID: "CSA-AB", From: "BANK_A", To: "BANK_B", CapacityMinor: 18_000_000_00, FundingCostBps: 8, Collateralized: true},
			{CorridorID: "CSA-AC", From: "BANK_A", To: "BANK_C", CapacityMinor: 10_000_000_00, FundingCostBps: 10, Collateralized: true},
			{CorridorID: "CL-CD", From: "BANK_C", To: "BANK_D", CapacityMinor: 5_000_000_00, FundingCostBps: 6, Collateralized: false},
		}

		plan, err := OptimizeMultilateralNettingFlow(obligations, corridors, 50)
		if err != nil {
			t.Fatalf("OptimizeMultilateralNettingFlow failed: %v", err)
		}
		if len(plan.ExtinguishedCycles) == 0 {
			t.Fatalf("expected non-empty extinguished cycles")
		}
		if plan.GrossObligationMinor != 155_000_000_00 {
			t.Fatalf("GrossObligationMinor = %d, want 15500000000", plan.GrossObligationMinor)
		}
		// Notice BANK_A routes:
		// - 18M directly to BANK_B via CSA-AB (8 bps)
		// - 10M to BANK_C via CSA-AC (10 bps), of which 5M stays at BANK_C and 5M routes C->D via CL-CD (6 bps, total 16 bps < 50 bps Nostro!)
		// - Remaining 12M (40M - 28M) settles via RTGS Nostro (50 bps)!
		// Verify every participant's net transfer outflow matches exact net obligation:
		wantNet := map[string]int64{
			"BANK_A": 40_000_000_00,
			"BANK_B": -23_000_000_00,
			"BANK_C": -5_000_000_00,
			"BANK_D": -8_000_000_00,
			"BANK_E": -4_000_000_00,
		}
		gotNet := make(map[string]int64)
		for _, tr := range plan.SurvivingTransfers {
			gotNet[tr.From] += tr.AmountMinor
			gotNet[tr.To] -= tr.AmountMinor
		}
		for bank, want := range wantNet {
			if gotNet[bank] != want {
				t.Fatalf("bank %s net surviving transfer = %d, want %d", bank, gotNet[bank], want)
			}
		}
		if plan.FundingCostSavedMinor <= 0 || plan.OptimizedFundingCostMinor >= plan.GrossFundingCostMinor {
			t.Fatalf("expected significant funding cost savings: gross=%d opt=%d saved=%d",
				plan.GrossFundingCostMinor, plan.OptimizedFundingCostMinor, plan.FundingCostSavedMinor)
		}
		if plan.CompressionBps <= 7_000 {
			t.Fatalf("expected >70%% liquidity compression, got %d bps", plan.CompressionBps)
		}
		if !plan.CirculationReport.ComplementarySlacknessVerified || !plan.CirculationReport.StrongDualityZeroGapVerified {
			t.Fatalf("expected verified circulation report: %+v", plan.CirculationReport)
		}
	})
}

func BenchmarkSolveCostScalingCirculation(b *testing.B) {
	const n = 48
	rng := rand.New(rand.NewSource(42))
	supplies := make([]int64, n)
	arcs := make([]CostScalingArc, 0, 4*n)
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		f := int64(25 + rng.Intn(50))
		arcs = append(arcs, CostScalingArc{
			From:  i,
			To:    j,
			Lower: 5,
			Upper: f + 80,
			Cost:  int64(rng.Intn(2000) - 1000),
		})
		supplies[i] += f
		supplies[j] -= f
	}
	for k := 0; k < 3*n; k++ {
		u := rng.Intn(n)
		v := (u + 2 + rng.Intn(n-2)) % n
		arcs = append(arcs, CostScalingArc{
			From:  u,
			To:    v,
			Lower: 0,
			Upper: int64(50 + rng.Intn(150)),
			Cost:  int64(rng.Intn(4000) - 1500),
		})
	}
	cfg := CostScalingConfig{
		NumNodes: n,
		Supplies: supplies,
		Arcs:     arcs,
		Alpha:    2,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := SolveCostScalingCirculation(cfg)
		if err != nil || !rep.ComplementarySlacknessVerified {
			b.Fatalf("SolveCostScalingCirculation failed: err=%v rep=%+v", err, rep)
		}
	}
}
