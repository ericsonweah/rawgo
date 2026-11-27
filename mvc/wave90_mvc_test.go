package mvc

import "testing"

func TestWave90MVCComposition(t *testing.T) {
	bundle, err := VerifyWave90Assurance(DefaultWave90AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave90Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 584 {
		t.Fatalf("expected Wave 90 (584 primitives) bundle AllPassed=true, got %+v", bundle)
	}
}
