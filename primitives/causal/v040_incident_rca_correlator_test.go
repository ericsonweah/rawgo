package causal

import "testing"

func TestIncidentCausalGraphDSeparationAndMultiWindowSLOBurn(t *testing.T) {
	pol := SLOBurnPolicy{
		ServiceName:        "checkout-api",
		TargetAvailability: 99.9,
		FastBurnThreshold:  14.4,
		SlowBurnThreshold:  6.0,
		LatencySLOP95MS:    150,
	}
	obs := SLOBurnWindowObservation{
		FastTotalRequests: 10000,
		FastErrorRequests: 240, // 2.4% error rate vs 0.1% budget => 24.0x fast burn!
		SlowTotalRequests: 60000,
		SlowErrorRequests: 540, // 0.9% error rate vs 0.1% budget => 9.0x slow burn!
		WindowTotalReqs:   200000,
		WindowErrorReqs:   110, // 55% of 200-error budget consumed => 45% remaining
		ObservedP95MS:     340,
		BaselineP95MS:     95,
	}

	events := []IncidentChangeEvent{
		{
			EventID:             "chg_unconnected_docs",
			NodeID:              "deploy:docs-portal",
			Kind:                "deploy_release",
			Title:               "Docs Static Site Release rel_docs_09",
			TargetEdges:         []string{"svc:docs-static"}, // d-separated from checkout-api symptom!
			OccurredMinutesAgo:  8,
			PreChangeErrorRate:  0.001,
			PostChangeErrorRate: 0.024,
		},
		{
			EventID:             "chg_traffic_wave",
			NodeID:              "confounder:traffic_surge",
			Kind:                "traffic_surge",
			Title:               "Regional Flash Sale Traffic (+35% RPS)",
			TargetEdges:         []string{"svc:checkout-api"},
			ConfounderFor:       []string{"symptom"},
			OccurredMinutesAgo:  18,
			PreChangeErrorRate:  0.001,
			PostChangeErrorRate: 0.005,
			PreChangeP95MS:      95,
			PostChangeP95MS:     135,
		},
		{
			EventID:             "chg_bad_migration",
			NodeID:              "migration:orders_idx_lock",
			Kind:                "db_migration",
			Title:               "Migration v42 Unindexed Foreign-Key Lock",
			TargetEdges:         []string{"db:orders-primary"},
			OccurredMinutesAgo:  6,
			PreChangeErrorRate:  0.001,
			PostChangeErrorRate: 0.024,
			PreChangeP95MS:      95,
			PostChangeP95MS:     340,
		},
		{
			EventID:             "chg_db_pool",
			NodeID:              "db:orders-primary",
			Kind:                "host_saturation",
			Title:               "Orders Primary Connection Pool Saturation",
			TargetEdges:         []string{"svc:checkout-api", "symptom"},
			OccurredMinutesAgo:  5,
			PreChangeErrorRate:  0.002,
			PostChangeErrorRate: 0.022,
			PreChangeP95MS:      110,
			PostChangeP95MS:     320,
		},
	}

	rep := CorrelateIncidentRootCauses(pol, obs, events)
	if rep.SLOBurn.Severity != "page_critical" || rep.SLOBurn.FastBurnRate < 20 || rep.SLOBurn.BudgetRemainingPct != 45.0 {
		t.Fatalf("unexpected SLOBurn verdict: %+v", rep.SLOBurn)
	}
	if len(rep.RankedCandidates) != 4 {
		t.Fatalf("expected 4 ranked candidates, got %d", len(rep.RankedCandidates))
	}
	// Unconnected docs release MUST be d-separated and ranked last!
	last := rep.RankedCandidates[len(rep.RankedCandidates)-1]
	if last.EventID != "chg_unconnected_docs" || !last.DSeparated || last.Classification != "d_separated_non_causal" {
		t.Fatalf("expected unconnected docs deploy d-separated at bottom rank, got %+v", last)
	}
	// Top root cause must be one of the causal chain nodes (db:orders-primary or migration:orders_idx_lock)
	if rep.TopRootCauseID != "chg_bad_migration" && rep.TopRootCauseID != "chg_db_pool" {
		t.Fatalf("expected causal DB migration/pool saturation ranked #1, got %+v", rep.RankedCandidates[0])
	}
}
