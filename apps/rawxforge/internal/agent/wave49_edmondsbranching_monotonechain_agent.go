package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
	"github.com/ericsonweah/rawgo/primitives/monotonechain"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostEdmondsBranching(_ context.Context, req CertifyHostEdmondsBranchingReq) (CertifyHostEdmondsBranchingResp, error) {
	rep, err := edmondsbranching.CertifyEdmondsBranching(req.Spec)
	if err != nil {
		return CertifyHostEdmondsBranchingResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "edmonds branching: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "edmondsbranching-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostEdmondsBranchingResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostMonotoneChainEnvelope(_ context.Context, req CertifyHostMonotoneChainEnvelopeReq) (CertifyHostMonotoneChainEnvelopeResp, error) {
	rep, err := monotonechain.CertifyMonotoneChainEnvelope(req.Spec)
	if err != nil {
		return CertifyHostMonotoneChainEnvelopeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "monotone chain: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "monotonechain-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostMonotoneChainEnvelopeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
