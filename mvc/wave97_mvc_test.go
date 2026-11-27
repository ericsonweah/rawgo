package mvc

import "testing"

func TestWave97MVCComposition(t *testing.T) {
	bundle, err := VerifyWave97Assurance(DefaultWave97AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave97Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.SchemaV101Ready || bundle.HighestOrdinal != 612 {
		t.Fatalf("unexpected Wave 97 MVC bundle: %+v", bundle)
	}
}
