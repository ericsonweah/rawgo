package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/kirkpatrickseidel"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tarjanlca"
)

func (ha *HostAgent) rpcCertifyHostTarjanLCA(_ context.Context, req CertifyHostTarjanLCAReq) (CertifyHostTarjanLCAResp, error) {
	rep, err := tarjanlca.CertifyTarjanLCA(req.Spec)
	if err != nil {
		return CertifyHostTarjanLCAResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "tarjan lca: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "tarjanlca-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostTarjanLCAResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostKirkpatrickSeidel(_ context.Context, req CertifyHostKirkpatrickSeidelReq) (CertifyHostKirkpatrickSeidelResp, error) {
	rep, err := kirkpatrickseidel.CertifyKirkpatrickSeidel(req.Spec)
	if err != nil {
		return CertifyHostKirkpatrickSeidelResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "kirkpatrick-seidel: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "kirkpatrickseidel-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostKirkpatrickSeidelResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
