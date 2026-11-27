package auction

import "testing"

func TestSpotCapacityPlacementEngineTruthfulVCGAndAntiAffinity(t *testing.T) {
	eng := NewSpotCapacityPlacementEngine()
	rep, err := eng.ClearSpotPlacementRound("wave16-spot-epoch-01", nil, nil)
	if err != nil {
		t.Fatalf("ClearSpotPlacementRound failed: %v", err)
	}
	if !rep.IndividuallyRational || !rep.IncentiveCompatible || !rep.NoPositiveTransfers {
		t.Fatalf("expected VCG IR + DSIC + NoPositiveTransfers, got %+v", rep)
	}
	if rep.AllocatedSlots != 6 || rep.SlotUtilizationPct != 100.0 {
		t.Fatalf("expected 6/6 slots allocated (100%% bin-packing), got %d/%d (%.2f%%)", rep.AllocatedSlots, rep.TotalSlots, rep.SlotUtilizationPct)
	}
	if len(rep.Placements) != 3 {
		t.Fatalf("expected 3 winning tenant workloads across 6 slots, got %d", len(rep.Placements))
	}
	for _, p := range rep.Placements {
		if p.WorkloadName != "parquet-compaction-batch" && !p.AntiAffinitySatisfied {
			t.Fatalf("anti-affinity violated on winner %+v", p)
		}
		if p.EffectiveHourlyUSD < p.ReserveFloorUSD-1e-6 || p.EffectiveHourlyUSD > p.ReportedValuationUSD+1e-6 {
			t.Fatalf("effective VCG payment %.4f outside [reserve %.4f, valuation %.4f] for %s",
				p.EffectiveHourlyUSD, p.ReserveFloorUSD, p.ReportedValuationUSD, p.WorkloadName)
		}
	}
}
