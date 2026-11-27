package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/isotonicreg"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/thompsonsamp"
)

func TestWave37MVCComposition(t *testing.T) {
	bundle, err := VerifyWave37Assurance(
		hungarian.PresetHungarianSpec("certified_hungarian_nvlink_zero_gap", "mvc-hungarian-v41"),
		lagrangiandual.PresetLagrangianDualSpec("certified_lagrangian_zero_gap_coupled", "mvc-lagrangian-v41"),
		isotonicreg.PresetIsotonicRegSpec("certified_pava_monotone_calibrated_safe", "mvc-isotonic-v41"),
		thompsonsamp.PresetThompsonSampSpec("certified_thompson_conjugate_spot_optimal", "mvc-thompson-v41"),
	)
	if err != nil {
		t.Fatalf("VerifyWave37Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected Wave37AssuranceBundle.AllPassed=true, got %+v", bundle)
	}
}
