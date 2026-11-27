package mvc

import "testing"

func TestWave92MVCComposition(t *testing.T) {
	bundle, err := VerifyWave92Assurance(DefaultWave92AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave92Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.Milestone590Reached || bundle.HighestOrdinal != 592 {
		t.Fatalf("unexpected Wave 92 MVC bundle: %+v", bundle)
	}
	if bundle.ColussiHancart.PrimitiveOrdinal != 589 ||
		bundle.GoldbergTarjanRadix.PrimitiveOrdinal != 590 ||
		bundle.MainLorentzSquares.PrimitiveOrdinal != 591 ||
		bundle.BrezinskiLevin.PrimitiveOrdinal != 592 {
		t.Fatalf("ordinal mismatch in Wave 92 MVC bundle: %+v", bundle)
	}
}
