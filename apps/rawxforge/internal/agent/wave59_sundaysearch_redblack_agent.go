package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/redblack"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
)

func (ha *HostAgent) rpcCertifyHostSundaySearch(_ context.Context, req CertifyHostSundaySearchReq) (CertifyHostSundaySearchResp, error) {
	rep, err := sundaysearch.CertifySundaySearch(req.Spec)
	if err != nil {
		return CertifyHostSundaySearchResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "sundaysearch: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "sundaysearch-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSundaySearchResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostRedBlack(_ context.Context, req CertifyHostRedBlackReq) (CertifyHostRedBlackResp, error) {
	rep, err := redblack.CertifyRedBlack(req.Spec)
	if err != nil {
		return CertifyHostRedBlackResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "redblack: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "redblack-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostRedBlackResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
