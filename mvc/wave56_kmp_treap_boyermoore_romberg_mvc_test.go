package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/boyermoore"
	"github.com/ericsonweah/rawgo/primitives/kmp"
	"github.com/ericsonweah/rawgo/primitives/romberg"
	"github.com/ericsonweah/rawgo/primitives/treap"
)

func TestWave56MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave56Assurance(
		kmp.PresetKMPSpec("certified_kmp_border_frame_sync_clean", "mvc-kmp-ok"),
		treap.PresetTreapSpec("certified_treap_splitmix_logarithmic_optimal", "mvc-treap-ok"),
		boyermoore.PresetBoyerMooreSpec("certified_boyer_moore_sublinear_telemetry_clean", "mvc-bm-ok"),
		romberg.PresetRombergSpec("certified_romberg_richardson_tableau_optimal", "mvc-romberg-ok"),
	)
	if err != nil {
		t.Fatalf("VerifyWave56Assurance certified failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected AllPassed=true on certified Wave 56 bundle: %+v", okBundle)
	}

	breachBundle, err := VerifyWave56Assurance(
		kmp.PresetKMPSpec("critical_frame_desync_or_ioc_breach", "mvc-kmp-brk"),
		treap.PresetTreapSpec("degenerate_monotone_priority_spine_breach", "mvc-treap-brk"),
		boyermoore.PresetBoyerMooreSpec("critical_oom_corruption_signature_breach", "mvc-bm-brk"),
		romberg.PresetRombergSpec("sustained_demand_surge_budget_cap_breach", "mvc-romberg-brk"),
	)
	if err != nil {
		t.Fatalf("VerifyWave56Assurance breach failed: %v", err)
	}
	if breachBundle.AllPassed {
		t.Fatalf("expected AllPassed=false on breach Wave 56 bundle")
	}
}
