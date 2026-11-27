package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/crochemoreperrin"
	"github.com/ericsonweah/rawgo/primitives/eulertourtree"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostCrochemorePerrin(_ context.Context, req CertifyHostCrochemorePerrinReq) (CertifyHostCrochemorePerrinResp, error) {
	rep, err := crochemoreperrin.CertifyCrochemorePerrin(req.Spec)
	if err != nil {
		return CertifyHostCrochemorePerrinResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "crochemoreperrin: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "crochemoreperrin-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostCrochemorePerrinResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostEulerTourTree(_ context.Context, req CertifyHostEulerTourTreeReq) (CertifyHostEulerTourTreeResp, error) {
	rep, err := eulertourtree.CertifyEulerTourTree(req.Spec)
	if err != nil {
		return CertifyHostEulerTourTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "eulertourtree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "eulertourtree-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostEulerTourTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
