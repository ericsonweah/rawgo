package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/bellmanford"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
)

func (ha *HostAgent) rpcDetectHostBellmanFordCycle(_ context.Context, req DetectHostBellmanFordCycleReq) (DetectHostBellmanFordCycleResp, error) {
	rep, err := bellmanford.DetectBellmanFordNegativeCycle(req.Spec)
	if err != nil {
		return DetectHostBellmanFordCycleResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "bellmanford cycle: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "bellmanford-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return DetectHostBellmanFordCycleResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCondenseHostTarjanSCC(_ context.Context, req CondenseHostTarjanSCCReq) (CondenseHostTarjanSCCResp, error) {
	rep, err := tarjanscc.CondenseTarjanSCC(req.Spec)
	if err != nil {
		return CondenseHostTarjanSCCResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "tarjanscc condense: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "tarjanscc-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CondenseHostTarjanSCCResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
