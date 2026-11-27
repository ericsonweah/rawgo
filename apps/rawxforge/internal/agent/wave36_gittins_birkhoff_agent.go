package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcScheduleHostGittinsIndex(_ context.Context, req ScheduleHostGittinsIndexReq) (ScheduleHostGittinsIndexResp, error) {
	rep, err := gittinsindex.ComputeGittinsBanditSchedule(req.Spec)
	if err != nil {
		return ScheduleHostGittinsIndexResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "gittinsindex bandit: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "gittinsindex-schedules")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ScheduleID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return ScheduleHostGittinsIndexResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcDecomposeHostBirkhoffSwitch(_ context.Context, req DecomposeHostBirkhoffSwitchReq) (DecomposeHostBirkhoffSwitchResp, error) {
	rep, err := birkhoffvon.DecomposeBirkhoffSwitch(req.Spec)
	if err != nil {
		return DecomposeHostBirkhoffSwitchResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "birkhoffvon switch: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "birkhoffvon-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return DecomposeHostBirkhoffSwitchResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
