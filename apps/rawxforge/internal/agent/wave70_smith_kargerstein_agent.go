package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
)

func (ha *HostAgent) rpcCertifyHostSmithSearch(_ context.Context, req CertifyHostSmithSearchReq) (CertifyHostSmithSearchResp, error) {
	rep, err := smithsearch.CertifySmithSearch(req.Spec)
	if err != nil {
		return CertifyHostSmithSearchResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "smithsearch: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "smithsearch-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSmithSearchResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostKargerStein(_ context.Context, req CertifyHostKargerSteinReq) (CertifyHostKargerSteinResp, error) {
	rep, err := kargerstein.CertifyKargerStein(req.Spec)
	if err != nil {
		return CertifyHostKargerSteinResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "kargerstein: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "kargerstein-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostKargerSteinResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
