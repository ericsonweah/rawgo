package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostApostolicoGiancarlo(_ context.Context, req CertifyHostApostolicoGiancarloReq) (CertifyHostApostolicoGiancarloResp, error) {
	rep, err := apostolicogiancarlo.CertifyApostolicoGiancarlo(req.Spec)
	if err != nil {
		return CertifyHostApostolicoGiancarloResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "ApostolicoGiancarlo certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "apostolicogiancarlo_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostApostolicoGiancarloResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostPadbergRao(_ context.Context, req CertifyHostPadbergRaoReq) (CertifyHostPadbergRaoResp, error) {
	rep, err := padbergrao.CertifyPadbergRao(req.Spec)
	if err != nil {
		return CertifyHostPadbergRaoResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "PadbergRao certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "padbergrao_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostPadbergRaoResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
