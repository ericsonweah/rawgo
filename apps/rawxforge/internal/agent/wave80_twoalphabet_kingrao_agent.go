package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

func (ha *HostAgent) rpcCertifyHostTwoAlphabet(_ context.Context, req CertifyHostTwoAlphabetReq) (CertifyHostTwoAlphabetResp, error) {
	rep, err := twoalphabet.CertifyTwoAlphabet(req.Spec)
	if err != nil {
		return CertifyHostTwoAlphabetResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "TwoAlphabet certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "twoalphabet_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostTwoAlphabetResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostKingRao(_ context.Context, req CertifyHostKingRaoReq) (CertifyHostKingRaoResp, error) {
	rep, err := kingrao.CertifyKingRao(req.Spec)
	if err != nil {
		return CertifyHostKingRaoResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "KingRao certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "kingrao_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostKingRaoResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
