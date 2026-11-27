package vcgmech

import "testing"

func TestClearVCGMechanismPresets(t *testing.T) {
	t.Run("CertifiedClarkePivotDSIC", func(t *testing.T) {
		rep, err := ClearVCGMechanism(PresetClearingSpec("certified_clarke_pivot_burst_clearing", "prod-vcg"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedDSIC || !rep.GatePassed {
			t.Fatalf("expected CERTIFIED_VCG_DSIC_ALLOCATION, got %s (dsic=%v, ir=%v, budget=%v, diag=%s)",
				rep.Verdict, rep.DSICVerified, rep.IRVerified, rep.BudgetFeasible, rep.Diagnostic)
		}
		if !rep.DSICVerified || !rep.IRVerified || !rep.BudgetFeasible || rep.MaxDeviationGainCents != 0 {
			t.Fatalf("expected DSIC+IR+budget feasible with 0 deviation gain, got gain=%d", rep.MaxDeviationGainCents)
		}
		if rep.WinnersCount < 2 || rep.TotalRevenueCents < rep.TotalReserveCostCents {
			t.Fatalf("unexpected clearing stats: winners=%d rev=%d res=%d", rep.WinnersCount, rep.TotalRevenueCents, rep.TotalReserveCostCents)
		}
	})

	t.Run("FirstPriceShadeExploitBlocked", func(t *testing.T) {
		rep, err := ClearVCGMechanism(PresetClearingSpec("first_price_strategic_shade_exploit", "prod-shade"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedShadeExploit || rep.GatePassed {
			t.Fatalf("expected BLOCKED_STRATEGIC_SHADE_EXPLOIT, got %s (gain=%d)", rep.Verdict, rep.MaxDeviationGainCents)
		}
		if rep.DSICVerified || rep.MaxDeviationGainCents <= 0 {
			t.Fatalf("expected positive strategic shading gain under pay-as-bid, got %d", rep.MaxDeviationGainCents)
		}
	})

	t.Run("SubsidizedDeficitBlocked", func(t *testing.T) {
		rep, err := ClearVCGMechanism(PresetClearingSpec("subsidized_deficit_unfeasible_clearing", "prod-deficit"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedBudgetDeficit || rep.GatePassed {
			t.Fatalf("expected BLOCKED_BUDGET_DEFICIT_UNFEASIBLE, got %s (rev=%d, res=%d)",
				rep.Verdict, rep.TotalRevenueCents, rep.TotalReserveCostCents)
		}
		if rep.BudgetFeasible || rep.NetSurplusCents >= 0 {
			t.Fatalf("expected negative surplus deficit, got %d", rep.NetSurplusCents)
		}
	})
}
