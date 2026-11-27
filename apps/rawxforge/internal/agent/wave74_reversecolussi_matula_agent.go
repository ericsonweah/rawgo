package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostReverseColussi(_ context.Context, req CertifyHostReverseColussiReq) (CertifyHostReverseColussiResp, error) {
	rep, err := reversecolussi.CertifyReverseColussi(req.Spec)
	if err != nil {
		return CertifyHostReverseColussiResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "ReverseColussi certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "reversecolussi_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostReverseColussiResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostMatula(_ context.Context, req CertifyHostMatulaReq) (CertifyHostMatulaResp, error) {
	rep, err := matula.CertifyMatula(req.Spec)
	if err != nil {
		return CertifyHostMatulaResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "Matula certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "matula_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostMatulaResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
