package mvc

import "testing"

func TestWave96MVCComposition(t *testing.T) {
	bundle, err := VerifyWave96Assurance(DefaultWave96AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave96Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.SchemaV100Milestone || bundle.HighestOrdinal != 608 {
		t.Fatalf("unexpected Wave 96 MVC bundle: %+v", bundle)
	}
}
