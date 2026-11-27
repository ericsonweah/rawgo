package qrhouseholder

import "testing"

func TestFactorizeAndSolveRRQRPresets(t *testing.T) {
	t.Run("certified_rrqr_full_rank_orthogonal", func(t *testing.T) {
		spec := PresetQRHouseholderSpec("certified_rrqr_full_rank_orthogonal", "prod-5sensor-rrqr")
		rep, err := FactorizeAndSolveRRQR(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_RRQR_FULL_RANK_ORTHOGONAL" || !rep.GateOrthogonalSafe {
			t.Fatalf("expected CERTIFIED_RRQR_FULL_RANK_ORTHOGONAL, got %+v", rep)
		}
		if rep.NumericalRankR != 5 || rep.PrunedCollinearSensors != 0 {
			t.Fatalf("expected full rank 5/5, got rank=%d pruned=%d", rep.NumericalRankR, rep.PrunedCollinearSensors)
		}
		if !rep.OrthogonalityVerified || !rep.BackwardStabilityVerified || !rep.NormalResidualOrthogonalOK {
			t.Fatalf("expected orthogonality, backward stability & normal-residual orthogonality: %+v", rep)
		}
	})

	t.Run("collinear_duplicate_sensors_pruned_warn", func(t *testing.T) {
		spec := PresetQRHouseholderSpec("collinear_duplicate_sensors_pruned_warn", "collinear-rrqr")
		rep, err := FactorizeAndSolveRRQR(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_COLLINEAR_SENSORS_PRUNED" || !rep.GateOrthogonalSafe {
			t.Fatalf("expected WARN_COLLINEAR_SENSORS_PRUNED, got %+v", rep)
		}
		if rep.NumericalRankR != 3 || rep.PrunedCollinearSensors != 2 {
			t.Fatalf("expected rank 3/5 with 2 collinear sensors pruned, got rank=%d pruned=%d", rep.NumericalRankR, rep.PrunedCollinearSensors)
		}
	})

	t.Run("ill_conditioned_corrupted_telemetry_breach", func(t *testing.T) {
		spec := PresetQRHouseholderSpec("ill_conditioned_corrupted_telemetry_breach", "corrupted-rrqr")
		rep, err := FactorizeAndSolveRRQR(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_ILL_CONDITIONED_OR_RESIDUAL_BREACH" || rep.GateOrthogonalSafe {
			t.Fatalf("expected VIOLATED_ILL_CONDITIONED_OR_RESIDUAL_BREACH, got %+v", rep)
		}
	})
}
