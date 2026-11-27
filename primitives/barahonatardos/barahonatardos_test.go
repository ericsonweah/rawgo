package barahonatardos_test

import (
	"math/rand"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
)

func TestBarahonaTardosPresetsAndMonotoneDescent(t *testing.T) {
	opt, err := barahonatardos.CertifyBarahonaTardos(
		barahonatardos.PresetBarahonaTardosSpec("clean_barahonatardos_optimal", "test-opt-610"),
	)
	if err != nil {
		t.Fatalf("optimal preset failed: %v", err)
	}
	if !opt.GateBarahonaTardosSafe || opt.Verdict != "BARAHONA_TARDOS_OPTIMAL" ||
		opt.MinimumTotalCost >= opt.InitialFeasibleCost || opt.NegativeCyclesCanceled < 1 ||
		!opt.PrimalConservationVerified || !opt.DualComplementarySlacknessOK || opt.PrimitiveOrdinal != 610 {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warn, err := barahonatardos.CertifyBarahonaTardos(
		barahonatardos.PresetBarahonaTardosSpec("margin_barahonatardos_tariff_warn", "test-warn-610"),
	)
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.GateBarahonaTardosSafe || warn.Verdict != "BARAHONA_TARDOS_TARIFF_WARN" {
		t.Fatalf("unexpected warn report: %+v", warn)
	}

	breach, err := barahonatardos.CertifyBarahonaTardos(
		barahonatardos.PresetBarahonaTardosSpec("choke_barahonatardos_cost_breach", "test-breach-610"),
	)
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.GateBarahonaTardosSafe || breach.Verdict != "BARAHONA_TARDOS_COST_BREACH" {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}

func TestBarahonaTardosRandomDAGSignedCostNetworksVsSSPOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(6101989))

	for trial := 0; trial < 250; trial++ {
		n := 5 + rng.Intn(6)
		var arcs []barahonatardos.Arc
		// Forward DAG arcs (no base negative cycles at f=0, so SSP oracle is valid too!)
		for u := 0; u < n-1; u++ {
			arcs = append(arcs, barahonatardos.Arc{
				From:     u,
				To:       u + 1,
				Capacity: int64(8 + rng.Intn(16)),
				UnitCost: int64(-5 + rng.Intn(22)),
			})
			for v := u + 2; v < n; v++ {
				if rng.Float64() < 0.55 {
					arcs = append(arcs, barahonatardos.Arc{
						From:     u,
						To:       v,
						Capacity: int64(2 + rng.Intn(14)),
						UnitCost: int64(-6 + rng.Intn(26)),
					})
				}
			}
		}
		reqFlow := int64(4 + rng.Intn(14))
		wantCost, oErr := barahonatardos.SolveSuccessiveShortestPathOracle(n, 0, n-1, reqFlow, arcs)
		if oErr != nil {
			continue
		}
		rep, err := barahonatardos.CertifyBarahonaTardos(barahonatardos.BarahonaTardosSpec{
			TopologyName: "rand-dag",
			Preset:       "clean_barahonatardos_optimal",
			NodeCount:    n,
			Source:       0,
			Sink:         n - 1,
			RequiredFlow: reqFlow,
			WarnCostCap:  1_000_000,
			HardCostCap:  2_000_000,
			Arcs:         arcs,
		})
		if err != nil {
			t.Fatalf("trial %d CertifyBarahonaTardos failed: %v", trial, err)
		}
		if rep.MinimumTotalCost != wantCost || !rep.DualComplementarySlacknessOK || !rep.PrimalConservationVerified {
			t.Fatalf("trial %d mismatch: got=%d want=%d dualOK=%v primalOK=%v",
				trial, rep.MinimumTotalCost, wantCost, rep.DualComplementarySlacknessOK, rep.PrimalConservationVerified)
		}
	}
}
