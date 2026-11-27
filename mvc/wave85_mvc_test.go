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
