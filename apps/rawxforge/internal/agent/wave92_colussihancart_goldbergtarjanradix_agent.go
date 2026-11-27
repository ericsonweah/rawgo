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
	"github.com/ericsonweah/rawgo/primitives/colussihancart"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostColussiHancart(_ context.Context, req CertifyHostColussiHancartReq) (CertifyHostColussiHancartResp, error) {
	rep, err := colussihancart.CertifyColussiHancart(req.Spec)
	if err != nil {
		return CertifyHostColussiHancartResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "colussihancart certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "colussihancart")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostColussiHancartResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostGoldbergTarjanRadix(_ context.Context, req CertifyHostGoldbergTarjanRadixReq) (CertifyHostGoldbergTarjanRadixResp, error) {
	rep, err := goldbergtarjanradix.CertifyGoldbergTarjanRadix(req.Spec)
	if err != nil {
		return CertifyHostGoldbergTarjanRadixResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "goldbergtarjanradix certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "goldbergtarjanradix")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostGoldbergTarjanRadixResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcConfigureActiveActiveOutlierPool(_ context.Context, req ConfigureActiveActiveOutlierPoolReq) (ConfigureActiveActiveOutlierPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureActiveActiveOutlierPoolResp{}, err
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localRel := es.ActiveReleaseID
	localProc := es.ActiveProcName
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return ConfigureActiveActiveOutlierPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local release required for active-active outlier pool")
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

	var (
		passiveCfg *proxy.PassiveHealthConfig
		outlierCfg *proxy.OutlierDetectionConfig
		retryCfg   proxy.RetryPolicy
	)

	if req.PeerEnabled {
		trimmedPeer := strings.TrimSpace(req.PeerTargetURL)
		parsed, err := url.Parse(trimmedPeer)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ConfigureActiveActiveOutlierPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid peer_target_url %q", req.PeerTargetURL)
		}
		backends = append(backends, proxy.BackendConfig{
			ID:     "peer-active-" + sanitizeID(req.EnvID),
			URL:    trimmedPeer,
			Weight: 50,
		})

		thresh := req.Consecutive5xxThreshold
		if thresh <= 0 {
			thresh = 3
		}
		cooldown := time.Duration(req.CooldownMS) * time.Millisecond
		if cooldown <= 0 {
			cooldown = 2500 * time.Millisecond
		}
		maxEject := time.Duration(req.MaxEjectionMS) * time.Millisecond
		if maxEject < cooldown {
			maxEject = cooldown * 4
		}
		maxPct := req.MaxEjectionPercent
		if maxPct <= 0 || maxPct > 100 {
			maxPct = 50
		}

		passiveCfg = &proxy.PassiveHealthConfig{
			FailureThreshold: thresh,
			Cooldown:         cooldown,
			TripStatusCodes:  []int{500, 502, 503, 504},
		}
		outlierCfg = &proxy.OutlierDetectionConfig{
			Consecutive5xxThreshold: thresh,
			SuccessRateMinHosts:     -1,
			BaseEjectionTime:        cooldown,
			MaxEjectionTime:         maxEject,
			MaxEjectionPercent:      maxPct,
		}
		maxAtt := req.RetryMaxAttempts
		if maxAtt <= 1 {
			maxAtt = 2
		}
		retryCfg = proxy.RetryPolicy{
			MaxAttempts:        maxAtt,
			Backoff:            5 * time.Millisecond,
			MaxBackoff:         25 * time.Millisecond,
			RetryOnStatusCodes: []int{500, 502, 503, 504},
		}
	}

	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerRoundRobin,
		AllowWebSocketUpgrade: true,
		Backends:              backends,
		PassiveHealth:         passiveCfg,
		OutlierDetection:      outlierCfg,
		Retry:                 retryCfg,
	}); err != nil {
		return ConfigureActiveActiveOutlierPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert active-active outlier pool failed", err)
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
		return ConfigureActiveActiveOutlierPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert active-active outlier route failed", err)
	}

	return ConfigureActiveActiveOutlierPoolResp{
		HostID:        ha.HostID,
		EnvID:         req.EnvID,
		PoolName:      poolName,
		TotalBackends: len(backends),
		UpdatedAt:     time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcGetActiveActiveOutlierSnapshot(_ context.Context, req GetActiveActiveOutlierSnapshotReq) (GetActiveActiveOutlierSnapshotResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetActiveActiveOutlierSnapshotResp{}, err
	}
	poolName := "pool-" + sanitizeID(req.EnvID)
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
		return GetActiveActiveOutlierSnapshotResp{
			HostID:                 ha.HostID,
			EnvID:                  req.EnvID,
			PoolName:               poolName,
			TotalBackends:          ps.TotalBackends,
			EligibleBackends:       ps.EligibleBackends,
			HealthyBackends:        ps.HealthyBackends,
			UnhealthyBackends:      ps.UnhealthyBackends,
			RetryAttemptsTotal:     ps.RetryAttemptsTotal,
			HealthTransitionsTotal: snap.HealthTransitionsTotal,
			Backends:               bStatuses,
		}, nil
	}
	return GetActiveActiveOutlierSnapshotResp{}, rpc.NewErrorf(rpc.CodeNotFound, "pool %q not found on host %s", poolName, ha.HostID)
}
