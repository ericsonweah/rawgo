package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
	"github.com/ericsonweah/rawgo/primitives/coleduel"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostColeDuel(_ context.Context, req CertifyHostColeDuelReq) (CertifyHostColeDuelResp, error) {
	rep, err := coleduel.CertifyColeDuel(req.Spec)
	if err != nil {
		return CertifyHostColeDuelResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "ColeDuel certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "coleduel_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostColeDuelResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostCheriyanFlow(_ context.Context, req CertifyHostCheriyanFlowReq) (CertifyHostCheriyanFlowResp, error) {
	rep, err := cheriyanflow.CertifyCheriyanFlow(req.Spec)
	if err != nil {
		return CertifyHostCheriyanFlowResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "CheriyanFlow certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "cheriyanflow_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCheriyanFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
