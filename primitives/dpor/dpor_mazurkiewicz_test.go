package dpor

import "testing"

func TestVerifyDPORConcurrencyPresets(t *testing.T) {
	t.Run("CertifiedFencedProtocolWithSleepSetPruning", func(t *testing.T) {
		rep, err := VerifyDPORConcurrency(PresetConcurrencySpec("fenced_linearizable_cache_protocol", "prod-dpor"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedRaceFree || !rep.GatePassed {
			t.Fatalf("expected CERTIFIED_DPOR_RACE_FREE_TRACES, got %s (diag=%s)", rep.Verdict, rep.Diagnostic)
		}
		if rep.MazurkiewiczClasses >= rep.NaiveInterleavingsTotal || rep.PruningReductionPct < 50 {
			t.Fatalf("expected substantial DPOR Mazurkiewicz reduction, got %d / %d (%.1f%%)",
				rep.MazurkiewiczClasses, rep.NaiveInterleavingsTotal, rep.PruningReductionPct)
		}
	})

	t.Run("UnfencedOrderRaceDetected", func(t *testing.T) {
		rep, err := VerifyDPORConcurrency(PresetConcurrencySpec("unfenced_webhook_order_race", "prod-race"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictViolatedOrderRace || rep.GatePassed || rep.UnfencedRacesCount == 0 {
			t.Fatalf("expected VIOLATED_CONCURRENT_ORDER_RACE, got %s", rep.Verdict)
		}
	})

	t.Run("StaleCacheLinearizabilityAnomalyDetected", func(t *testing.T) {
		rep, err := VerifyDPORConcurrency(PresetConcurrencySpec("read_populate_stale_cache_anomaly", "prod-stale"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictViolatedCacheLineariz || rep.GatePassed || rep.StaleCacheAnomalies == 0 {
			t.Fatalf("expected VIOLATED_STALE_CACHE_LINEARIZABILITY, got %s", rep.Verdict)
		}
	})
}
