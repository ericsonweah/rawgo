package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/gausschebyshev"
	"github.com/ericsonweah/rawgo/primitives/inducedsa"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
)

func TestWave67MVCComposition(t *testing.T) {
	bundle, err := VerifyWave67Assurance(
		galilgiancarlo.PresetGalilGiancarloSpec("certified_galil_giancarlo_4n3_clean", "mvc-gg-488"),
		tarjanvishkin.PresetTarjanVishkinSpec("certified_tarjan_vishkin_open_ear_optimal", "mvc-tv-489"),
		inducedsa.PresetInducedSASpec("certified_induced_sa_lms_490_clean", "mvc-isa-490"),
		gausschebyshev.PresetGaussChebyshevSpec("certified_gauss_chebyshev_arcsine_optimal", "mvc-gc-491"),
	)
	if err != nil {
		t.Fatalf("VerifyWave67Assurance error: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.GalilGiancarlo.FourThirdsBoundVerifiedOK || !bundle.TarjanVishkin.WhitneyOpenEarValidOK || !bundle.InducedSA.DirectSuffixOracleExactOK || !bundle.GaussChebyshev.MomentExact2NMinus1OK {
		t.Fatalf("unexpected invariant failure in Wave67AssuranceBundle: %+v", bundle)
	}
}
