package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/avltree"
	"github.com/ericsonweah/rawgo/primitives/horspool"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostHorspool(_ context.Context, req CertifyHostHorspoolReq) (CertifyHostHorspoolResp, error) {
	rep, err := horspool.CertifyHorspool(req.Spec)
	if err != nil {
		return CertifyHostHorspoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "horspool: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "horspool-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostHorspoolResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostAVLTree(_ context.Context, req CertifyHostAVLTreeReq) (CertifyHostAVLTreeResp, error) {
	rep, err := avltree.CertifyAVLTree(req.Spec)
	if err != nil {
		return CertifyHostAVLTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "avltree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "avltree-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostAVLTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
