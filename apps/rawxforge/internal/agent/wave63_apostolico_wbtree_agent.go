package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/apostolico"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/wbtree"
)

func (ha *HostAgent) rpcCertifyHostApostolico(_ context.Context, req CertifyHostApostolicoReq) (CertifyHostApostolicoResp, error) {
	rep, err := apostolico.CertifyApostolico(req.Spec)
	if err != nil {
		return CertifyHostApostolicoResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "apostolico: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "apostolico-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostApostolicoResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostWBTree(_ context.Context, req CertifyHostWBTreeReq) (CertifyHostWBTreeResp, error) {
	rep, err := wbtree.CertifyWBTree(req.Spec)
	if err != nil {
		return CertifyHostWBTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "wbtree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "wbtree-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostWBTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
