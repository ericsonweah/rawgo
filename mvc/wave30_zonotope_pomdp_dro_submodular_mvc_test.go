package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/submodular"
	"github.com/ericsonweah/rawgo/primitives/wassersteindro"
	"github.com/ericsonweah/rawgo/primitives/zonotope"
)

func TestWave30MVCComposition(t *testing.T) {
	bundle, err := VerifyWave30Assurance(
		zonotope.PresetZonotopeSpec("certified_damped_host_zonotope_tube", "mvc-zono"),
		pomdp.PresetPOMDPSpec("certified_high_confidence_canary_promote", "mvc-pomdp"),
		wassersteindro.PresetWassersteinDROSpec("certified_kantorovich_ball_hedged", "mvc-dro"),
		submodular.PresetSubmodularSpec("certified_lazy_greedy_high_coverage", "mvc-submod"),
	)
	if err != nil {
		t.Fatalf("VerifyWave30Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got zono=%s pomdp=%s dro=%s submod=%s",
			bundle.Zonotope.Verdict, bundle.POMDP.Verdict, bundle.WassersteinDRO.Verdict, bundle.Submodular.Verdict)
	}
}
