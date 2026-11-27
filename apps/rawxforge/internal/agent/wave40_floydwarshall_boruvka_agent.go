package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/boruvka"
	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcComputeHostFloydWarshallClosure(_ context.Context, req ComputeHostFloydWarshallClosureReq) (ComputeHostFloydWarshallClosureResp, error) {
	rep, err := floydwarshall.ComputeFloydWarshallClosure(req.Spec)
	if err != nil {
		return ComputeHostFloydWarshallClosureResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "floydwarshall closure: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "floydwarshall-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return ComputeHostFloydWarshallClosureResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcSynthesizeHostBoruvkaForest(_ context.Context, req SynthesizeHostBoruvkaForestReq) (SynthesizeHostBoruvkaForestResp, error) {
	rep, err := boruvka.SynthesizeBoruvkaForest(req.Spec)
	if err != nil {
		return SynthesizeHostBoruvkaForestResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "boruvka forest: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "boruvka-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostBoruvkaForestResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
