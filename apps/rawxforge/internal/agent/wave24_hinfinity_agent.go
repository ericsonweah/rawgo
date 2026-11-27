package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/hinfinity"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcSynthesizeHostHInfinity(_ context.Context, req SynthesizeHostHInfinityReq) (SynthesizeHostHInfinityResp, error) {
	rep, err := hinfinity.SynthesizeHostHInfinityController(req.Spec)
	if err != nil {
		return SynthesizeHostHInfinityResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "hinfinity controller: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "hinfinity-syntheses")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.SynthesisID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostHInfinityResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
