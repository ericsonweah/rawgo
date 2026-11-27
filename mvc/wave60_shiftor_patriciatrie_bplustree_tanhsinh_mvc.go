package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
	"github.com/ericsonweah/rawgo/primitives/tanhsinh"
)

// Wave60AssuranceBundle composes all four Wave 60 standalone RawGo primitives through public APIs.
type Wave60AssuranceBundle struct {
	ShiftOr      *shiftor.ShiftOrReport       `json:"shiftor"`
	PatriciaTrie *patriciatrie.PatriciaReport `json:"patriciatrie"`
	BPlusTree    *bplustree.BPlusReport       `json:"bplustree"`
	TanhSinh     *tanhsinh.TanhSinhReport     `json:"tanhsinh"`
	AllPassed    bool                         `json:"all_passed"`
}

// VerifyWave60Assurance executes all four Wave 60 mathematical certifiers in-process.
func VerifyWave60Assurance(
	soSpec shiftor.ShiftOrSpec,
	ptSpec patriciatrie.PatriciaSpec,
	bpSpec bplustree.BPlusSpec,
	tsSpec tanhsinh.TanhSinhSpec,
) (*Wave60AssuranceBundle, error) {
	soRep, err := shiftor.CertifyShiftOr(soSpec)
	if err != nil {
		return nil, err
	}
	ptRep, err := patriciatrie.CertifyPatriciaTrie(ptSpec)
	if err != nil {
		return nil, err
	}
	bpRep, err := bplustree.ScanBPlusTree(bpSpec)
	if err != nil {
		return nil, err
	}
	tsRep, err := tanhsinh.SolveTanhSinh(tsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave60AssuranceBundle{
		ShiftOr:      soRep,
		PatriciaTrie: ptRep,
		BPlusTree:    bpRep,
		TanhSinh:     tsRep,
		AllPassed:    soRep.GateShiftOrSafe && ptRep.GatePatriciaSafe && bpRep.GateBPlusSafe && tsRep.GateTanhSinhSafe,
	}, nil
}
