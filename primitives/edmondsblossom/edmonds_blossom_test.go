package edmondsblossom

import "testing"

func TestCertifyEdmondsBlossomPresets(t *testing.T) {
	t.Run("certified_blossom_perfect_failover_paired", func(t *testing.T) {
		spec := PresetEdmondsBlossomSpec("certified_blossom_perfect_failover_paired", "prod-8host-blossom")
		rep, err := CertifyEdmondsBlossomMatching(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "CERTIFIED_BLOSSOM_PERFECT_FAILOVER_PAIRED" || !rep.GateBlossomSafe {
			t.Fatalf("expected CERTIFIED_BLOSSOM_PERFECT_FAILOVER_PAIRED, got %+v", rep)
		}
		if rep.MaxMatchingCardinality != 4 || rep.BlossomsContracted < 1 || !rep.TutteBergeEqualityOK || !rep.ValidDisjointMatchingOK {
			t.Fatalf("expected 4 pairs via >=1 odd blossom contraction and Tutte-Berge equality, got %+v", rep)
		}
	})

	t.Run("odd_blossom_single_exposed_warn", func(t *testing.T) {
		spec := PresetEdmondsBlossomSpec("odd_blossom_single_exposed_warn", "warn-10host-blossom")
		rep, err := CertifyEdmondsBlossomMatching(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "WARN_ODD_COMPONENT_EXPOSED_STANDBY" || !rep.GateBlossomSafe || !rep.TutteBergeEqualityOK {
			t.Fatalf("expected WARN_ODD_COMPONENT_EXPOSED_STANDBY with Tutte-Berge equality, got %+v", rep)
		}
	})

	t.Run("tutte_deficiency_quorum_breach", func(t *testing.T) {
		spec := PresetEdmondsBlossomSpec("tutte_deficiency_quorum_breach", "breach-star-blossom")
		rep, err := CertifyEdmondsBlossomMatching(spec)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != "VIOLATED_TUTTE_BERGE_DEFICIENCY_BREACH" || rep.GateBlossomSafe || rep.TutteBergeDeficiency != 4 {
			t.Fatalf("expected VIOLATED_TUTTE_BERGE_DEFICIENCY_BREACH with deficiency=4, got %+v", rep)
		}
	})
}
