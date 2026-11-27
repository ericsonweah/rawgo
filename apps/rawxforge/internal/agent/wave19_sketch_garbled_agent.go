package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/garbled"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sketch"
)

func (ha *HostAgent) rpcInspectHostDDoSSketchWindow(_ context.Context, req InspectHostDDoSSketchWindowReq) (InspectHostDDoSSketchWindowResp, error) {
	rep, err := sketch.AnalyzeStreamingDDoSSketchWindow(req.Spec)
	if err != nil {
		return InspectHostDDoSSketchWindowResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ddos sketch window: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "ddos-sketches")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.TelemetryID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return InspectHostDDoSSketchWindowResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcVerifyHostGarbledSLACircuit(_ context.Context, req VerifyHostGarbledSLACircuitReq) (VerifyHostGarbledSLACircuitResp, error) {
	rep, err := garbled.EvaluateMultiCloudSLAReserveAuction(req.Spec)
	if err != nil {
		return VerifyHostGarbledSLACircuitResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "garbled sla auction: %v", err)
	}

	dir := filepath.Join(ha.HostDir, "garbled-auctions")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.AuctionID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostGarbledSLACircuitResp{
		HostID:      ha.HostID,
		ReceiptPath: receiptPath,
		Report:      *rep,
	}, nil
}
