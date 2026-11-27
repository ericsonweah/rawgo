package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/booth"
	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/thiele"
)

func TestWave73MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave73Assurance(
		fjs.PresetFJSSpec("certified_fjs_clean", "mvc-fjs"),
		nagamochiibaraki.PresetNagamochiIbarakiSpec("certified_nagamochi_resilient", "mvc-ni"),
		booth.PresetBoothSpec("certified_booth_clean", "mvc-booth"),
		thiele.PresetThieleSpec("certified_thiele_optimal", "mvc-thiele"),
	)
	if err != nil {
		t.Fatalf("VerifyWave73Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 516 {
		t.Fatalf("unexpected Wave 73 bundle: %+v", bundle)
	}
}
