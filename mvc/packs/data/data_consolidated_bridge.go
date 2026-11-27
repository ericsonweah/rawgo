package data

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/bplustree"
	"github.com/ericsonweah/rawgo/primitives/kasai"
)

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the data pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := bplustree.PresetBPlusSpec("", "standalone-showcase")
	rep1, err := bplustree.ScanBPlusTree(spec1)
	if err != nil {
		return nil, err
	}
	spec2 := kasai.PresetKasaiSpec("", "standalone-showcase")
	rep2, err := kasai.ScanKasaiLCP(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack": "data",
		"bplustree": rep1,
		"kasai": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}
