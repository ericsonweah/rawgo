package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
)

func TestWave91MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave91Assurance(mvc.DefaultWave91AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave91Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 588 {
		t.Fatalf("unexpected Wave 91 MVC bundle: %+v", bundle)
	}
}
