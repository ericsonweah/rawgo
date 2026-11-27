package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/aitken"
	"github.com/ericsonweah/rawgo/primitives/gcr"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
)

func TestWave55MVCComposition(t *testing.T) {
	okBundle, err := VerifyWave55Assurance(
		ahocorasick.PresetAhoCorasickSpec("certified_aho_corasick_clean_audit_stream", "mvc-ahc-ok"),
		splaytree.PresetSplayTreeSpec("certified_splay_working_set_zipf_optimal", "mvc-splay-ok"),
		gcr.PresetGCRSpec("certified_gcr_eisenstat_ata_ortho_optimal", "mvc-gcr-ok"),
		aitken.PresetAitkenSpec("certified_aitken_wynn_epsilon_optimal", "mvc-aitken-ok"),
	)
	if err != nil {
		t.Fatalf("VerifyWave55Assurance certified failed: %v", err)
	}
	if !okBundle.AllPassed {
		t.Fatalf("expected AllPassed=true on certified Wave 55 bundle: %+v", okBundle)
	}

	breachBundle, err := VerifyWave55Assurance(
		ahocorasick.PresetAhoCorasickSpec("critical_ioc_multi_pattern_intrusion_breach", "mvc-ahc-brk"),
		splaytree.PresetSplayTreeSpec("adversarial_deep_comb_latency_cap_breach", "mvc-splay-brk"),
		gcr.PresetGCRSpec("indefinite_zero_ap_breakdown_or_stagnation_breach", "mvc-gcr-brk"),
		aitken.PresetAitkenSpec("divergent_or_surge_fixed_point_cap_breach", "mvc-aitken-brk"),
	)
	if err != nil {
		t.Fatalf("VerifyWave55Assurance breach failed: %v", err)
	}
	if breachBundle.AllPassed {
		t.Fatalf("expected AllPassed=false on breach Wave 55 bundle")
	}
}
