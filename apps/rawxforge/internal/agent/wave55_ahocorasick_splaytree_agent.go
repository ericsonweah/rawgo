package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/splaytree"
)

func (ha *HostAgent) rpcCertifyHostAhoCorasick(_ context.Context, req CertifyHostAhoCorasickReq) (CertifyHostAhoCorasickResp, error) {
	rep, err := ahocorasick.CertifyAhoCorasick(req.Spec)
	if err != nil {
		return CertifyHostAhoCorasickResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ahocorasick: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "ahocorasick-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostAhoCorasickResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostSplayTree(_ context.Context, req CertifyHostSplayTreeReq) (CertifyHostSplayTreeResp, error) {
	rep, err := splaytree.CertifySplayTree(req.Spec)
	if err != nil {
		return CertifyHostSplayTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "splaytree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "splaytree-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSplayTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
