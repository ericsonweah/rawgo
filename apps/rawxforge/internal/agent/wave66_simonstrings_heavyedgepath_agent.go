package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/simonstrings"
)

func (ha *HostAgent) rpcCertifyHostSimonStrings(_ context.Context, req CertifyHostSimonStringsReq) (CertifyHostSimonStringsResp, error) {
	rep, err := simonstrings.CertifySimonStrings(req.Spec)
	if err != nil {
		return CertifyHostSimonStringsResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "simonstrings: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "simonstrings-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostSimonStringsResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostHeavyEdgePath(_ context.Context, req CertifyHostHeavyEdgePathReq) (CertifyHostHeavyEdgePathResp, error) {
	rep, err := heavyedgepath.CertifyHeavyEdgePath(req.Spec)
	if err != nil {
		return CertifyHostHeavyEdgePathResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "heavyedgepath: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "heavyedgepath-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostHeavyEdgePathResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
