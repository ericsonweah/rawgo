package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
)

func TestWave88MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave88Assurance(mvc.DefaultWave88AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave88Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 576 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=576, got %+v", bundle)
	}
	if bundle.GasieniecGalil.PrimitiveOrdinal != 573 ||
		bundle.GoldbergBlocking.PrimitiveOrdinal != 574 ||
		bundle.RadoszewskiRuns.PrimitiveOrdinal != 575 ||
		bundle.BrezinskiEpsilon.PrimitiveOrdinal != 576 {
		t.Fatalf("unexpected primitive ordinals in Wave 88 bundle: %+v", bundle)
	}
}
