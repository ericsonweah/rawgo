package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/byzquorum"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcVerifyHostByzantineQuorum(_ context.Context, req VerifyHostByzantineQuorumReq) (VerifyHostByzantineQuorumResp, error) {
	rep, err := byzquorum.VerifyAsymmetricByzantineQuorum(req.Spec)
	if err != nil {
		return VerifyHostByzantineQuorumResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "byzquorum verifier: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "byzquorum-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostByzantineQuorumResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
