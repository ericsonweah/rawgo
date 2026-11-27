package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/hjireach"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcVerifyHostHJIReachability(_ context.Context, req VerifyHostHJIReachabilityReq) (VerifyHostHJIReachabilityResp, error) {
	rep, err := hjireach.VerifyHostHJIReachability(req.Spec)
	if err != nil {
		return VerifyHostHJIReachabilityResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "hjireach verifier: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "hjireach-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostHJIReachabilityResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
