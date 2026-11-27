package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/haoorlin"
	"github.com/ericsonweah/rawgo/primitives/raita"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostRaita(_ context.Context, req CertifyHostRaitaReq) (CertifyHostRaitaResp, error) {
	rep, err := raita.CertifyRaita(req.Spec)
	if err != nil {
		return CertifyHostRaitaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "raita: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "raita-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostRaitaResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostHaoOrlin(_ context.Context, req CertifyHostHaoOrlinReq) (CertifyHostHaoOrlinResp, error) {
	rep, err := haoorlin.CertifyHaoOrlin(req.Spec)
	if err != nil {
		return CertifyHostHaoOrlinResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "haoorlin: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "haoorlin-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostHaoOrlinResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
