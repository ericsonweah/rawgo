package relalg

import "testing"

func TestVerifyConjunctiveEquivalencePresets(t *testing.T) {
	t.Run("CertifiedZeroDowntimeViewRewrite", func(t *testing.T) {
		rep, err := VerifyConjunctiveEquivalence(PresetRewriteSpec("certified_zero_downtime_view_rewrite", "orders-mv"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedEquivalence || !rep.GatePassed {
			t.Fatalf("expected CERTIFIED equivalence, got %s (L<=N=%v, N<=L=%v, diag=%s)",
				rep.Verdict, rep.LegacyContainedInNew, rep.NewContainedInLegacy, rep.Diagnostic)
		}
		if !rep.LegacyContainedInNew || !rep.NewContainedInLegacy {
			t.Fatalf("expected bidirectional containment, got L<=N=%v N<=L=%v", rep.LegacyContainedInNew, rep.NewContainedInLegacy)
		}
		if rep.ChaseStepsApplied < 2 || len(rep.WitnessMappings) < 4 {
			t.Fatalf("expected chase steps and homomorphism witnesses, got steps=%d witnesses=%d", rep.ChaseStepsApplied, len(rep.WitnessMappings))
		}
	})

	t.Run("ProjectionLossUnsoundRewriteBlocked", func(t *testing.T) {
		rep, err := VerifyConjunctiveEquivalence(PresetRewriteSpec("projection_loss_unsound_rewrite", "orders-mv-filter"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedProjectionLoss || rep.GatePassed {
			t.Fatalf("expected BLOCKED_PROJECTION_LOSS, got %s (L<=N=%v, N<=L=%v)",
				rep.Verdict, rep.LegacyContainedInNew, rep.NewContainedInLegacy)
		}
		if rep.LegacyContainedInNew {
			t.Fatalf("unsound filtered rewrite must NOT contain legacy query")
		}
	})

	t.Run("CartesianDriftBlocked", func(t *testing.T) {
		rep, err := VerifyConjunctiveEquivalence(PresetRewriteSpec("join_cartesian_drift_rewrite", "orders-cartesian"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedCartesianDrift || rep.GatePassed {
			t.Fatalf("expected BLOCKED_JOIN_CARTESIAN_DRIFT, got %s (comps=%d->%d, L<=N=%v, N<=L=%v)",
				rep.Verdict, rep.LegacyJoinComponents, rep.RewrittenJoinComponents, rep.LegacyContainedInNew, rep.NewContainedInLegacy)
		}
		if rep.RewrittenJoinComponents <= rep.LegacyJoinComponents {
			t.Fatalf("expected disconnected join components > %d, got %d", rep.LegacyJoinComponents, rep.RewrittenJoinComponents)
		}
	})
}
