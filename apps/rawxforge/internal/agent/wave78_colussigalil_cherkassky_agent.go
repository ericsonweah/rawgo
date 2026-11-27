package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostColussiGalil(_ context.Context, req CertifyHostColussiGalilReq) (CertifyHostColussiGalilResp, error) {
	rep, err := colussigalil.CertifyColussiGalil(req.Spec)
	if err != nil {
		return CertifyHostColussiGalilResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "ColussiGalil certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "colussigalil_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostColussiGalilResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostCherkasskyGoldberg(_ context.Context, req CertifyHostCherkasskyGoldbergReq) (CertifyHostCherkasskyGoldbergResp, error) {
	rep, err := cherkasskygoldberg.CertifyCherkasskyGoldberg(req.Spec)
	if err != nil {
		return CertifyHostCherkasskyGoldbergResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "CherkasskyGoldberg certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "cherkasskygoldberg_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCherkasskyGoldbergResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
