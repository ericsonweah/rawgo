package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostGalilAmir(_ context.Context, req CertifyHostGalilAmirReq) (CertifyHostGalilAmirResp, error) {
	rep, err := galilamir.CertifyGalilAmir(req.Spec)
	if err != nil {
		return CertifyHostGalilAmirResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GalilAmir certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "galilamir_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGalilAmirResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostMKMFlow(_ context.Context, req CertifyHostMKMFlowReq) (CertifyHostMKMFlowResp, error) {
	rep, err := mkmflow.CertifyMKMFlow(req.Spec)
	if err != nil {
		return CertifyHostMKMFlowResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "MKMFlow certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "mkmflow_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostMKMFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
