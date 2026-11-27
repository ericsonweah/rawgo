package commerce

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/vcgmech"
)

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the commerce pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := weintraubcyclecanceling.PresetWeintraubCycleSpec("", "standalone-showcase")
	rep1, err := weintraubcyclecanceling.CertifyWeintraubCycle(spec1)
	if err != nil {
		return nil, err
	}
	spec2 := vcgmech.PresetClearingSpec("", "standalone-showcase")
	rep2, err := vcgmech.ClearVCGMechanism(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack": "commerce",
		"weintraubcyclecanceling": rep1,
		"vcgmech": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}
