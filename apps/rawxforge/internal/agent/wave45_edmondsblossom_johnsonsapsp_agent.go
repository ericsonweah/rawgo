package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostEdmondsBlossomMatching(_ context.Context, req CertifyHostEdmondsBlossomMatchingReq) (CertifyHostEdmondsBlossomMatchingResp, error) {
	rep, err := edmondsblossom.CertifyEdmondsBlossomMatching(req.Spec)
	if err != nil {
		return CertifyHostEdmondsBlossomMatchingResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "edmonds blossom: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "edmondsblossom-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostEdmondsBlossomMatchingResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostJohnsonsAPSP(_ context.Context, req CertifyHostJohnsonsAPSPReq) (CertifyHostJohnsonsAPSPResp, error) {
	rep, err := johnsonsapsp.CertifyJohnsonsAPSP(req.Spec)
	if err != nil {
		return CertifyHostJohnsonsAPSPResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "johnsons apsp: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "johnsonsapsp-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostJohnsonsAPSPResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
