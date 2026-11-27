package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/ddl"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
)

func (ha *HostAgent) rpcVerifyHostDDLHybridSafety(_ context.Context, req VerifyHostDDLHybridSafetyReq) (VerifyHostDDLHybridSafetyResp, error) {
	rep, err := ddl.VerifyHybridThermalPowerSafety(req.Spec)
	if err != nil {
		return VerifyHostDDLHybridSafetyResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ddl hybrid safety: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "ddl-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostDDLHybridSafetyResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcVerifyHostSepLogicFrame(_ context.Context, req VerifyHostSepLogicFrameReq) (VerifyHostSepLogicFrameResp, error) {
	rep, err := seplogic.VerifyWorkloadResourceSeparation(req.Spec)
	if err != nil {
		return VerifyHostSepLogicFrameResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "seplogic frame verifier: %v", err)
	}

	dir := filepath.Join(ha.HostDir, "seplogic-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostSepLogicFrameResp{
		HostID:      ha.HostID,
		ReceiptPath: receiptPath,
		Report:      *rep,
	}, nil
}
