package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/skiplist"
)

func (ha *HostAgent) rpcCertifyHostRabinKarp(_ context.Context, req CertifyHostRabinKarpReq) (CertifyHostRabinKarpResp, error) {
	rep, err := rabinkarp.CertifyRabinKarp(req.Spec)
	if err != nil {
		return CertifyHostRabinKarpResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "rabinkarp: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "rabinkarp-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostRabinKarpResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostSkipList(_ context.Context, req CertifyHostSkipListReq) (CertifyHostSkipListResp, error) {
	rep, err := skiplist.CertifySkipList(req.Spec)
	if err != nil {
		return CertifyHostSkipListResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "skiplist: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "skiplist-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSkipListResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
