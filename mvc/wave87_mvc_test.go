package mvc

import "testing"

func TestWave87MVCComposition(t *testing.T) {
	bundle, err := VerifyWave87Assurance(DefaultWave87AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave87Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 572 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=572, got %+v", bundle)
	}
	if bundle.SleatorTarjanFlow == nil || bundle.SleatorTarjanFlow.PrimitiveOrdinal != 570 {
		t.Fatalf("expected 570th milestone SleatorTarjanFlow report, got %+v", bundle.SleatorTarjanFlow)
	}
}
