package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/branchbound"
	"github.com/ericsonweah/rawgo/primitives/pontryagin"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcSolveHostBranchBound(_ context.Context, req SolveHostBranchBoundReq) (SolveHostBranchBoundResp, error) {
	rep, err := branchbound.SolveBranchBoundMILP(req.Spec)
	if err != nil {
		return SolveHostBranchBoundResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "branchbound milp: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "branchbound-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SolveHostBranchBoundResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcSynthesizeHostPontryagin(_ context.Context, req SynthesizeHostPontryaginReq) (SynthesizeHostPontryaginResp, error) {
	rep, err := pontryagin.SynthesizePontryaginAutoscaler(req.Spec)
	if err != nil {
		return SynthesizeHostPontryaginResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "pontryagin pmp: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "pontryagin-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostPontryaginResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
