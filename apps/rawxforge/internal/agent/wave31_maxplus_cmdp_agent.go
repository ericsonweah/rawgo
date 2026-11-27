package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cmdp"
	"github.com/ericsonweah/rawgo/primitives/maxplus"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcAnalyzeHostTropicalEventGraph(_ context.Context, req AnalyzeHostTropicalEventGraphReq) (AnalyzeHostTropicalEventGraphResp, error) {
	rep, err := maxplus.AnalyzeTropicalEventGraph(req.Spec)
	if err != nil {
		return AnalyzeHostTropicalEventGraphResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "maxplus analyzer: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "maxplus-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return AnalyzeHostTropicalEventGraphResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcSolveHostCMDPController(_ context.Context, req SolveHostCMDPControllerReq) (SolveHostCMDPControllerResp, error) {
	rep, err := cmdp.SolveCMDPController(req.Spec)
	if err != nil {
		return SolveHostCMDPControllerResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "cmdp solver: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "cmdp-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SolveHostCMDPControllerResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
