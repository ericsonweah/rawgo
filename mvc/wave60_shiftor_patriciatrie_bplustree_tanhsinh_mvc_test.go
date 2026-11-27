package mvc

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
	"github.com/ericsonweah/rawgo/primitives/tanhsinh"
)

func TestWave60MVCComposition(t *testing.T) {
	bundle, err := VerifyWave60Assurance(
		shiftor.PresetShiftOrSpec("certified_shiftor_bitparallel_stream_clean", "mvc-shiftor"),
		patriciatrie.PresetPatriciaSpec("certified_patricia_critbit_lpm_optimal", "mvc-patriciatrie"),
		bplustree.PresetBPlusSpec("certified_bplustree_linked_leaf_clean", "mvc-bplustree"),
		tanhsinh.PresetTanhSinhSpec("certified_tanhsinh_double_exp_optimal", "mvc-tanhsinh"),
	)
	if err != nil {
		t.Fatalf("VerifyWave60Assurance failed: %v", err)
	}
	if !bundle.AllPassed {
		t.Fatalf("expected AllPassed=true, got %+v", bundle)
	}
	if !bundle.ShiftOr.BitMaskWidthBoundOK || !bundle.PatriciaTrie.ZeroUnaryBranchNodesOK || !bundle.BPlusTree.LinkedLeafRangeExactOK || !bundle.TanhSinh.EndpointSingularityExactOK {
		t.Fatalf("expected all Wave 60 mathematical invariants verified, got so=%+v pt=%+v bp=%+v ts=%+v",
			bundle.ShiftOr, bundle.PatriciaTrie, bundle.BPlusTree, bundle.TanhSinh)
	}
}
