package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/grahamscan"
	"github.com/ericsonweah/rawgo/primitives/kuhnmunkres"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostKuhnMunkresAssignment(_ context.Context, req CertifyHostKuhnMunkresAssignmentReq) (CertifyHostKuhnMunkresAssignmentResp, error) {
	rep, err := kuhnmunkres.CertifyKuhnMunkresAssignment(req.Spec)
	if err != nil {
		return CertifyHostKuhnMunkresAssignmentResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "kuhn munkres: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "kuhnmunkres-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostKuhnMunkresAssignmentResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGrahamScanHull(_ context.Context, req CertifyHostGrahamScanHullReq) (CertifyHostGrahamScanHullResp, error) {
	rep, err := grahamscan.CertifyGrahamScanHull(req.Spec)
	if err != nil {
		return CertifyHostGrahamScanHullResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "graham scan: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "grahamscan-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostGrahamScanHullResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
