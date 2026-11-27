package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tarjanvishkin"
)

func (ha *HostAgent) rpcCertifyHostGalilGiancarlo(_ context.Context, req CertifyHostGalilGiancarloReq) (CertifyHostGalilGiancarloResp, error) {
	rep, err := galilgiancarlo.CertifyGalilGiancarlo(req.Spec)
	if err != nil {
		return CertifyHostGalilGiancarloResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "galilgiancarlo: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "galilgiancarlo-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostGalilGiancarloResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostTarjanVishkin(_ context.Context, req CertifyHostTarjanVishkinReq) (CertifyHostTarjanVishkinResp, error) {
	rep, err := tarjanvishkin.CertifyTarjanVishkin(req.Spec)
	if err != nil {
		return CertifyHostTarjanVishkinResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "tarjanvishkin: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "tarjanvishkin-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostTarjanVishkinResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
