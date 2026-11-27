package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostBreslauerDuel(_ context.Context, req CertifyHostBreslauerDuelReq) (CertifyHostBreslauerDuelResp, error) {
	rep, err := breslauerduel.CertifyBreslauerDuel(req.Spec)
	if err != nil {
		return CertifyHostBreslauerDuelResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "BreslauerDuel certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "breslauerduel_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostBreslauerDuelResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostAhujaOrlinFlow(_ context.Context, req CertifyHostAhujaOrlinFlowReq) (CertifyHostAhujaOrlinFlowResp, error) {
	rep, err := ahujaorlinflow.CertifyAhujaOrlinFlow(req.Spec)
	if err != nil {
		return CertifyHostAhujaOrlinFlowResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "AhujaOrlinFlow certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "ahujaorlinflow_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostAhujaOrlinFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
