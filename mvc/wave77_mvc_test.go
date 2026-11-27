package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/gusfieldtandem"
	"github.com/ericsonweah/rawgo/primitives/weniger"
)

func TestWave77MVCComposition(t *testing.T) {
	bundle, err := VerifyWave77Assurance(
		breslauercolussimignosi.PresetBreslauerColussiMignosiSpec("clean_constant_space_elf", "mvc-bcm"),
		goldbergrao.PresetGoldbergRaoSpec("resilient_binary_blocking_trunk", "mvc-gbr-530"),
		gusfieldtandem.PresetGusfieldTandemSpec("squarefree_span_pipeline", "mvc-gtd"),
		weniger.PresetWenigerSpec("resummed_euler_burst_sla", "mvc-weniger"),
	)
	if err != nil {
		t.Fatalf("VerifyWave77Assurance failed: %v", err)
	}
	if bundle.HighestOrdinal != 532 || !bundle.AllPassed {
		t.Fatalf("expected HighestOrdinal=532 and AllPassed=true, got %+v", bundle)
	}
	if bundle.BreslauerColussiMignosi.PrimitiveOrdinal != 529 || bundle.GoldbergRao.PrimitiveOrdinal != 530 ||
		bundle.GusfieldTandem.PrimitiveOrdinal != 531 || bundle.Weniger.PrimitiveOrdinal != 532 {
		t.Fatalf("unexpected ordinals in Wave77AssuranceBundle: %+v", bundle)
	}
}
