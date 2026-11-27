package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/intervalode"
	"github.com/ericsonweah/rawgo/primitives/meanpayoff"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcSynthesizeHostMeanPayoff(_ context.Context, req SynthesizeHostMeanPayoffReq) (SynthesizeHostMeanPayoffResp, error) {
	rep, err := meanpayoff.SynthesizeMeanPayoff(req.Spec)
	if err != nil {
		return SynthesizeHostMeanPayoffResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "meanpayoff synthesizer: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "meanpayoff-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostMeanPayoffResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcVerifyHostIntervalODE(_ context.Context, req VerifyHostIntervalODEReq) (VerifyHostIntervalODEResp, error) {
	rep, err := intervalode.VerifyIntervalODEFlowpipe(req.Spec)
	if err != nil {
		return VerifyHostIntervalODEResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "intervalode flowpipe: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "intervalode-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostIntervalODEResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
