package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/kargermincut"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
)

func (ha *HostAgent) rpcCertifyHostTarjanBridgeResilience(_ context.Context, req CertifyHostTarjanBridgeResilienceReq) (CertifyHostTarjanBridgeResilienceResp, error) {
	rep, err := tarjanbridge.CertifyTarjanBridgeResilience(req.Spec)
	if err != nil {
		return CertifyHostTarjanBridgeResilienceResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "tarjan bridge: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "tarjanbridge-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostTarjanBridgeResilienceResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGlobalMinCut(_ context.Context, req CertifyHostGlobalMinCutReq) (CertifyHostGlobalMinCutResp, error) {
	rep, err := kargermincut.CertifyGlobalMinCut(req.Spec)
	if err != nil {
		return CertifyHostGlobalMinCutResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "karger mincut: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "kargermincut-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostGlobalMinCutResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
