package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/jarvismarch"
	"github.com/ericsonweah/rawgo/primitives/kosarajuscc"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostKosarajuSCC(_ context.Context, req CertifyHostKosarajuSCCReq) (CertifyHostKosarajuSCCResp, error) {
	rep, err := kosarajuscc.CertifyKosarajuSCC(req.Spec)
	if err != nil {
		return CertifyHostKosarajuSCCResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "kosaraju scc: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "kosarajuscc-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostKosarajuSCCResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostJarvisMarchHull(_ context.Context, req CertifyHostJarvisMarchHullReq) (CertifyHostJarvisMarchHullResp, error) {
	rep, err := jarvismarch.CertifyJarvisMarchHull(req.Spec)
	if err != nil {
		return CertifyHostJarvisMarchHullResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "jarvis march: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "jarvismarch-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostJarvisMarchHullResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
