package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostCrochemoreRytter(_ context.Context, req CertifyHostCrochemoreRytterReq) (CertifyHostCrochemoreRytterResp, error) {
	rep, err := crochemorerytter.CertifyCrochemoreRytter(req.Spec)
	if err != nil {
		return CertifyHostCrochemoreRytterResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "CrochemoreRytter certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "crochemorerytter_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCrochemoreRytterResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostPreflowPush(_ context.Context, req CertifyHostPreflowPushReq) (CertifyHostPreflowPushResp, error) {
	rep, err := preflowpush.CertifyPreflowPush(req.Spec)
	if err != nil {
		return CertifyHostPreflowPushResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "PreflowPush certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "preflowpush_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostPreflowPushResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
