package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/gausskronrod"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/suffixautomaton"
)

func TestWave58MVCComposition(t *testing.T) {
	bundle, err := VerifyWave58Assurance(
		horspool.PresetHorspoolSpec("certified_horspool_sublinear_stream_clean", "mvc-horspool"),
		avltree.PresetAVLTreeSpec("certified_avl_balanced_interpop_optimal", "mvc-avltree"),
		suffixautomaton.PresetSuffixAutomatonSpec("certified_suffix_automaton_dawg_clean", "mvc-suffixautomaton"),
		gausskronrod.PresetGaussKronrodSpec("certified_gauss_kronrod_g7k15_optimal", "mvc-gausskronrod"),
	)
	if err != nil {
		t.Fatalf("VerifyWave58Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.Horspool.SublinearByteSkipVerified || !bundle.AVLTree.StrictAVLBalanceVerified || !bundle.SuffixAutomaton.DistinctSubstringsExactOK || !bundle.GaussKronrod.PolynomialDegreeExactOK {
		t.Fatalf("expected all Wave 58 mathematical invariants verified, got hp=%+v avl=%+v sam=%+v gk=%+v",
			bundle.Horspool, bundle.AVLTree, bundle.SuffixAutomaton, bundle.GaussKronrod)
	}
}
