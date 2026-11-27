package pagerank

import "testing"

func TestAuditPageRankCentralityPresets(t *testing.T) {
	t.Run("certified_pagerank_spectral_balanced", func(t *testing.T) {
		spec := PresetPageRankSpec("certified_pagerank_spectral_balanced", "prod-7svc-pagerank")
		rep, err := AuditPageRankCentrality(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_PAGERANK_SPECTRAL_BALANCED" || !rep.GateCentralitySafe {
			t.Fatalf("expected CERTIFIED_PAGERANK_SPECTRAL_BALANCED, got %+v", rep)
		}
		if !rep.StochasticConservationOK || !rep.BanachContractionVerified || !rep.StationaryFixedPointVerified {
			t.Fatalf("expected Perron-Frobenius & Banach invariants verified: %+v", rep)
		}
		if rep.DanglingSinksCount < 1 || rep.StationaryL1Residual > 1e-11 {
			t.Fatalf("expected dangling sink repair & tight L1 residual, got sinks=%d res=%e", rep.DanglingSinksCount, rep.StationaryL1Residual)
		}
	})

	t.Run("concentrated_hub_damping_graze_warn", func(t *testing.T) {
		spec := PresetPageRankSpec("concentrated_hub_damping_graze_warn", "hub-graze-pagerank")
		rep, err := AuditPageRankCentrality(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_HUB_CENTRALITY_CONCENTRATED" || !rep.GateCentralitySafe {
			t.Fatalf("expected WARN_HUB_CENTRALITY_CONCENTRATED, got %+v", rep)
		}
	})

	t.Run("single_point_chokepoint_breach", func(t *testing.T) {
		spec := PresetPageRankSpec("single_point_chokepoint_breach", "spof-ledger-pagerank")
		rep, err := AuditPageRankCentrality(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_SINGLE_POINT_CENTRALITY_BREACH" || rep.GateCentralitySafe {
			t.Fatalf("expected VIOLATED_SINGLE_POINT_CENTRALITY_BREACH, got %+v", rep)
		}
	})
}
