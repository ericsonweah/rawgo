package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cegar"
	"github.com/ericsonweah/rawgo/primitives/cmdp"
	"github.com/ericsonweah/rawgo/primitives/maxplus"
	"github.com/ericsonweah/rawgo/primitives/mirrorprox"
)

func TestWave31MVCComposition(t *testing.T) {
	bundle, err := VerifyWave31Assurance(
		maxplus.PresetMaxPlusSpec("certified_sub_sla_tropical_pipeline", "mvc-maxplus"),
		cmdp.PresetCMDPSpec("certified_slater_interior_cmdp_policy", "mvc-cmdp"),
		cegar.PresetCEGARSpec("certified_fenced_epoch_cegar_inductive", "mvc-cegar"),
		mirrorprox.PresetMirrorProxSpec("certified_kl_simplex_minimax_equilibrium", "mvc-mirrorprox"),
	)
	if err != nil {
		t.Fatalf("VerifyWave31Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got maxplus=%s cmdp=%s cegar=%s mirrorprox=%s",
			bundle.MaxPlus.Verdict, bundle.CMDP.Verdict, bundle.CEGAR.Verdict, bundle.MirrorProx.Verdict)
	}
}
