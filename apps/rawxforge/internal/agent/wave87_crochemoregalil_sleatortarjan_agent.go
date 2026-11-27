package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/crochemoregalil"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sleatortarjanflow"
)

func (ha *HostAgent) rpcCertifyHostCrochemoreGalil(_ context.Context, req CertifyHostCrochemoreGalilReq) (CertifyHostCrochemoreGalilResp, error) {
	rep, err := crochemoregalil.CertifyCrochemoreGalil(req.Spec)
	if err != nil {
		return CertifyHostCrochemoreGalilResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "CrochemoreGalil certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "crochemoregalil_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCrochemoreGalilResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostSleatorTarjanFlow(_ context.Context, req CertifyHostSleatorTarjanFlowReq) (CertifyHostSleatorTarjanFlowResp, error) {
	rep, err := sleatortarjanflow.CertifySleatorTarjanFlow(req.Spec)
	if err != nil {
		return CertifyHostSleatorTarjanFlowResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "SleatorTarjanFlow certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "sleatortarjanflow_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostSleatorTarjanFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
