package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcSolveHostHungarianAssignment(_ context.Context, req SolveHostHungarianAssignmentReq) (SolveHostHungarianAssignmentResp, error) {
	rep, err := hungarian.SolveHungarianAssignment(req.Spec)
	if err != nil {
		return SolveHostHungarianAssignmentResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "hungarian assignment: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "hungarian-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SolveHostHungarianAssignmentResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcOptimizeHostLagrangianDual(_ context.Context, req OptimizeHostLagrangianDualReq) (OptimizeHostLagrangianDualResp, error) {
	rep, err := lagrangiandual.SolveLagrangianDual(req.Spec)
	if err != nil {
		return OptimizeHostLagrangianDualResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "lagrangiandual coupling: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "lagrangiandual-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return OptimizeHostLagrangianDualResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
