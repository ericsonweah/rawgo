package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
)

func TestWave93MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave93Assurance(mvc.DefaultWave93AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave93Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 596 {
		t.Fatalf("unexpected Wave 93 MVC bundle: %+v", bundle)
	}
}
