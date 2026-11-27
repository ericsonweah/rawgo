package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/commentzwalter"
	"github.com/ericsonweah/rawgo/primitives/kleincyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostCommentzWalter(_ context.Context, req CertifyHostCommentzWalterReq) (CertifyHostCommentzWalterResp, error) {
	rep, err := commentzwalter.CertifyCommentzWalter(req.Spec)
	if err != nil {
		return CertifyHostCommentzWalterResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "commentzwalter certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "commentzwalter")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostCommentzWalterResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostKleinCycleCanceling(_ context.Context, req CertifyHostKleinCycleCancelingReq) (CertifyHostKleinCycleCancelingResp, error) {
	rep, err := kleincyclecanceling.CertifyKleinCycleCanceling(req.Spec)
	if err != nil {
		return CertifyHostKleinCycleCancelingResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "kleincyclecanceling certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "kleincyclecanceling")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostKleinCycleCancelingResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcConfigureWeightedCanaryPool(_ context.Context, req ConfigureWeightedCanaryPoolReq) (ConfigureWeightedCanaryPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureWeightedCanaryPoolResp{}, err
	}
	if req.CanaryWeightPct < 0 || req.CanaryWeightPct > 100 {
		return ConfigureWeightedCanaryPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "canary_weight_pct must be in 0..100 (got %d)", req.CanaryWeightPct)
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localRel := es.ActiveReleaseID
	localProc := es.ActiveProcName
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return ConfigureWeightedCanaryPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local release required for cross-host weighted canary pool")
	}

	stableWeight := 100 - req.CanaryWeightPct
	canaryWeight := req.CanaryWeightPct
	poolName := "pool-" + sanitizeID(req.EnvID)
	allowWS := true

	var backends []proxy.BackendConfig
	localID := defaultIfEmpty(localProc, defaultIfEmpty(localRel, "stable-local-"+sanitizeID(req.EnvID)))

	if canaryWeight == 0 {
		backends = []proxy.BackendConfig{
			{ID: localID, URL: "http://" + localHTTP, Weight: 100},
		}
	} else {
		trimmedCanary := strings.TrimSpace(req.CanaryTargetURL)
		parsed, err := url.Parse(trimmedCanary)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ConfigureWeightedCanaryPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid canary_target_url %q", req.CanaryTargetURL)
		}
		if stableWeight > 0 {
			backends = append(backends, proxy.BackendConfig{
				ID:     localID,
				URL:    "http://" + localHTTP,
				Weight: stableWeight,
			})
		}
		backends = append(backends, proxy.BackendConfig{
			ID:     "canary-remote-" + sanitizeID(req.EnvID),
			URL:    trimmedCanary,
			Weight: canaryWeight,
		})
	}

	balancer := proxy.BalancerRoundRobin
	if len(backends) > 1 {
		balancer = proxy.BalancerWeighted
	}
	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              balancer,
		AllowWebSocketUpgrade: true,
		Backends:              backends,
		Retry: proxy.RetryPolicy{
			MaxAttempts: 1, // Zero automatic retry masking so exact SWRR weights and canary 5xx signals are crisp!
		},
	}); err != nil {
		return ConfigureWeightedCanaryPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert weighted canary pool failed", err)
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
		return ConfigureWeightedCanaryPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert weighted canary route failed", err)
	}

	return ConfigureWeightedCanaryPoolResp{
		HostID:          ha.HostID,
		EnvID:           req.EnvID,
		PoolName:        poolName,
		Balancer:        string(balancer),
		StableWeightPct: stableWeight,
		CanaryWeightPct: canaryWeight,
		TotalBackends:   len(backends),
		UpdatedAt:       time.Now().UTC(),
	}, nil
}
