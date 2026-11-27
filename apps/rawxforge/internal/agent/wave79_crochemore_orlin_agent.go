package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostCrochemoreRiposta(_ context.Context, req CertifyHostCrochemoreRipostaReq) (CertifyHostCrochemoreRipostaResp, error) {
	rep, err := crochemoreriposta.CertifyCrochemoreRiposta(req.Spec)
	if err != nil {
		return CertifyHostCrochemoreRipostaResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "CrochemoreRiposta certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "crochemoreriposta_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCrochemoreRipostaResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostOrlinMaxFlow(_ context.Context, req CertifyHostOrlinMaxFlowReq) (CertifyHostOrlinMaxFlowResp, error) {
	rep, err := orlinmaxflow.CertifyOrlinMaxFlow(req.Spec)
	if err != nil {
		return CertifyHostOrlinMaxFlowResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "OrlinMaxFlow certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "orlinmaxflow_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostOrlinMaxFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
