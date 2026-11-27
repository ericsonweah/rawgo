package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/admmconvex"
	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcSolveHostADMMConvex(_ context.Context, req SolveHostADMMConvexReq) (SolveHostADMMConvexResp, error) {
	rep, err := admmconvex.SolveADMMConvex(req.Spec)
	if err != nil {
		return SolveHostADMMConvexResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "admmconvex consensus: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "admmconvex-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SolveHostADMMConvexResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostEdmondsKarpMaxFlow(_ context.Context, req CertifyHostEdmondsKarpMaxFlowReq) (CertifyHostEdmondsKarpMaxFlowResp, error) {
	rep, err := edmondskarp.CertifyEdmondsKarpMaxFlow(req.Spec)
	if err != nil {
		return CertifyHostEdmondsKarpMaxFlowResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "edmondskarp maxflow: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "edmondskarp-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostEdmondsKarpMaxFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
