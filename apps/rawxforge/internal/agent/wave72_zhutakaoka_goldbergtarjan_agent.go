package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

func (ha *HostAgent) rpcCertifyHostZhuTakaoka(_ context.Context, req CertifyHostZhuTakaokaReq) (CertifyHostZhuTakaokaResp, error) {
	rep, err := zhutakaoka.CertifyZhuTakaoka(req.Spec)
	if err != nil {
		return CertifyHostZhuTakaokaResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "zhutakaoka: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "zhutakaoka-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostZhuTakaokaResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGoldbergTarjan(_ context.Context, req CertifyHostGoldbergTarjanReq) (CertifyHostGoldbergTarjanResp, error) {
	rep, err := goldbergtarjan.CertifyGoldbergTarjan(req.Spec)
	if err != nil {
		return CertifyHostGoldbergTarjanResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "goldbergtarjan: %v", err)
	}

	supCount := 0
	if ha.Supervisor != nil {
		supCount = len(ha.Supervisor.List())
	}

	dir := filepath.Join(ha.HostDir, "goldbergtarjan-proofs")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return CertifyHostGoldbergTarjanResp{
		HostID:          ha.HostID,
		SupervisedProcs: supCount,
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
