package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostFJS(_ context.Context, req CertifyHostFJSReq) (CertifyHostFJSResp, error) {
	rep, err := fjs.CertifyFJS(req.Spec)
	if err != nil {
		return CertifyHostFJSResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "FJS certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "fjs_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostFJSResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostNagamochiIbaraki(_ context.Context, req CertifyHostNagamochiIbarakiReq) (CertifyHostNagamochiIbarakiResp, error) {
	rep, err := nagamochiibaraki.CertifyNagamochiIbaraki(req.Spec)
	if err != nil {
		return CertifyHostNagamochiIbarakiResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "Nagamochi-Ibaraki certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "nagamochi_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostNagamochiIbarakiResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
