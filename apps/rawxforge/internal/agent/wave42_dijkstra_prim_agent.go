package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/prim"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostDijkstraShortestTree(_ context.Context, req CertifyHostDijkstraShortestTreeReq) (CertifyHostDijkstraShortestTreeResp, error) {
	rep, err := dijkstra.CertifyDijkstraArborescence(req.Spec)
	if err != nil {
		return CertifyHostDijkstraShortestTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "dijkstra arborescence: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "dijkstra-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostDijkstraShortestTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcSynthesizeHostPrimBroadcastTree(_ context.Context, req SynthesizeHostPrimBroadcastTreeReq) (SynthesizeHostPrimBroadcastTreeResp, error) {
	rep, err := prim.SynthesizePrimBroadcastTree(req.Spec)
	if err != nil {
		return SynthesizeHostPrimBroadcastTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "prim broadcast tree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "prim-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return SynthesizeHostPrimBroadcastTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
