package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
)

func TestWave84MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave84Assurance(mvc.DefaultWave84AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave84Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.Includes560Milestone || bundle.HighestOrdinal != 560 {
		t.Fatalf("expected 560th Milestone Wave 84 bundle to pass, got %+v", bundle)
	}
}
