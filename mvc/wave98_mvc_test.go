package mvc

import "testing"

func TestWave98MVCComposition(t *testing.T) {
	bundle, err := VerifyWave98Assurance(DefaultWave98AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave98Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.SchemaV102Ready || bundle.HighestOrdinal != 616 {
		t.Fatalf("unexpected Wave 98 MVC bundle: %+v", bundle)
	}
}
