package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
	"github.com/ericsonweah/rawgo/primitives/galilpark"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostGalilPark(_ context.Context, req CertifyHostGalilParkReq) (CertifyHostGalilParkResp, error) {
	rep, err := galilpark.CertifyGalilPark(req.Spec)
	if err != nil {
		return CertifyHostGalilParkResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GalilPark certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "galilpark_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGalilParkResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGabowScaling(_ context.Context, req CertifyHostGabowScalingReq) (CertifyHostGabowScalingResp, error) {
	rep, err := gabowscaling.CertifyGabowScaling(req.Spec)
	if err != nil {
		return CertifyHostGabowScalingResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "GabowScaling certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "gabowscaling_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGabowScalingResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
