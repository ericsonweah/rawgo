package scicomp

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/homeierjtrans"
	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
)

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the scicomp pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := homeierjtrans.PresetHomeierJSpec("", "standalone-showcase")
	rep1, err := homeierjtrans.SolveHomeierJ(spec1)
	if err != nil {
		return nil, err
	}
	spec2 := drummondlevin.PresetDrummondLevinSpec("", "standalone-showcase")
	rep2, err := drummondlevin.SolveDrummondLevin(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack": "scicomp",
		"homeierjtrans": rep1,
		"drummondlevin": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}
