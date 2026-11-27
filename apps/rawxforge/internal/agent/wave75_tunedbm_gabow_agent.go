package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
)

func (ha *HostAgent) rpcCertifyHostTunedBM(_ context.Context, req CertifyHostTunedBMReq) (CertifyHostTunedBMResp, error) {
	rep, err := tunedbm.CertifyTunedBM(req.Spec)
	if err != nil {
		return CertifyHostTunedBMResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "TunedBM certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "tunedbm_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostTunedBMResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGabowMinCut(_ context.Context, req CertifyHostGabowMinCutReq) (CertifyHostGabowMinCutResp, error) {
	rep, err := gabowmincut.CertifyGabowMinCut(req.Spec)
	if err != nil {
		return CertifyHostGabowMinCutResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GabowMinCut certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "gabowmincut_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGabowMinCutResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
