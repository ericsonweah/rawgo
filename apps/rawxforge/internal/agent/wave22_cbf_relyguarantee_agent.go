package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcEvaluateHostCBFSafetyFilter(_ context.Context, req EvaluateHostCBFSafetyFilterReq) (EvaluateHostCBFSafetyFilterResp, error) {
	rep, err := cbf.EvaluateHostCBFSafetyFilter(req.Spec)
	if err != nil {
		return EvaluateHostCBFSafetyFilterResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "cbf safety filter: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "cbf-filters")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.EvaluationID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return EvaluateHostCBFSafetyFilterResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcVerifyHostRelyGuarantee(_ context.Context, req VerifyHostRelyGuaranteeReq) (VerifyHostRelyGuaranteeResp, error) {
	rep, err := relyguarantee.VerifyConcurrentMigrationInterference(req.Spec)
	if err != nil {
		return VerifyHostRelyGuaranteeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "rely-guarantee verifier: %v", err)
	}

	dir := filepath.Join(ha.HostDir, "relyguarantee-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostRelyGuaranteeResp{
		HostID:      ha.HostID,
		ReceiptPath: receiptPath,
		Report:      *rep,
	}, nil
}
