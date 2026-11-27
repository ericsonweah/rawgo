package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/kellycriterion"
	"github.com/ericsonweah/rawgo/primitives/sinkhornbary"
)

func TestWave34MVCComposition(t *testing.T) {
	bundle, err := VerifyWave34Assurance(
		dantzigwolfe.PresetDantzigWolfeSpec("certified_column_gen_irup_optimal", "mvc-dw"),
		aumanncep.PresetAumannCEPSpec("certified_welfare_optimal_correlated_eq", "mvc-cep"),
		kellycriterion.PresetKellyCriterionSpec("certified_doob_supermartingale_fractional_kelly", "mvc-kly"),
		sinkhornbary.PresetSinkhornBarySpec("certified_coherent_multiregion_barycenter", "mvc-skb"),
	)
	if err != nil {
		t.Fatalf("VerifyWave34Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
}
