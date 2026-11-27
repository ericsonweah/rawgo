package mvc

import "testing"

func TestWave89MVCComposition(t *testing.T) {
	bundle, err := VerifyWave89Assurance(DefaultWave89AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave89Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 580 || !bundle.Milestone580Reached {
		t.Fatalf("expected Wave 89 580th Milestone bundle AllPassed=true, got %+v", bundle)
	}
}
