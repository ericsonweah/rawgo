package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/choreography"
	"github.com/ericsonweah/rawgo/primitives/rhmpc"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcOptimizeHostRHMPC(_ context.Context, req OptimizeHostRHMPCReq) (OptimizeHostRHMPCResp, error) {
	rep, err := rhmpc.OptimizeRecedingHorizonMPC(req.Spec)
	if err != nil {
		return OptimizeHostRHMPCResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "receding-horizon mpc: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "rhmpc-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return OptimizeHostRHMPCResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCompileHostChoreography(_ context.Context, req CompileHostChoreographyReq) (CompileHostChoreographyResp, error) {
	rep, err := choreography.CompileAndVerifyChoreography(req.Spec)
	if err != nil {
		return CompileHostChoreographyResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "mpst choreography compiler: %v", err)
	}

	dir := filepath.Join(ha.HostDir, "choreography-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CompileHostChoreographyResp{
		HostID:      ha.HostID,
		ReceiptPath: receiptPath,
		Report:      *rep,
	}, nil
}
