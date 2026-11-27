package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

func (ha *HostAgent) rpcVerifyHostTimedLeaseAutomaton(_ context.Context, req VerifyHostTimedLeaseAutomatonReq) (VerifyHostTimedLeaseAutomatonResp, error) {
	rep, err := timedauto.VerifyLeaseAndFencingTimers(req.Spec)
	if err != nil {
		return VerifyHostTimedLeaseAutomatonResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "timed lease automaton: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "timedauto-certs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.CertID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostTimedLeaseAutomatonResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcVerifyHostCutoverSessionFidelity(_ context.Context, req VerifyHostCutoverSessionFidelityReq) (VerifyHostCutoverSessionFidelityResp, error) {
	rep, err := sessiontype.VerifyCutoverProtocolFidelity(req.Spec)
	if err != nil {
		return VerifyHostCutoverSessionFidelityResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "cutover session fidelity: %v", err)
	}

	dir := filepath.Join(ha.HostDir, "sessiontype-checks")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.CheckID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostCutoverSessionFidelityResp{
		HostID:      ha.HostID,
		ReceiptPath: receiptPath,
		Report:      *rep,
	}, nil
}
