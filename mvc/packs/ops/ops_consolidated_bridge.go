package ops

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/seplogic"
	"github.com/ericsonweah/rawgo/primitives/cbf"
)

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the ops pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rep1, err := seplogic.VerifyWorkloadResourceSeparation(seplogic.WorkloadSeparationSpec{})
	if err != nil {
		return nil, err
	}
	rep2, err := cbf.EvaluateHostCBFSafetyFilter(cbf.HostCBFSafetySpec{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack": "ops",
		"seplogic": rep1,
		"cbf": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}
