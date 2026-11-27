package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cholesky"
	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostCholeskyInertia(_ context.Context, req CertifyHostCholeskyInertiaReq) (CertifyHostCholeskyInertiaResp, error) {
	rep, err := cholesky.CertifyCholeskyInertia(req.Spec)
	if err != nil {
		return CertifyHostCholeskyInertiaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "cholesky inertia: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "cholesky-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostCholeskyInertiaResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostFordFulkersonScalingFlow(_ context.Context, req CertifyHostFordFulkersonScalingFlowReq) (CertifyHostFordFulkersonScalingFlowResp, error) {
	rep, err := fordfulkerson.CertifyFordFulkersonScaling(req.Spec)
	if err != nil {
		return CertifyHostFordFulkersonScalingFlowResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "ford-fulkerson scaling: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "fordfulkerson-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostFordFulkersonScalingFlowResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
