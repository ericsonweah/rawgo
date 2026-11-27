package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/pagerank"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/simplex"
)

func (ha *HostAgent) rpcCertifyHostSimplexPlacement(_ context.Context, req CertifyHostSimplexPlacementReq) (CertifyHostSimplexPlacementResp, error) {
	rep, err := simplex.CertifySimplexPlacement(req.Spec)
	if err != nil {
		return CertifyHostSimplexPlacementResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "simplex placement: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "simplex-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSimplexPlacementResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcAuditHostPageRankCentrality(_ context.Context, req AuditHostPageRankCentralityReq) (AuditHostPageRankCentralityResp, error) {
	rep, err := pagerank.AuditPageRankCentrality(req.Spec)
	if err != nil {
		return AuditHostPageRankCentralityResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "pagerank centrality: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "pagerank-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return AuditHostPageRankCentralityResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
