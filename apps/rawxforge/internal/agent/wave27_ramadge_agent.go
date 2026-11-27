package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/ramadge"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcSynthesizeHostRamadgeSupervisor(_ context.Context, req SynthesizeHostRamadgeSupervisorReq) (SynthesizeHostRamadgeSupervisorResp, error) {
	rep, err := ramadge.SynthesizeSupremalSupervisor(req.Spec)
	if err != nil {
		return SynthesizeHostRamadgeSupervisorResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ramadge synthesizer: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "ramadge-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostRamadgeSupervisorResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
