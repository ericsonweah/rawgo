package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/nagamochi"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/turbobm"
)

func (ha *HostAgent) rpcCertifyHostTurboBM(_ context.Context, req CertifyHostTurboBMReq) (CertifyHostTurboBMResp, error) {
	rep, err := turbobm.CertifyTurboBM(req.Spec)
	if err != nil {
		return CertifyHostTurboBMResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "turbobm: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "turbobm-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostTurboBMResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostNagamochi(_ context.Context, req CertifyHostNagamochiReq) (CertifyHostNagamochiResp, error) {
	rep, err := nagamochi.CertifyNagamochi(req.Spec)
	if err != nil {
		return CertifyHostNagamochiResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "nagamochi: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "nagamochi-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostNagamochiResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
