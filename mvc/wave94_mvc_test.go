package mvc

import "testing"

func TestWave94MVCComposition(t *testing.T) {
	bundle, err := VerifyWave94Assurance(DefaultWave94AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave94Assurance error: %v", err)
	}
	if !bundle.AllPassed || !bundle.Milestone600Reached || bundle.HighestOrdinal != 600 {
		t.Fatalf("expected AllPassed=true, Milestone600Reached=true, HighestOrdinal=600; got %+v", bundle)
	}
}
