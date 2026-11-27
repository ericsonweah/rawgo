package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
)

func (ha *HostAgent) rpcCertifyHostVishkinWitness(_ context.Context, req CertifyHostVishkinWitnessReq) (CertifyHostVishkinWitnessResp, error) {
	rep, err := vishkinwitness.CertifyVishkinWitness(req.Spec)
	if err != nil {
		return CertifyHostVishkinWitnessResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "VishkinWitness certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "vishkinwitness_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostVishkinWitnessResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostKarzanovFlow(_ context.Context, req CertifyHostKarzanovFlowReq) (CertifyHostKarzanovFlowResp, error) {
	rep, err := karzanovflow.CertifyKarzanovFlow(req.Spec)
	if err != nil {
		return CertifyHostKarzanovFlowResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "KarzanovFlow certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "karzanovflow_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostKarzanovFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
