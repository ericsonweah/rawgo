package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/meanfield"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sncbounds"
)

func (ha *HostAgent) rpcSolveHostMeanFieldEquilibrium(_ context.Context, req SolveHostMeanFieldEquilibriumReq) (SolveHostMeanFieldEquilibriumResp, error) {
	rep, err := meanfield.SolveMeanFieldEquilibrium(req.Spec)
	if err != nil {
		return SolveHostMeanFieldEquilibriumResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "meanfield solver: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "meanfield-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SolveHostMeanFieldEquilibriumResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostSNCDelayBound(_ context.Context, req CertifyHostSNCDelayBoundReq) (CertifyHostSNCDelayBoundResp, error) {
	rep, err := sncbounds.CertifySNCMGFBounds(req.Spec)
	if err != nil {
		return CertifyHostSNCDelayBoundResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "sncbounds certifier: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "sncbounds-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSNCDelayBoundResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
