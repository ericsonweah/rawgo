package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/eulerian"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/spfa"
)

func (ha *HostAgent) rpcCertifyHostEulerian(_ context.Context, req CertifyHostEulerianReq) (CertifyHostEulerianResp, error) {
	rep, err := eulerian.CertifyEulerian(req.Spec)
	if err != nil {
		return CertifyHostEulerianResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "eulerian: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "eulerian-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostEulerianResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostSPFA(_ context.Context, req CertifyHostSPFAReq) (CertifyHostSPFAResp, error) {
	rep, err := spfa.CertifySPFA(req.Spec)
	if err != nil {
		return CertifyHostSPFAResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "spfa: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "spfa-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSPFAResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
