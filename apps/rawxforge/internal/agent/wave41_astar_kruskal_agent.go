package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/astar"
	"github.com/ericsonweah/rawgo/primitives/kruskal"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcPlanHostAStarFailover(_ context.Context, req PlanHostAStarFailoverReq) (PlanHostAStarFailoverResp, error) {
	rep, err := astar.PlanAStarFailover(req.Spec)
	if err != nil {
		return PlanHostAStarFailoverResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "astar failover: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "astar-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return PlanHostAStarFailoverResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostKruskalMatroid(_ context.Context, req CertifyHostKruskalMatroidReq) (CertifyHostKruskalMatroidResp, error) {
	rep, err := kruskal.CertifyKruskalMatroid(req.Spec)
	if err != nil {
		return CertifyHostKruskalMatroidResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "kruskal matroid: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "kruskal-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostKruskalMatroidResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
