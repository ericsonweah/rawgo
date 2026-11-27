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
	"github.com/ericsonweah/rawgo/primitives/outofkilter"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/wumanber"
)

func (ha *HostAgent) rpcCertifyHostWuManber(_ context.Context, req CertifyHostWuManberReq) (CertifyHostWuManberResp, error) {
	rep, err := wumanber.CertifyWuManber(req.Spec)
	if err != nil {
		return CertifyHostWuManberResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "wumanber certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "wumanber")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostWuManberResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostOutOfKilter(_ context.Context, req CertifyHostOutOfKilterReq) (CertifyHostOutOfKilterResp, error) {
	rep, err := outofkilter.CertifyOutOfKilter(req.Spec)
	if err != nil {
		return CertifyHostOutOfKilterResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "outofkilter certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "outofkilter")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostOutOfKilterResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcConfigureMaglevPool(_ context.Context, req ConfigureMaglevPoolReq) (ConfigureMaglevPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureMaglevPoolResp{}, err
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localRel := es.ActiveReleaseID
	localProc := es.ActiveProcName
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return ConfigureMaglevPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local release required for maglev pool")
	}

	poolName := "pool-" + sanitizeID(req.EnvID)
	allowWS := true

	localBackendID := "maglev-local-" + sanitizeID(req.EnvID)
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

	for i, p := range req.Peers {
		trimmed := strings.TrimSpace(p.TargetURL)
		parsed, err := url.Parse(trimmed)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ConfigureMaglevPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid peer[%d] target_url %q", i, p.TargetURL)
		}
		pid := strings.TrimSpace(p.PeerID)
		if pid == "" {
			pid = "maglev-peer-" + sanitizeID(req.EnvID)
		}
		w := p.Weight
		if w <= 0 {
			w = 50
		}
		backends = append(backends, proxy.BackendConfig{
			ID:       pid,
			URL:      trimmed,
			Weight:   w,
			Draining: p.Draining,
		})
	}

	tblSize := req.MaglevTableSize
	if tblSize <= 0 {
		tblSize = proxy.DefaultMaglevTableSize
	}
	hdr := strings.TrimSpace(req.HashKeyHeader)
	if hdr == "" {
		hdr = "X-Maglev-Key"
	}
	ck := strings.TrimSpace(req.HashKeyCookie)
	if ck == "" {
		ck = "rf_maglev"
	}

	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalanceMaglev,
		MaglevTableSize:       tblSize,
		HashKeyHeader:         hdr,
		HashKeyCookie:         ck,
		AllowWebSocketUpgrade: true,
		Backends:              backends,
		Retry: proxy.RetryPolicy{
			MaxAttempts:        2,
			Backoff:            5 * time.Millisecond,
			MaxBackoff:         25 * time.Millisecond,
			RetryOnStatusCodes: []int{500, 502, 503, 504},
		},
	}); err != nil {
		return ConfigureMaglevPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert maglev pool failed", err)
	}

	rw := proxy.RewriteConfig{PreserveHost: true}
	if strings.TrimSpace(req.HostHeaderOverride) != "" {
		rw = proxy.RewriteConfig{HostOverride: strings.TrimSpace(req.HostHeaderOverride)}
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
		return ConfigureMaglevPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert maglev route failed", err)
	}

	return ConfigureMaglevPoolResp{
		HostID:          ha.HostID,
		EnvID:           req.EnvID,
		PoolName:        poolName,
		Balancer:        string(proxy.BalanceMaglev),
		MaglevTableSize: tblSize,
		TotalBackends:   len(backends),
		UpdatedAt:       time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcSetMaglevBackendDrain(ctx context.Context, req SetMaglevBackendDrainReq) (GetMaglevPoolSnapshotResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetMaglevPoolSnapshotResp{}, err
	}
	poolName := "pool-" + sanitizeID(req.EnvID)
	bid := strings.TrimSpace(req.BackendID)
	if bid == "" {
		return GetMaglevPoolSnapshotResp{}, rpc.NewError(rpc.CodeInvalidArgument, "backend_id is required")
	}
	var err error
	if req.Draining {
		err = ha.EdgeProxy.DrainBackend(poolName, bid)
	} else {
		err = ha.EdgeProxy.UndrainBackend(poolName, bid)
	}
	if err != nil {
		return GetMaglevPoolSnapshotResp{}, rpc.WrapError(rpc.CodeInternal, "maglev drain toggle failed", err)
	}
	return ha.rpcGetMaglevPoolSnapshot(ctx, GetMaglevPoolSnapshotReq{EnvID: req.EnvID})
}

func (ha *HostAgent) rpcGetMaglevPoolSnapshot(_ context.Context, req GetMaglevPoolSnapshotReq) (GetMaglevPoolSnapshotResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetMaglevPoolSnapshotResp{}, err
	}
	poolName := "pool-" + sanitizeID(req.EnvID)
	snap := ha.EdgeProxy.Snapshot()
	for _, ps := range snap.Pools {
		if ps.Name != poolName {
			continue
		}
		items := make([]domain.MaglevBackendStatus, len(ps.Backends))
		drainingCnt := 0
		for i, b := range ps.Backends {
			isDrain := b.State == proxy.BackendDraining
			if isDrain {
				drainingCnt++
			}
			items[i] = domain.MaglevBackendStatus{
				BackendID:     b.ID,
				TargetURL:     b.Target,
				Weight:        b.Weight,
				State:         string(b.State),
				Draining:      isDrain,
				Eligible:      b.Eligible,
				RequestsTotal: b.RequestsTotal,
				ErrorsTotal:   b.ErrorsTotal,
			}
		}
		return GetMaglevPoolSnapshotResp{
			HostID:           ha.HostID,
			EnvID:            req.EnvID,
			PoolName:         poolName,
			Balancer:         string(ps.Balancer),
			EligibleBackends: ps.EligibleBackends,
			DrainingBackends: drainingCnt,
			Backends:         items,
		}, nil
	}
	return GetMaglevPoolSnapshotResp{}, rpc.NewErrorf(rpc.CodeNotFound, "pool %q not found on host %s", poolName, ha.HostID)
}
