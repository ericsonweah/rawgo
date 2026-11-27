package mvc

import "testing"

func TestWave95MVCComposition(t *testing.T) {
	bundle, err := VerifyWave95Assurance(DefaultWave95AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave95Assurance error: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 604 {
		t.Fatalf("expected AllPassed=true, HighestOrdinal=604; got %+v", bundle)
	}
}
