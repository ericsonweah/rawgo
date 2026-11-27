package protocol

import (
	"context"

	"github.com/ericsonweah/rawgo/primitives/kat"
	"github.com/ericsonweah/rawgo/primitives/dijkstra"
)

// VerifyConsolidatedDomainPrimitives executes representative newly integrated standalone primitives for the protocol pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rep1, err := kat.VerifyPacketPipelineNetKAT(kat.NetKATPipelineSpec{})
	if err != nil {
		return nil, err
	}
	spec2 := dijkstra.PresetDijkstraSpec("", "standalone-showcase")
	rep2, err := dijkstra.CertifyDijkstraArborescence(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack": "protocol",
		"kat": rep1,
		"dijkstra": rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}
