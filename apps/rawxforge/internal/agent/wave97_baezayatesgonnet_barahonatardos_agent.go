package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func (ha *HostAgent) rpcCertifyHostBaezaYatesGonnet(_ context.Context, req CertifyHostBaezaYatesGonnetReq) (CertifyHostBaezaYatesGonnetResp, error) {
	rep, err := baezayatesgonnet.CertifyBaezaYatesGonnet(req.Spec)
	if err != nil {
		return CertifyHostBaezaYatesGonnetResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "baezayatesgonnet certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "baezayatesgonnet")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostBaezaYatesGonnetResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostBarahonaTardos(_ context.Context, req CertifyHostBarahonaTardosReq) (CertifyHostBarahonaTardosResp, error) {
	rep, err := barahonatardos.CertifyBarahonaTardos(req.Spec)
	if err != nil {
		return CertifyHostBarahonaTardosResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "barahonatardos certification failed", err)
	}
	procs := len(ha.Supervisor.List())
	recDir := filepath.Join(ha.HostDir, "barahonatardos")
	_ = os.MkdirAll(recDir, 0o700)
	recPath := filepath.Join(recDir, rep.ProofID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(recPath, raw, 0o600)
	}
	return CertifyHostBarahonaTardosResp{
		HostID:          ha.HostID,
		SupervisedProcs: procs,
		ReceiptPath:     recPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) inspectBlueGreenPoolStates(envID, activeSlot string, drainMS int64) BlueGreenStandbyPoolResp {
	poolName := "pool-" + sanitizeID(envID)
	blueID := "slot-blue-" + sanitizeID(envID)
	greenID := "slot-green-" + sanitizeID(envID)

	blueState := "unknown"
	greenState := "unknown"
	eligible := 0
	draining := 0

	snap := ha.EdgeProxy.Snapshot()
	for _, ps := range snap.Pools {
		if ps.Name != poolName {
			continue
		}
		eligible = ps.EligibleBackends
		draining = ps.DrainingBackends
		for _, bs := range ps.Backends {
			if bs.ID == blueID {
				blueState = string(bs.State)
			} else if bs.ID == greenID {
				greenState = string(bs.State)
			}
		}
	}
	return BlueGreenStandbyPoolResp{
		HostID:            ha.HostID,
		EnvID:             envID,
		PoolName:          poolName,
		ActiveSlot:        activeSlot,
		BlueBackendState:  blueState,
		GreenBackendState: greenState,
		DrainTimeoutMS:    drainMS,
		EligibleBackends:  eligible,
		DrainingBackends:  draining,
		UpdatedAt:         time.Now().UTC(),
	}
}

func (ha *HostAgent) rpcConfigureBlueGreenStandbyPool(_ context.Context, req ConfigureBlueGreenStandbyPoolReq) (BlueGreenStandbyPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return BlueGreenStandbyPoolResp{}, err
	}
	trimmedStandby := strings.TrimSpace(req.StandbyTargetURL)
	parsed, err := url.Parse(trimmedStandby)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return BlueGreenStandbyPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid standby_target_url %q", req.StandbyTargetURL)
	}

	activeSlot := strings.ToLower(strings.TrimSpace(req.ActiveSlot))
	if activeSlot == "" {
		activeSlot = "blue"
	}
	if activeSlot != "blue" && activeSlot != "green" {
		return BlueGreenStandbyPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "active_slot must be 'blue' or 'green' (got %q)", req.ActiveSlot)
	}

	drainMS := req.DrainTimeoutMS
	if drainMS <= 0 {
		drainMS = 2500
	}

	ha.mu.Lock()
	es := ha.envStateLocked(req.EnvID, req.Domain)
	localHTTP := es.ActiveHTTPAddr
	dom := defaultIfEmpty(req.Domain, es.Domain)
	ha.mu.Unlock()

	if localHTTP == "" {
		return BlueGreenStandbyPoolResp{}, rpc.NewError(rpc.CodeConflict, "active local Blue release required before configuring Blue/Green standby pool")
	}

	poolName := "pool-" + sanitizeID(req.EnvID)
	blueID := "slot-blue-" + sanitizeID(req.EnvID)
	greenID := "slot-green-" + sanitizeID(req.EnvID)
	timeouts := proxy.DefaultTimeoutPolicy()
	timeouts.DrainTimeout = time.Duration(drainMS) * time.Millisecond

	if err := ha.EdgeProxy.UpsertPool(proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerRoundRobin,
		AllowWebSocketUpgrade: true,
		Timeouts:              &timeouts,
		Backends: []proxy.BackendConfig{
			{ID: blueID, URL: "http://" + localHTTP, Weight: 100, Draining: activeSlot == "green"},
			{ID: greenID, URL: trimmedStandby, Weight: 100, Draining: activeSlot != "green"},
		},
		Retry: proxy.RetryPolicy{
			MaxAttempts: 1,
		},
	}); err != nil {
		return BlueGreenStandbyPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert blue/green pool failed", err)
	}

	// Explicitly enforce Undrain/Drain transitions in case pool already existed.
	if activeSlot == "green" {
		_ = ha.EdgeProxy.UndrainBackend(poolName, greenID)
		_ = ha.EdgeProxy.DrainBackend(poolName, blueID)
	} else {
		_ = ha.EdgeProxy.UndrainBackend(poolName, blueID)
		_ = ha.EdgeProxy.DrainBackend(poolName, greenID)
	}

	allowWS := true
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
		return BlueGreenStandbyPoolResp{}, rpc.WrapError(rpc.CodeInternal, "upsert blue/green route failed", err)
	}

	return ha.inspectBlueGreenPoolStates(req.EnvID, activeSlot, drainMS), nil
}

func (ha *HostAgent) rpcSwitchBlueGreenActiveBackend(_ context.Context, req SwitchBlueGreenActiveBackendReq) (BlueGreenStandbyPoolResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return BlueGreenStandbyPoolResp{}, err
	}
	target := strings.ToLower(strings.TrimSpace(req.TargetSlot))
	if target != "blue" && target != "green" {
		return BlueGreenStandbyPoolResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "target_slot must be 'blue' or 'green' (got %q)", req.TargetSlot)
	}

	poolName := "pool-" + sanitizeID(req.EnvID)
	blueID := "slot-blue-" + sanitizeID(req.EnvID)
	greenID := "slot-green-" + sanitizeID(req.EnvID)

	// CRITICAL ZERO-DROP ORDERING: Undrain incoming slot BEFORE draining outgoing slot so
	// EligibleBackends never drops to zero during host evacuation or instant failback!
	if target == "green" {
		if err := ha.EdgeProxy.UndrainBackend(poolName, greenID); err != nil {
			return BlueGreenStandbyPoolResp{}, rpc.WrapError(rpc.CodeInternal, "undrain green standby failed", err)
		}
		if err := ha.EdgeProxy.DrainBackend(poolName, blueID); err != nil {
			return BlueGreenStandbyPoolResp{}, rpc.WrapError(rpc.CodeInternal, "drain blue active failed", err)
		}
	} else {
		if err := ha.EdgeProxy.UndrainBackend(poolName, blueID); err != nil {
			return BlueGreenStandbyPoolResp{}, rpc.WrapError(rpc.CodeInternal, "undrain blue standby failed", err)
		}
		if err := ha.EdgeProxy.DrainBackend(poolName, greenID); err != nil {
			return BlueGreenStandbyPoolResp{}, rpc.WrapError(rpc.CodeInternal, "drain green active failed", err)
		}
	}

	return ha.inspectBlueGreenPoolStates(req.EnvID, target, 0), nil
}
