package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/kalmanukf"
	"github.com/ericsonweah/rawgo/primitives/waldsequential"
)

func TestWave36MVCComposition(t *testing.T) {
	bundle, err := VerifyWave36Assurance(
		gittinsindex.PresetGittinsIndexSpec("certified_gittins_whittle_canary_optimal", "mvc-gittins-v40"),
		birkhoffvon.PresetBirkhoffSwitchSpec("certified_birkhoff_clos_schedule_exact", "mvc-birkhoff-v40"),
		waldsequential.PresetWaldSPRTSpec("certified_clean_canary_early_accept", "mvc-wald-v40"),
		kalmanukf.PresetKalmanUKFSpec("certified_ukf_nonlinear_sigma_solvent", "mvc-ukf-v40"),
	)
	if err != nil {
		t.Fatalf("VerifyWave36Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected Wave36AssuranceBundle.AllPassed=true, got %+v", bundle)
	}
}
