package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/hjireach"
	"github.com/ericsonweah/rawgo/primitives/relalg"
	"github.com/ericsonweah/rawgo/primitives/roughpath"
	"github.com/ericsonweah/rawgo/primitives/vcgmech"
)

func TestWave25MVCComposition(t *testing.T) {
	bundle, err := VerifyWave25Assurance(
		relalg.PresetRewriteSpec("certified_zero_downtime_view_rewrite", "mvc-relalg"),
		hjireach.PresetHostHJISpec("certified_backward_safe_canary", "mvc-hji", 0),
		roughpath.PresetSignatureSpec("stationary_reparameterized_baseline", "mvc-roughpath", 0),
		vcgmech.PresetClearingSpec("certified_clarke_pivot_burst_clearing", "mvc-vcg"),
	)
	if err != nil {
		t.Fatalf("VerifyWave25Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected all 4 Wave 25 gates passed, got rel=%s hji=%s rp=%s vcg=%s",
			bundle.RelAlg.Verdict, bundle.HJIReach.Verdict, bundle.RoughPath.Verdict, bundle.VCGMech.Verdict)
	}

	failBundle, err := VerifyWave25Assurance(
		relalg.PresetRewriteSpec("join_cartesian_drift_rewrite", "mvc-relalg-fail"),
		hjireach.PresetHostHJISpec("unavoidable_adversarial_reach_breach", "mvc-hji-fail", 0),
		roughpath.PresetSignatureSpec("cascading_tensor_regime_break", "mvc-rp-fail", 0),
		vcgmech.PresetClearingSpec("first_price_strategic_shade_exploit", "mvc-vcg-fail"),
	)
	if err != nil {
		t.Fatalf("VerifyWave25Assurance failure drills erred: %v", err)
	}
	if failBundle.AllPassed || failBundle.RelAlg.GatePassed || failBundle.HJIReach.GateAllowed || failBundle.RoughPath.GateHealthy || failBundle.VCGMech.GatePassed {
		t.Fatalf("expected all 4 fault drills rejected")
	}
}
