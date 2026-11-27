package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/reversefactor"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostReverseFactor(_ context.Context, req CertifyHostReverseFactorReq) (CertifyHostReverseFactorResp, error) {
	rep, err := reversefactor.CertifyReverseFactor(req.Spec)
	if err != nil {
		return CertifyHostReverseFactorResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "reversefactor certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "reversefactor")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostReverseFactorResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostOrlinLinMinCost(_ context.Context, req CertifyHostOrlinLinMinCostReq) (CertifyHostOrlinLinMinCostResp, error) {
	rep, err := orlinlinmincost.CertifyOrlinLinMinCost(req.Spec)
	if err != nil {
		return CertifyHostOrlinLinMinCostResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "orlinlinmincost certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "orlinlinmincost")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostOrlinLinMinCostResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcConfigureConsistentHashSessionPool(_ context.Context, req ConfigureConsistentHashSessionPoolReq) (ConfigureConsistentHashSessionPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureConsistentHashSessionPoolResp{}, err
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localRel := es.ActiveReleaseID
	localProc := es.ActiveProcName
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return ConfigureConsistentHashSessionPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local release required for consistent-hash session pool")
	}

	poolName := "pool-" + sanitizeID(req.EnvID)
	allowWS := true

	localBackendID := "primary-" + sanitizeID(req.EnvID)
	if localProc != "" {
		localBackendID = localProc
	} else if localRel != "" {
		localBackendID = localRel
	}

	backends := []proxy.BackendConfig{
		{
			ID:     localBackendID,
			URL:    "http://" + localHTTP,
			Weight: 50,
		},
	}

	if req.PeerEnabled {
		trimmedPeer := strings.TrimSpace(req.PeerTargetURL)
		parsed, err := url.Parse(trimmedPeer)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ConfigureConsistentHashSessionPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid peer_target_url %q", req.PeerTargetURL)
		}
		backends = append(backends, proxy.BackendConfig{
			ID:     "peer-chash-" + sanitizeID(req.EnvID),
			URL:    trimmedPeer,
			Weight: 50,
		})
	}

	affHdr := strings.TrimSpace(req.AffinityHeader)
	if affHdr == "" {
		affHdr = "X-Session-ID"
	}
	affCookie := strings.TrimSpace(req.AffinityCookie)
	if affCookie == "" {
		affCookie = "rf_sid"
	}

	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerConsistentHash,
		AffinityHeader:        affHdr,
		AffinityCookie:        affCookie,
		AllowWebSocketUpgrade: true,
		Backends:              backends,
		Retry: proxy.RetryPolicy{
			MaxAttempts:        2,
			Backoff:            5 * time.Millisecond,
			MaxBackoff:         25 * time.Millisecond,
			RetryOnStatusCodes: []int{500, 502, 503, 504},
		},
	}); err != nil {
		return ConfigureConsistentHashSessionPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert consistent-hash session pool failed", err)
	}

	rw := proxy.RewriteConfig{PreserveHost: true}
	if req.PeerEnabled && strings.TrimSpace(req.PeerHostHeader) != "" {
		rw = proxy.RewriteConfig{HostOverride: strings.TrimSpace(req.PeerHostHeader)}
	}
	if err := ha.EdgeProxy.UpsertRoute(proxy.RouteConfig{
		ID:                    "route-" + sanitizeID(req.EnvID),
		Priority:              100,
		Hosts:                 ha.routeHostsForEnv(req.EnvID, dom),
		PathPrefix:            "/",
		Pool:                  poolName,
		AllowWebSocketUpgrade: &allowWS,
		Rewrite:               rw,
	}); err != nil {
		return ConfigureConsistentHashSessionPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert consistent-hash session route failed", err)
	}

	return ConfigureConsistentHashSessionPoolResp{
		HostID:        ha.HostID,
		EnvID:         req.EnvID,
		PoolName:      poolName,
		TotalBackends: len(backends),
		UpdatedAt:     time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcSetConsistentHashPeerDrain(_ context.Context, req SetConsistentHashPeerDrainReq) (SetConsistentHashPeerDrainResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return SetConsistentHashPeerDrainResp{}, err
	}
	poolName := "pool-" + sanitizeID(req.EnvID)
	peerID := "peer-chash-" + sanitizeID(req.EnvID)
	if req.Draining {
		if err := ha.EdgeProxy.DrainBackend(poolName, peerID); err != nil {
			return SetConsistentHashPeerDrainResp{}, rpc.WrapError(rpc.CodeInternal, "drain peer backend failed", err)
		}
	} else {
		if err := ha.EdgeProxy.UndrainBackend(poolName, peerID); err != nil {
			return SetConsistentHashPeerDrainResp{}, rpc.WrapError(rpc.CodeInternal, "undrain peer backend failed", err)
		}
	}

	snap := ha.EdgeProxy.Snapshot()
	for _, ps := range snap.Pools {
		if ps.Name != poolName {
			continue
		}
		bStatuses := make([]domain.ActiveActiveOutlierBackendStatus, len(ps.Backends))
		for i, b := range ps.Backends {
			bStatuses[i] = domain.ActiveActiveOutlierBackendStatus{
				BackendID:            b.ID,
				TargetURL:            b.Target,
				State:                string(b.State),
				Eligible:             b.Eligible,
				RequestsTotal:        b.RequestsTotal,
				ErrorsTotal:          b.ErrorsTotal,
				PassiveFailures:      b.PassiveFailures,
				LastTransitionReason: b.LastTransitionReason,
			}
		}
		return SetConsistentHashPeerDrainResp{
			HostID:           ha.HostID,
			EnvID:            req.EnvID,
			PoolName:         poolName,
			DrainingBackends: ps.DrainingBackends,
			EligibleBackends: ps.EligibleBackends,
			Backends:         bStatuses,
		}, nil
	}
	return SetConsistentHashPeerDrainResp{}, rpc.NewErrorf(rpc.CodeNotFound, "pool %q not found on host %s", poolName, ha.HostID)
}
