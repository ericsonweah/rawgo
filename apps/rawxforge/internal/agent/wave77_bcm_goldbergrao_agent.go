package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostBreslauerColussiMignosi(_ context.Context, req CertifyHostBreslauerColussiMignosiReq) (CertifyHostBreslauerColussiMignosiResp, error) {
	rep, err := breslauercolussimignosi.CertifyBreslauerColussiMignosi(req.Spec)
	if err != nil {
		return CertifyHostBreslauerColussiMignosiResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "BreslauerColussiMignosi certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "bcm_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostBreslauerColussiMignosiResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGoldbergRao(_ context.Context, req CertifyHostGoldbergRaoReq) (CertifyHostGoldbergRaoResp, error) {
	rep, err := goldbergrao.CertifyGoldbergRao(req.Spec)
	if err != nil {
		return CertifyHostGoldbergRaoResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GoldbergRao certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "goldbergrao_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGoldbergRaoResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
