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
	"github.com/ericsonweah/rawgo/primitives/allauzenraffinot"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/tardosmincost"
)

func (ha *HostAgent) rpcCertifyHostAllauzenRaffinot(_ context.Context, req CertifyHostAllauzenRaffinotReq) (CertifyHostAllauzenRaffinotResp, error) {
	rep, err := allauzenraffinot.CertifyAllauzenRaffinot(req.Spec)
	if err != nil {
		return CertifyHostAllauzenRaffinotResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "allauzenraffinot certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "allauzenraffinot")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostAllauzenRaffinotResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostTardosMinCost(_ context.Context, req CertifyHostTardosMinCostReq) (CertifyHostTardosMinCostResp, error) {
	rep, err := tardosmincost.CertifyTardosMinCost(req.Spec)
	if err != nil {
		return CertifyHostTardosMinCostResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "tardosmincost certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "tardosmincost")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostTardosMinCostResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcConfigureLeastInFlightPool(_ context.Context, req ConfigureLeastInFlightPoolReq) (ConfigureLeastInFlightPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureLeastInFlightPoolResp{}, err
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localRel := es.ActiveReleaseID
	localProc := es.ActiveProcName
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return ConfigureLeastInFlightPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local release required for least-in-flight pool")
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
			ID:          localBackendID,
			URL:         "http://" + localHTTP,
			Weight:      50,
			MaxInFlight: max(0, req.PrimaryMaxInFlight),
		},
	}

	if req.PeerEnabled {
		trimmedPeer := strings.TrimSpace(req.PeerTargetURL)
		parsed, err := url.Parse(trimmedPeer)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ConfigureLeastInFlightPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid peer_target_url %q", req.PeerTargetURL)
		}
		backends = append(backends, proxy.BackendConfig{
			ID:          "peer-lif-" + sanitizeID(req.EnvID),
			URL:         trimmedPeer,
			Weight:      50,
			MaxInFlight: max(0, req.PeerMaxInFlight),
		})
	}

	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerLeastInFlight,
		AllowWebSocketUpgrade: true,
		Backends:              backends,
		Retry: proxy.RetryPolicy{
			MaxAttempts:        2,
			Backoff:            5 * time.Millisecond,
			MaxBackoff:         25 * time.Millisecond,
			RetryOnStatusCodes: []int{500, 502, 503, 504},
		},
	}); err != nil {
		return ConfigureLeastInFlightPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert least-in-flight pool failed", err)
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
		return ConfigureLeastInFlightPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert least-in-flight route failed", err)
	}

	return ConfigureLeastInFlightPoolResp{
		HostID:        ha.HostID,
		EnvID:         req.EnvID,
		PoolName:      poolName,
		Balancer:      string(proxy.BalancerLeastInFlight),
		TotalBackends: len(backends),
		UpdatedAt:     time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcGetLeastInFlightPoolSnapshot(_ context.Context, req GetLeastInFlightPoolSnapshotReq) (GetLeastInFlightPoolSnapshotResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetLeastInFlightPoolSnapshotResp{}, err
	}
	poolName := "pool-" + sanitizeID(req.EnvID)
	snap := ha.EdgeProxy.Snapshot()
	for _, ps := range snap.Pools {
		if ps.Name != poolName {
			continue
		}
		items := make([]domain.LeastInFlightBackendStatus, len(ps.Backends))
		for i, b := range ps.Backends {
			items[i] = domain.LeastInFlightBackendStatus{
				BackendID:             b.ID,
				TargetURL:             b.Target,
				State:                 string(b.State),
				Eligible:              b.Eligible,
				InFlight:              b.InFlight,
				MaxInFlight:           int(b.MaxInFlight),
				RequestsTotal:         b.RequestsTotal,
				ErrorsTotal:           b.ErrorsTotal,
				RejectedOverloadTotal: b.RejectedOverloadTotal,
			}
		}
		return GetLeastInFlightPoolSnapshotResp{
			HostID:           ha.HostID,
			EnvID:            req.EnvID,
			PoolName:         poolName,
			Balancer:         string(ps.Balancer),
			EligibleBackends: ps.EligibleBackends,
			Backends:         items,
		}, nil
	}
	return GetLeastInFlightPoolSnapshotResp{}, rpc.NewErrorf(rpc.CodeNotFound, "pool %q not found on host %s", poolName, ha.HostID)
}
