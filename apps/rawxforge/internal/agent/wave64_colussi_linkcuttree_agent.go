package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/colussi"
	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostColussi(_ context.Context, req CertifyHostColussiReq) (CertifyHostColussiResp, error) {
	rep, err := colussi.CertifyColussi(req.Spec)
	if err != nil {
		return CertifyHostColussiResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "colussi: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "colussi-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostColussiResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostLinkCutTree(_ context.Context, req CertifyHostLinkCutTreeReq) (CertifyHostLinkCutTreeResp, error) {
	rep, err := linkcuttree.CertifyLinkCutTree(req.Spec)
	if err != nil {
		return CertifyHostLinkCutTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "linkcuttree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "linkcuttree-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostLinkCutTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
