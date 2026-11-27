package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
	"github.com/ericsonweah/rawgo/primitives/twoway"
)

func TestWave59MVCComposition(t *testing.T) {
	bundle, err := VerifyWave59Assurance(
		sundaysearch.PresetSundaySpec("certified_sunday_quicksearch_stream_clean", "mvc-sundaysearch"),
		redblack.PresetRedBlackSpec("certified_redblack_interpop_balanced", "mvc-redblack"),
		twoway.PresetTwoWaySpec("certified_twoway_critical_factorization_clean", "mvc-twoway"),
		clenshawcurtis.PresetClenshawCurtisSpec("certified_clenshaw_curtis_spectral_optimal", "mvc-clenshawcurtis"),
	)
	if err != nil {
		t.Fatalf("VerifyWave59Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.SundaySearch.MaxShiftMPlus1Verified || !bundle.RedBlack.UniformBlackHeightOK || !bundle.TwoWay.TwoNComparisonBoundOK || !bundle.ClenshawCurtis.ChebyshevDegreeExactOK {
		t.Fatalf("expected all Wave 59 mathematical invariants verified, got sun=%+v rb=%+v tw=%+v cc=%+v",
			bundle.SundaySearch, bundle.RedBlack, bundle.TwoWay, bundle.ClenshawCurtis)
	}
}
