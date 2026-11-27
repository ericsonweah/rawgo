package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostGasieniecGalil(_ context.Context, req CertifyHostGasieniecGalilReq) (CertifyHostGasieniecGalilResp, error) {
	rep, err := gasieniecgalil.CertifyGasieniecGalil(req.Spec)
	if err != nil {
		return CertifyHostGasieniecGalilResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GasieniecGalil certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "gasieniecgalil_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGasieniecGalilResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGoldbergBlocking(_ context.Context, req CertifyHostGoldbergBlockingReq) (CertifyHostGoldbergBlockingResp, error) {
	rep, err := goldbergblocking.CertifyGoldbergBlocking(req.Spec)
	if err != nil {
		return CertifyHostGoldbergBlockingResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GoldbergBlocking certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "goldbergblocking_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGoldbergBlockingResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
