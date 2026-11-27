package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/dialshortest"
	"github.com/ericsonweah/rawgo/primitives/floydcycle"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostFloydCycle(_ context.Context, req CertifyHostFloydCycleReq) (CertifyHostFloydCycleResp, error) {
	rep, err := floydcycle.CertifyFloydCycle(req.Spec)
	if err != nil {
		return CertifyHostFloydCycleResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "floydcycle: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "floydcycle-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostFloydCycleResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostDialShortest(_ context.Context, req CertifyHostDialShortestReq) (CertifyHostDialShortestResp, error) {
	rep, err := dialshortest.CertifyDialShortest(req.Spec)
	if err != nil {
		return CertifyHostDialShortestResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "dialshortest: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "dialshortest-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostDialShortestResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
