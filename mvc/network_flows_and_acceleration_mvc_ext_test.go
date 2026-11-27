// Domain MVC Verification Suite: Minimum-Cost/Maximum Flow Scaling, Bit-Parallel Matching & Nonlinear Sequence Acceleration.
package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
)

func TestWave85MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave85Assurance(mvc.DefaultWave85AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave85Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 564 {
		t.Fatalf("unexpected Wave 85 bundle: %+v", bundle)
	}
}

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

func TestWave91MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave91Assurance(mvc.DefaultWave91AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave91Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 588 {
		t.Fatalf("unexpected Wave 91 MVC bundle: %+v", bundle)
	}
}

func TestWave93MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave93Assurance(mvc.DefaultWave93AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave93Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 596 {
		t.Fatalf("unexpected Wave 93 MVC bundle: %+v", bundle)
	}
}
