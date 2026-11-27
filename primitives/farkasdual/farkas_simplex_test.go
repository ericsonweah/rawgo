package farkasdual

import "testing"

func TestCertifyQuotaFeasibilityPresets(t *testing.T) {
	t.Run("CertifiedPrimalDualStrongDuality", func(t *testing.T) {
		rep, err := CertifyQuotaFeasibility(PresetQuotaLPSpec("certified_balanced_quota_envelope", "prod-quota"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedPrimalDual || !rep.GatePassed || !rep.StrongDualityVerified {
			t.Fatalf("expected CERTIFIED_PRIMAL_DUAL_FEASIBLE_QUOTA, got %s (p=%.4f d=%.4f gap=%.6f)",
				rep.Verdict, rep.PrimalObjectiveVal, rep.DualObjectiveVal, rep.StrongDualityGap)
		}
	})

	t.Run("ContradictorySLAFarkasWitness", func(t *testing.T) {
		rep, err := CertifyQuotaFeasibility(PresetQuotaLPSpec("contradictory_sla_farkas_infeasible", "prod-infeas"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedFarkasInfeas || rep.GatePassed || !rep.FarkasWitnessVerified {
			t.Fatalf("expected BLOCKED_FARKAS_INFEASIBILITY_WITNESS with verified Farkas ray, got %s (fDotB=%.4f minATy=%.4f)",
				rep.Verdict, rep.FarkasDotB, rep.FarkasMinATy)
		}
		if rep.FarkasDotB >= 0 {
			t.Fatalf("expected negative b^T y < 0, got %.4f", rep.FarkasDotB)
		}
	})

	t.Run("UncappedUnboundedDriftBlocked", func(t *testing.T) {
		rep, err := CertifyQuotaFeasibility(PresetQuotaLPSpec("uncapped_tenant_unbounded_drift", "prod-unbounded"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedUnbounded || rep.GatePassed {
			t.Fatalf("expected BLOCKED_UNBOUNDED_ALLOCATION_DRIFT, got %s", rep.Verdict)
		}
	})
}
