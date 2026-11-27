package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/levinutransform"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
)

func TestWave81MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave81Assurance(
		crochemorerytter.PresetCrochemoreRytterSpec("clean_prefix_cube_lsm", "mvc-cry-545"),
		preflowpush.PresetPreflowPushSpec("excess_scaling_fabric_optimal", "mvc-pfp-546"),
		bannaistirling.PresetBannaiStirlingSpec("clean_high_entropy_attractor", "mvc-bst-547"),
		levinutransform.PresetLevinUTransformSpec("levin_dm_horizon_equilibrium", "mvc-lvu-548"),
	)
	if err != nil {
		t.Fatalf("VerifyWave81Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 548 {
		t.Fatalf("unexpected Wave 81 bundle: %+v", bundle)
	}
}
