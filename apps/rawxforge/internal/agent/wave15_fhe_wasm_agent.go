package agent

import (
	"context"
	"math/big"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func reconstructPaillierPublicKey(nHex string, bitLen int) (*fhe.PublicKey, error) {
	n, ok := new(big.Int).SetString(strings.TrimSpace(nHex), 16)
	if !ok || n.Sign() <= 0 {
		return nil, rpc.NewError(rpc.CodeInvalidArgument, "invalid Paillier modulus_n_hex")
	}
	nSq := new(big.Int).Mul(n, n)
	g := new(big.Int).Add(n, big.NewInt(1))
	halfN := new(big.Int).Rsh(n, 1)
	if bitLen <= 0 {
		bitLen = n.BitLen()
	}
	return &fhe.PublicKey{
		N:      n,
		NSq:    nSq,
		G:      g,
		HalfN:  halfN,
		BitLen: bitLen,
	}, nil
}

func (ha *HostAgent) rpcSealHostFHEUsageEnvelope(_ context.Context, req SealHostFHEUsageEnvelopeReq) (SealHostFHEUsageEnvelopeResp, error) {
	pk, err := reconstructPaillierPublicKey(req.ModulusNHex, req.BitLen)
	if err != nil {
		return SealHostFHEUsageEnvelopeResp{}, err
	}
	compMin := req.ComputeMinutes
	if compMin <= 0 {
		compMin = 60
	}
	egGB := req.EgressGB
	if egGB <= 0 {
		egGB = 5
	}
	reqs10k := req.TenThousandReqs
	if reqs10k <= 0 {
		reqs10k = 24
	}
	env, err := fhe.EncryptHostUsageSample(pk, req.TenantID, fhe.BlindHostUsagePlaintext{
		HostID:          ha.HostID,
		EpochID:         req.EpochID,
		ComputeMinutes:  compMin,
		EgressGB:        egGB,
		TenThousandReqs: reqs10k,
	})
	if err != nil {
		return SealHostFHEUsageEnvelopeResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "fhe encrypt failed: %v", err)
	}
	return SealHostFHEUsageEnvelopeResp{
		HostID:   ha.HostID,
		Envelope: env,
	}, nil
}

func (ha *HostAgent) rpcDeployHostWasmComponent(_ context.Context, req DeployHostWasmComponentReq) (DeployHostWasmComponentResp, error) {
	if ha.ComponentHost == nil {
		ha.ComponentHost = wasm.NewComponentCapabilityHost()
	}
	sum, err := ha.ComponentHost.DeploySandbox(req.Spec)
	if err != nil {
		return DeployHostWasmComponentResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "wasm component deploy failed: %v", err)
	}
	return DeployHostWasmComponentResp{
		HostID:  ha.HostID,
		Summary: sum,
	}, nil
}

func (ha *HostAgent) rpcInvokeHostWasmComponent(ctx context.Context, req InvokeHostWasmComponentReq) (InvokeHostWasmComponentResp, error) {
	if ha.ComponentHost == nil {
		ha.ComponentHost = wasm.NewComponentCapabilityHost()
	}
	rc, sum, err := ha.ComponentHost.InvokeComponent(ctx, req.SandboxID, req.Input)
	if err != nil {
		return InvokeHostWasmComponentResp{}, rpc.NewErrorf(rpc.CodeNotFound, "wasm component invoke failed: %v", err)
	}
	return InvokeHostWasmComponentResp{
		HostID:  ha.HostID,
		Receipt: rc,
		Summary: sum,
	}, nil
}
