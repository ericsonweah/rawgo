// Domain MVC Verification Suite: Exact/Approximate Stringology, Periodic Runs Combinatorics & Network Flow Assurance (Part I).
package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/crochemore"
	"github.com/ericsonweah/rawgo/primitives/floaterhormann"
	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/gusfieldtandem"
	"github.com/ericsonweah/rawgo/primitives/jeuring"
	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
	"github.com/ericsonweah/rawgo/primitives/kolpakovkucherov"
	"github.com/ericsonweah/rawgo/primitives/levinu"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
	"github.com/ericsonweah/rawgo/primitives/remez"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
	"github.com/ericsonweah/rawgo/primitives/weniger"
	"github.com/ericsonweah/rawgo/primitives/wynnepsilon"
)

func TestWave70MVCComposition(t *testing.T) {
	bundle, err := VerifyWave70Assurance(
		smithsearch.PresetSmithSearchSpec("certified_smith_dualstride_clean", "mvc-smith-501"),
		kargerstein.PresetKargerSteinSpec("certified_kargerstein_fastcut_resilient", "mvc-ks-502"),
		crochemore.PresetCrochemoreSpec("certified_crochemore_partition_clean", "mvc-croch-503"),
		remez.PresetRemezSpec("certified_remez_minimax_optimal", "mvc-remez-504"),
	)
	if err != nil {
		t.Fatalf("VerifyWave70Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 504 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=504, got %+v", bundle)
	}
}

func TestWave71MVCComposition(t *testing.T) {
	bundle, err := VerifyWave71Assurance(
		berryravindran.PresetBerryRavindranSpec("certified_berryravindran_clean", "mvc-br-505"),
		gusfield.PresetGusfieldSpec("certified_gusfield_allpairs_resilient", "mvc-gf-506"),
		kolpakovkucherov.PresetKolpakovSpec("certified_kolpakov_runs_clean", "mvc-kk-507"),
		floaterhormann.PresetFloaterHormannSpec("certified_floaterhormann_polefree_optimal", "mvc-fh-508"),
	)
	if err != nil {
		t.Fatalf("VerifyWave71Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 508 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=508, got %+v", bundle)
	}
}

func TestWave75MVCComposition(t *testing.T) {
	bundle, err := VerifyWave75Assurance(
		tunedbm.PresetTunedBMSpec("clean_elf_fleet", "mvc-tunedbm"),
		gabowmincut.PresetGabowMinCutSpec("hypercube_redundant_backbone", "mvc-gabow"),
		jeuring.PresetJeuringSpec("acyclic_trace_pipeline", "mvc-jeuring"),
		wynnepsilon.PresetWynnEpsilonSpec("convergent_sla_tail_forecast", "mvc-wynn"),
	)
	if err != nil {
		t.Fatalf("VerifyWave75Assurance failed: %v", err)
	}
	if bundle.HighestOrdinal != 524 || !bundle.AllPassed {
		t.Fatalf("expected HighestOrdinal=524 and AllPassed=true, got %+v", bundle)
	}
	if bundle.TunedBM.PrimitiveOrdinal != 521 || bundle.GabowMinCut.PrimitiveOrdinal != 522 ||
		bundle.Jeuring.PrimitiveOrdinal != 523 || bundle.WynnEpsilon.PrimitiveOrdinal != 524 {
		t.Fatalf("unexpected primitive ordinals in Wave75AssuranceBundle: %+v", bundle)
	}
}

func TestWave76MVCComposition(t *testing.T) {
	bundle, err := VerifyWave76Assurance(
		apostolicogiancarlo.PresetApostolicoGiancarloSpec("clean_host_kmod_table", "mvc-ag"),
		padbergrao.PresetPadbergRaoSpec("resilient_quorum_odd_cut", "mvc-pbr"),
		karpmillerrosenberg.PresetKarpMillerRosenbergSpec("unique_span_correlation", "mvc-kmr"),
		levinu.PresetLevinUSpec("convergent_logarithmic_sla_tail", "mvc-levinu"),
	)
	if err != nil {
		t.Fatalf("VerifyWave76Assurance failed: %v", err)
	}
	if bundle.HighestOrdinal != 528 || !bundle.AllPassed {
		t.Fatalf("expected HighestOrdinal=528 and AllPassed=true, got %+v", bundle)
	}
	if bundle.ApostolicoGiancarlo.PrimitiveOrdinal != 525 || bundle.PadbergRao.PrimitiveOrdinal != 526 ||
		bundle.KarpMillerRosenberg.PrimitiveOrdinal != 527 || bundle.LevinU.PrimitiveOrdinal != 528 {
		t.Fatalf("unexpected ordinals in Wave76AssuranceBundle: %+v", bundle)
	}
}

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
