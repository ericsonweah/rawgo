package johnsonsapsp

import "testing"

func TestCertifyJohnsonsAPSPPresets(t *testing.T) {
	t.Run("certified_johnson_apsp_potential_balanced", func(t *testing.T) {
		spec := PresetJohnsonsAPSPSpec("certified_johnson_apsp_potential_balanced", "prod-6pop-johnson")
		rep, err := CertifyJohnsonsAPSP(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_JOHNSON_APSP_DIAMETER_SAFE" || !rep.GateAPSPVerified {
			t.Fatalf("expected CERTIFIED_JOHNSON_APSP_DIAMETER_SAFE, got %+v", rep)
		}
		if !rep.ReweightingNonNegativeOK || !rep.TriangleInequalityVerified || !rep.AllPairsConnectedVerified || rep.NegativeArcsCount < 2 {
			t.Fatalf("expected non-negative reweighting & triangle inequality on signed graph, got %+v", rep)
		}
	})

	t.Run("rebate_detour_diameter_graze_warn", func(t *testing.T) {
		spec := PresetJohnsonsAPSPSpec("rebate_detour_diameter_graze_warn", "warn-detour-johnson")
		rep, err := CertifyJohnsonsAPSP(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_APSP_DIAMETER_NEAR_CEILING" || !rep.GateAPSPVerified {
			t.Fatalf("expected WARN_APSP_DIAMETER_NEAR_CEILING, got %+v", rep)
		}
	})

	t.Run("negative_rebate_cycle_or_partition_breach", func(t *testing.T) {
		spec := PresetJohnsonsAPSPSpec("negative_rebate_cycle_or_partition_breach", "breach-cycle-johnson")
		rep, err := CertifyJohnsonsAPSP(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH" || rep.GateAPSPVerified || !rep.NegativeCycleDetected || rep.NegativeCycleWitness == "" {
			t.Fatalf("expected VIOLATED_NEGATIVE_CYCLE_OR_SLA_DIAMETER_BREACH with cycle witness, got %+v", rep)
		}
	})
}
