package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
)

func TestWave86MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave86Assurance(mvc.DefaultWave86AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave86Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 568 {
		t.Fatalf("unexpected Wave 86 bundle: %+v", bundle)
	}
	if bundle.GalilPark.PrimitiveOrdinal != 565 || bundle.GabowScaling.PrimitiveOrdinal != 566 ||
		bundle.BadkobehRuns.PrimitiveOrdinal != 567 || bundle.SidiDTrans.PrimitiveOrdinal != 568 {
		t.Fatalf("ordinal mismatch in Wave 86 bundle: %+v", bundle)
	}
}
