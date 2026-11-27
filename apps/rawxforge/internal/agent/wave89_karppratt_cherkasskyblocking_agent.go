package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/cherkasskyblocking"
	"github.com/ericsonweah/rawgo/primitives/karppratt"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostKarpPratt(_ context.Context, req CertifyHostKarpPrattReq) (CertifyHostKarpPrattResp, error) {
	rep, err := karppratt.CertifyKarpPratt(req.Spec)
	if err != nil {
		return CertifyHostKarpPrattResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "KarpPratt certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "karppratt_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostKarpPrattResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostCherkasskyBlocking(_ context.Context, req CertifyHostCherkasskyBlockingReq) (CertifyHostCherkasskyBlockingResp, error) {
	rep, err := cherkasskyblocking.CertifyCherkasskyBlocking(req.Spec)
	if err != nil {
		return CertifyHostCherkasskyBlockingResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "CherkasskyBlocking certification failed", err)
	}
	procs := 0
	if ha.Supervisor != nil {
		procs = len(ha.Supervisor.List())
	}
	recDir := filepath.Join(ha.HostDir, "cherkasskyblocking_receipts")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, jerr := json.MarshalIndent(rep, "", "  "); jerr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCherkasskyBlockingResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}
