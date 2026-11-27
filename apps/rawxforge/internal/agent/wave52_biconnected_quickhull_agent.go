package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/biconnected"
	"github.com/ericsonweah/rawgo/primitives/quickhull"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostBiconnected(_ context.Context, req CertifyHostBiconnectedReq) (CertifyHostBiconnectedResp, error) {
	rep, err := biconnected.CertifyBiconnected(req.Spec)
	if err != nil {
		return CertifyHostBiconnectedResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "biconnected: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "biconnected-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostBiconnectedResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostQuickhull(_ context.Context, req CertifyHostQuickhullReq) (CertifyHostQuickhullResp, error) {
	rep, err := quickhull.CertifyQuickhull(req.Spec)
	if err != nil {
		return CertifyHostQuickhullResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "quickhull: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "quickhull-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostQuickhullResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
