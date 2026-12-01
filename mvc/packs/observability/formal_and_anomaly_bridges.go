package observability

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/matrixprofile"
	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
)

// --- Consolidated from observability_consolidated_bridge.go ---

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the observability pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec1 := myersbitvector.PresetMyersBitVectorSpec("", "standalone-showcase")
	rep1, err := myersbitvector.CertifyMyersBitVector(spec1)
	if err != nil {
		return nil, err
	}
	rep2, err := matrixprofile.AnalyzeLatencyWaveformMatrixProfile(matrixprofile.MatrixProfileAnomalySpec{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":           "observability",
		"myersbitvector": rep1,
		"matrixprofile":  rep2,
		"all_certified":  rep1 != nil && rep2 != nil,
	}, nil
}
