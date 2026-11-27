package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostBerryRavindran(_ context.Context, req CertifyHostBerryRavindranReq) (CertifyHostBerryRavindranResp, error) {
	rep, err := berryravindran.CertifyBerryRavindran(req.Spec)
	if err != nil {
		return CertifyHostBerryRavindranResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "berryravindran: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "berryravindran-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostBerryRavindranResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGusfield(_ context.Context, req CertifyHostGusfieldReq) (CertifyHostGusfieldResp, error) {
	rep, err := gusfield.CertifyGusfield(req.Spec)
	if err != nil {
		return CertifyHostGusfieldResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "gusfield: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "gusfield-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostGusfieldResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
