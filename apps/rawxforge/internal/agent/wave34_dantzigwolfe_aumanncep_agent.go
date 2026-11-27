package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/aumanncep"
	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcOptimizeHostDantzigWolfe(_ context.Context, req OptimizeHostDantzigWolfeReq) (OptimizeHostDantzigWolfeResp, error) {
	rep, err := dantzigwolfe.OptimizeDantzigWolfePacking(req.Spec)
	if err != nil {
		return OptimizeHostDantzigWolfeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "dantzigwolfe column generation: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "dantzigwolfe-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return OptimizeHostDantzigWolfeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCoordinateHostAumannCEP(_ context.Context, req CoordinateHostAumannCEPReq) (CoordinateHostAumannCEPResp, error) {
	rep, err := aumanncep.CoordinateAumannEquilibrium(req.Spec)
	if err != nil {
		return CoordinateHostAumannCEPResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "aumanncep coordinator: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "aumanncep-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CoordinateHostAumannCEPResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
