package ai

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/cic"
	"github.com/ericsonweah/rawgo/primitives/pomdp"
)

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the ai pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rep1, err := cic.VerifyDependentGovernanceProof(cic.DependentGovernanceSpec{})
	if err != nil {
		return nil, err
	}
	spec2 := pomdp.PresetPOMDPSpec("", "standalone-showcase")
	rep2, err := pomdp.SolvePOMDPBeliefPlan(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack": "ai",
		"cic": rep1,
		"pomdp": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}
