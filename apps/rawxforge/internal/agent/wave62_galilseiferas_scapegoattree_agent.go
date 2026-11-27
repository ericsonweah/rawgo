package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
)

func (ha *HostAgent) rpcCertifyHostGalilSeiferas(_ context.Context, req CertifyHostGalilSeiferasReq) (CertifyHostGalilSeiferasResp, error) {
	rep, err := galilseiferas.CertifyGalilSeiferas(req.Spec)
	if err != nil {
		return CertifyHostGalilSeiferasResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "galilseiferas: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "galilseiferas-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostGalilSeiferasResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostScapegoatTree(_ context.Context, req CertifyHostScapegoatTreeReq) (CertifyHostScapegoatTreeResp, error) {
	rep, err := scapegoattree.CertifyScapegoatTree(req.Spec)
	if err != nil {
		return CertifyHostScapegoatTreeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "scapegoattree: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "scapegoattree-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostScapegoatTreeResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
