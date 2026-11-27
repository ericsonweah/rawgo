// Domain MVC Verification Suite: Balanced/Dynamic Trees, Linear-Time Suffix/LCP Indexing & High-Order Numerical Quadrature.
package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/duval"
	"github.com/ericsonweah/rawgo/primitives/fejer"
	"github.com/ericsonweah/rawgo/primitives/nagamochi"
	"github.com/ericsonweah/rawgo/primitives/turbobm"
)

func TestWave68MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave68Assurance(
		turbobm.PresetTurboBMSpec("certified_turbo_bm_2n_clean", "mvc-turbobm-492"),
		nagamochi.PresetNagamochiSpec("certified_nagamochi_k_forest_optimal", "mvc-nagamochi-493"),
		duval.PresetDuvalSpec("certified_duval_cfl_lyndon_clean", "mvc-duval-494"),
		fejer.PresetFejerSpec("certified_fejer_positive_open_optimal", "mvc-fejer-495"),
	)
	if err != nil {
		t.Fatalf("VerifyWave68Assurance: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if bundle.TurboBM.Verdict != "CERTIFIED_TURBO_BM_2N_CLEAN" ||
		bundle.Nagamochi.Verdict != "CERTIFIED_NAGAMOCHI_K_FOREST_OPTIMAL" ||
		bundle.Duval.Verdict != "CERTIFIED_DUVAL_CFL_LYNDON_CLEAN" ||
		bundle.Fejer.Verdict != "CERTIFIED_FEJER_POSITIVE_OPEN_OPTIMAL" {
		t.Fatalf("unexpected verdicts in Wave 68 MVC bundle: %+v", bundle)
	}
}
