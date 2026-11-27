package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/pomdp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/zonotope"
)

func (ha *HostAgent) rpcVerifyHostZonotopeReachability(_ context.Context, req VerifyHostZonotopeReachabilityReq) (VerifyHostZonotopeReachabilityResp, error) {
	rep, err := zonotope.VerifyZonotopeReachability(req.Spec)
	if err != nil {
		return VerifyHostZonotopeReachabilityResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "zonotope verifier: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "zonotope-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostZonotopeReachabilityResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcPlanHostPOMDPCanary(_ context.Context, req PlanHostPOMDPCanaryReq) (PlanHostPOMDPCanaryResp, error) {
	rep, err := pomdp.SolvePOMDPBeliefPlan(req.Spec)
	if err != nil {
		return PlanHostPOMDPCanaryResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "pomdp planner: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "pomdp-plans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.PlanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return PlanHostPOMDPCanaryResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
