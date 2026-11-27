package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/aatree"
	"github.com/ericsonweah/rawgo/primitives/bndm"
	"github.com/ericsonweah/rawgo/primitives/gausslobatto"
	"github.com/ericsonweah/rawgo/primitives/kasai"
)

func TestWave61MVCComposition(t *testing.T) {
	bundle, err := VerifyWave61Assurance(
		bndm.PresetBNDMSpec("certified_bndm_backward_dawg_clean", "mvc-bndm"),
		aatree.PresetAATreeSpec("certified_aatree_skew_split_optimal", "mvc-aatree"),
		kasai.PresetKasaiSpec("certified_kasai_lcp_telemetry_clean", "mvc-kasai"),
		gausslobatto.PresetGaussLobattoSpec("certified_gauss_lobatto_endpoint_optimal", "mvc-gausslobatto"),
	)
	if err != nil {
		t.Fatalf("VerifyWave61Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.BNDM.SublinearByteSkipVerified || !bundle.AATree.NoLeftHorizontalLinksOK || !bundle.Kasai.LinearTwoNBoundOK || !bundle.GaussLobatto.Degree5And9ExactOK {
		t.Fatalf("expected all Wave 61 mathematical invariants verified, got bn=%+v aa=%+v ks=%+v gl=%+v",
			bundle.BNDM, bundle.AATree, bundle.Kasai, bundle.GaussLobatto)
	}
}
