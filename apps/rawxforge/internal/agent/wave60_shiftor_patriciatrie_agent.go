package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/shiftor"
)

func (ha *HostAgent) rpcCertifyHostShiftOr(_ context.Context, req CertifyHostShiftOrReq) (CertifyHostShiftOrResp, error) {
	rep, err := shiftor.CertifyShiftOr(req.Spec)
	if err != nil {
		return CertifyHostShiftOrResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "shiftor: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "shiftor-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostShiftOrResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostPatriciaTrie(_ context.Context, req CertifyHostPatriciaTrieReq) (CertifyHostPatriciaTrieResp, error) {
	rep, err := patriciatrie.CertifyPatriciaTrie(req.Spec)
	if err != nil {
		return CertifyHostPatriciaTrieResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "patriciatrie: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "patriciatrie-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostPatriciaTrieResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
