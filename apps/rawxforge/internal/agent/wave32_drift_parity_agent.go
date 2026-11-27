package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
	"github.com/ericsonweah/rawgo/primitives/paritygame"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcEvaluateHostDriftPenalty(_ context.Context, req EvaluateHostDriftPenaltyReq) (EvaluateHostDriftPenaltyResp, error) {
	rep, err := driftpenalty.EvaluateDriftPenalty(req.Spec)
	if err != nil {
		return EvaluateHostDriftPenaltyResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "driftpenalty controller: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "driftpenalty-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return EvaluateHostDriftPenaltyResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcSynthesizeHostParityGame(_ context.Context, req SynthesizeHostParityGameReq) (SynthesizeHostParityGameResp, error) {
	rep, err := paritygame.SynthesizeParityController(req.Spec)
	if err != nil {
		return SynthesizeHostParityGameResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "paritygame synthesizer: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "paritygame-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostParityGameResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
