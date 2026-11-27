package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/hawkesproc"
	"github.com/ericsonweah/rawgo/primitives/prismmdp"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcVerifyHostPRISMMDP(_ context.Context, req VerifyHostPRISMMDPReq) (VerifyHostPRISMMDPResp, error) {
	rep, err := prismmdp.VerifyPCTLMarkovDecisionProcess(req.Spec)
	if err != nil {
		return VerifyHostPRISMMDPResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "prismmdp verifier: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "prismmdp-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostPRISMMDPResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcAnalyzeHostHawkesCascade(_ context.Context, req AnalyzeHostHawkesCascadeReq) (AnalyzeHostHawkesCascadeResp, error) {
	rep, err := hawkesproc.AnalyzeHawkesCascade(req.Spec)
	if err != nil {
		return AnalyzeHostHawkesCascadeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "hawkesproc analyzer: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "hawkes-scans")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ScanID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return AnalyzeHostHawkesCascadeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
