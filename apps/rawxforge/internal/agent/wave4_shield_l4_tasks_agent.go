package agent

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

type customL4Listener struct {
	RouteID        string         `json:"route_id"`
	EnvID          string         `json:"env_id"`
	Protocol       string         `json:"protocol"`
	ListenAddr     string         `json:"listen_addr"`
	BoundAddr      string         `json:"bound_addr"`
	TargetAddr     string         `json:"target_addr"`
	ExplicitTarget string         `json:"explicit_target,omitempty"`
	tcpLn          net.Listener   `json:"-"`
	udpPC          net.PacketConn `json:"-"`
	targetVal      atomic.Value   `json:"-"`
}

func (ha *HostAgent) rpcConfigureEdgeShield(_ context.Context, req ConfigureEdgeShieldReq) (ConfigureEdgeShieldResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureEdgeShieldResp{}, err
	}
	pol := proxy.EdgeShieldPolicy{
		Enabled:                  req.Enabled,
		RequestsPerSec:           req.RequestsPerSec,
		Burst:                    req.Burst,
		AllowedCIDRs:             req.AllowedCIDRs,
		DeniedCIDRs:              req.DeniedCIDRs,
		MaxBodyBytes:             req.MaxBodyBytes,
		BlockSQLiXSS:             req.BlockSQLiXSS,
		MaintenanceMode:          req.MaintenanceMode,
		MaintenanceTitle:         req.MaintenanceTitle,
		MaintenanceMessage:       req.MaintenanceMessage,
		MaintenanceRetryAfterSec: req.MaintenanceRetryAfterSec,
		MaintenanceBypassCIDRs:   req.MaintenanceBypassCIDRs,
		MaintenanceStatusURL:     req.MaintenanceStatusURL,
	}

	var domains []string
	for _, d := range req.Domains {
		if clean := strings.ToLower(strings.TrimSpace(d)); clean != "" {
			domains = append(domains, clean)
		}
	}
	for _, h := range ha.routeHostsForEnv(req.EnvID, "") {
		domains = append(domains, h)
	}
	if len(domains) == 0 {
		domains = []string{req.EnvID + ".local"}
	}
	ha.mu.Lock()
	if ha.shieldPolicies == nil {
		ha.shieldPolicies = make(map[string]ConfigureEdgeShieldReq)
	}
	req.Domains = domains
	ha.shieldPolicies[req.EnvID] = req
	raw, _ := json.MarshalIndent(ha.shieldPolicies, "", "  ")
	_ = os.WriteFile(filepath.Join(ha.HostDir, "edge_shields.json"), raw, 0o600)
	ha.mu.Unlock()

	if err := ha.EdgeShield.SetHostPolicy(pol, domains...); err != nil {
		return ConfigureEdgeShieldResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "invalid edge shield policy", err)
	}
	m := ha.EdgeShield.Metrics(domains[0])
	return ConfigureEdgeShieldResp{
		EnvID:                    req.EnvID,
		AllowedTotal:             m.AllowedTotal,
		RateLimitedTotal:         m.RateLimitedTotal,
		CIDRBlockedTotal:         m.CIDRBlockedTotal,
		OversizedBodyTotal:       m.OversizedBodyTotal,
		WAFBlockedTotal:          m.WAFBlockedTotal,
		MaintenanceServedTotal:   m.MaintenanceServedTotal,
		MaintenanceBypassedTotal: m.MaintenanceBypassedTotal,
	}, nil
}

func (ha *HostAgent) loadPersistedEdgeShields() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "edge_shields.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureEdgeShieldReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	ha.shieldPolicies = saved
	for _, req := range saved {
		_ = ha.EdgeShield.SetHostPolicy(proxy.EdgeShieldPolicy{
			Enabled:                  req.Enabled,
			RequestsPerSec:           req.RequestsPerSec,
			Burst:                    req.Burst,
			AllowedCIDRs:             req.AllowedCIDRs,
			DeniedCIDRs:              req.DeniedCIDRs,
			MaxBodyBytes:             req.MaxBodyBytes,
			BlockSQLiXSS:             req.BlockSQLiXSS,
			MaintenanceMode:          req.MaintenanceMode,
			MaintenanceTitle:         req.MaintenanceTitle,
			MaintenanceMessage:       req.MaintenanceMessage,
			MaintenanceRetryAfterSec: req.MaintenanceRetryAfterSec,
			MaintenanceBypassCIDRs:   req.MaintenanceBypassCIDRs,
			MaintenanceStatusURL:     req.MaintenanceStatusURL,
		}, req.Domains...)
	}
}

func (ha *HostAgent) resolveEnvTargetAddrLocked(envID, proto, explicitTarget string) string {
	if clean := strings.TrimSpace(explicitTarget); clean != "" {
		return clean
	}
	st, ok := ha.envs[envID]
	if !ok || st == nil {
		return ""
	}
	if proto == "udp" {
		return strings.TrimSpace(st.ActiveUDPAddr)
	}
	if strings.TrimSpace(st.ActiveTCPAddr) != "" {
		return strings.TrimSpace(st.ActiveTCPAddr)
	}
	return strings.TrimSpace(st.ActiveHTTPAddr)
}

func (ha *HostAgent) rpcUpsertL4Route(_ context.Context, req UpsertL4RouteReq) (UpsertL4RouteResp, error) {
	if err := validateSafeAgentID(req.RouteID, "route_id"); err != nil {
		return UpsertL4RouteResp{}, err
	}
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return UpsertL4RouteResp{}, err
	}
	proto := strings.ToLower(strings.TrimSpace(req.Protocol))
	if proto != "tcp" && proto != "udp" {
		return UpsertL4RouteResp{}, rpc.NewError(rpc.CodeInvalidArgument, "protocol must be tcp or udp")
	}
	listenAddr := defaultAddr(req.ListenAddr)

	ha.mu.Lock()
	defer ha.mu.Unlock()

	explicitTarget := strings.TrimSpace(req.TargetAddr)
	targetAddr := ha.resolveEnvTargetAddrLocked(req.EnvID, proto, explicitTarget)
	if targetAddr == "" {
		return UpsertL4RouteResp{}, rpc.NewError(rpc.CodeInvalidArgument, "target_addr is empty and environment has no active upstream")
	}

	if ha.customL4 == nil {
		ha.customL4 = make(map[string]*customL4Listener)
	}
	if existing, ok := ha.customL4[req.RouteID]; ok && existing != nil {
		if existing.Protocol == proto && (req.ListenAddr == "" || existing.ListenAddr == listenAddr || existing.BoundAddr == listenAddr) {
			existing.ExplicitTarget = explicitTarget
			existing.TargetAddr = targetAddr
			existing.targetVal.Store(targetAddr)
			ha.persistCustomL4Locked()
			return UpsertL4RouteResp{
				RouteID:    req.RouteID,
				Protocol:   proto,
				BoundAddr:  existing.BoundAddr,
				TargetAddr: targetAddr,
			}, nil
		}
		if existing.tcpLn != nil {
			_ = existing.tcpLn.Close()
		}
		if existing.udpPC != nil {
			_ = existing.udpPC.Close()
		}
		delete(ha.customL4, req.RouteID)
	}

	entry := &customL4Listener{
		RouteID:        req.RouteID,
		EnvID:          req.EnvID,
		Protocol:       proto,
		ListenAddr:     listenAddr,
		TargetAddr:     targetAddr,
		ExplicitTarget: explicitTarget,
	}
	entry.targetVal.Store(targetAddr)

	if proto == "tcp" {
		ln, err := net.Listen("tcp", listenAddr)
		if err != nil {
			return UpsertL4RouteResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "listen tcp failed", err)
		}
		entry.tcpLn = ln
		entry.BoundAddr = ln.Addr().String()
		ha.bgWG.Add(1)
		go func(l net.Listener, tv *atomic.Value) {
			defer ha.bgWG.Done()
			serveTCPForwarder(ha.bgCtx, l, tv)
		}(ln, &entry.targetVal)
	} else {
		pc, err := net.ListenPacket("udp", listenAddr)
		if err != nil {
			return UpsertL4RouteResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "listen udp failed", err)
		}
		entry.udpPC = pc
		entry.BoundAddr = pc.LocalAddr().String()
		ha.bgWG.Add(1)
		go func(p net.PacketConn, tv *atomic.Value) {
			defer ha.bgWG.Done()
			serveUDPForwarder(ha.bgCtx, p, tv)
		}(pc, &entry.targetVal)
	}

	ha.customL4[req.RouteID] = entry
	ha.persistCustomL4Locked()
	return UpsertL4RouteResp{
		RouteID:    req.RouteID,
		Protocol:   proto,
		BoundAddr:  entry.BoundAddr,
		TargetAddr: targetAddr,
	}, nil
}

func (ha *HostAgent) rpcRemoveL4Route(_ context.Context, req RemoveL4RouteReq) (RemoveL4RouteResp, error) {
	if err := validateSafeAgentID(req.RouteID, "route_id"); err != nil {
		return RemoveL4RouteResp{}, err
	}
	ha.mu.Lock()
	defer ha.mu.Unlock()
	existing, ok := ha.customL4[req.RouteID]
	if !ok || existing == nil {
		return RemoveL4RouteResp{RouteID: req.RouteID, Removed: false}, nil
	}
	if existing.tcpLn != nil {
		_ = existing.tcpLn.Close()
	}
	if existing.udpPC != nil {
		_ = existing.udpPC.Close()
	}
	delete(ha.customL4, req.RouteID)
	ha.persistCustomL4Locked()
	return RemoveL4RouteResp{RouteID: req.RouteID, Removed: true}, nil
}

func (ha *HostAgent) persistCustomL4Locked() {
	raw, _ := json.MarshalIndent(ha.customL4, "", "  ")
	_ = os.WriteFile(filepath.Join(ha.HostDir, "custom_l4_routes.json"), raw, 0o600)
}

func (ha *HostAgent) refreshAllCustomL4TargetsLocked() {
	if len(ha.customL4) == 0 {
		return
	}
	changed := false
	for _, r := range ha.customL4 {
		if r == nil || strings.TrimSpace(r.ExplicitTarget) != "" {
			continue
		}
		nextTarget := ha.resolveEnvTargetAddrLocked(r.EnvID, r.Protocol, "")
		if nextTarget != "" && nextTarget != r.TargetAddr {
			r.TargetAddr = nextTarget
			r.targetVal.Store(nextTarget)
			changed = true
		}
	}
	if changed {
		ha.persistCustomL4Locked()
	}
}

func (ha *HostAgent) removeCustomL4ForEnvLocked(envID string) {
	if len(ha.customL4) == 0 {
		return
	}
	removed := false
	for id, r := range ha.customL4 {
		if r == nil || r.EnvID != envID {
			continue
		}
		if r.tcpLn != nil {
			_ = r.tcpLn.Close()
		}
		if r.udpPC != nil {
			_ = r.udpPC.Close()
		}
		delete(ha.customL4, id)
		removed = true
	}
	if removed {
		ha.persistCustomL4Locked()
	}
}

func (ha *HostAgent) closeCustomL4Locked() {
	for _, r := range ha.customL4 {
		if r == nil {
			continue
		}
		if r.tcpLn != nil {
			_ = r.tcpLn.Close()
		}
		if r.udpPC != nil {
			_ = r.udpPC.Close()
		}
	}
}

func (ha *HostAgent) rpcRunReleaseTask(ctx context.Context, req RunReleaseTaskReq) (RunReleaseTaskResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return RunReleaseTaskResp{}, err
	}
	tokens := append([]string{req.Command}, req.Args...)
	if err := profiles.ValidateCommandTokens(tokens); err != nil {
		return RunReleaseTaskResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "unsafe release task command rejected", err)
	}

	ha.mu.Lock()
	envState := ha.envStateLocked(req.EnvID, "")
	activeRel := envState.ActiveReleaseID
	mergedEnv := make(map[string]string)
	var secretKeys []string
	var savedAllowRoot bool
	var savedRuntimeUser string
	if activeRel != "" {
		if spec, ok := envState.ReleaseSpecs[activeRel]; ok {
			for k, v := range spec.EnvVars {
				mergedEnv[k] = v
			}
			secretKeys = append(secretKeys, spec.SecretKeys...)
			savedAllowRoot = spec.AllowRoot
			savedRuntimeUser = spec.RuntimeUser
		}
	}
	ha.mu.Unlock()

	cleanRuntimeUser := strings.TrimSpace(req.RuntimeUser)
	allowRoot := req.AllowRoot
	if cleanRuntimeUser == "" {
		cleanRuntimeUser = strings.TrimSpace(savedRuntimeUser)
		if !req.AllowRoot {
			allowRoot = savedAllowRoot
		}
	}
	if cleanRuntimeUser != "" {
		if err := validateSafeAgentID(cleanRuntimeUser, "runtime_user"); err != nil {
			return RunReleaseTaskResp{}, err
		}
		if strings.EqualFold(cleanRuntimeUser, "root") && !allowRoot {
			return RunReleaseTaskResp{}, rpc.NewErrorf(rpc.CodePermissionDenied, "release task runtime_user=root requires allow_root")
		}
	}
	if os.Geteuid() == 0 && !allowRoot && cleanRuntimeUser == "" {
		return RunReleaseTaskResp{}, rpc.NewErrorf(rpc.CodePermissionDenied, "non-root runtime_user is required for release tasks when agent runs as root")
	}

	for k, v := range req.EnvVars {
		mergedEnv[k] = v
	}
	secretKeys = append(secretKeys, req.SecretKeys...)

	workDir := filepath.Join(ha.HostDir, "envs", req.EnvID, "shared")
	if activeRel != "" {
		relCandidate := filepath.Join(ha.HostDir, "envs", req.EnvID, "releases", activeRel)
		if st, err := os.Stat(relCandidate); err == nil && st.IsDir() {
			workDir = relCandidate
		}
	}
	_ = os.MkdirAll(workDir, 0o750)

	timeout := time.Duration(req.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 60*time.Second {
		timeout = 30 * time.Second
	}

	cmdBin := findHostBin(req.Command, filepath.Join(workDir, req.Command))
	cmdArgs := append([]string(nil), req.Args...)
	mergedEnv["PATH"] = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	mergedEnv["HOME"] = workDir

	if os.Geteuid() == 0 && cleanRuntimeUser != "" && !strings.EqualFold(cleanRuntimeUser, "root") {
		uid, gid, uerr := lookupRuntimeUserUIDGID(cleanRuntimeUser, allowRoot)
		if uerr != nil {
			return RunReleaseTaskResp{}, rpc.WrapError(rpc.CodePermissionDenied, "invalid release task runtime_user", uerr)
		}
		_ = os.Chown(filepath.Join(ha.HostDir, "envs", req.EnvID, "shared"), uid, gid)
		_ = os.Chown(workDir, uid, gid)
		runuserBin := findHostBin("runuser", "/usr/sbin/runuser", "/sbin/runuser")
		if runuserBin == "" {
			return RunReleaseTaskResp{}, rpc.NewErrorf(rpc.CodeInternal, "runuser executable required on host to drop release task privileges to %s", cleanRuntimeUser)
		}
		mergedEnv["USER"] = cleanRuntimeUser
		mergedEnv["LOGNAME"] = cleanRuntimeUser
		cmdArgs = append([]string{"-u", cleanRuntimeUser, "--", cmdBin}, cmdArgs...)
		cmdBin = runuserBin
	}

	res, err := pm.RunOneShotTask(ctx, pm.OneShotSpec{
		Command:        cmdBin,
		Args:           cmdArgs,
		WorkingDir:     workDir,
		Env:            mergedEnv,
		InheritEnv:     false,
		Timeout:        timeout,
		KillGrace:      400 * time.Millisecond,
		MaxOutputBytes: 64 * 1024,
	})
	if err != nil {
		return RunReleaseTaskResp{}, rpc.WrapError(rpc.CodeInternal, "release task execution failed", err)
	}

	out := res.Output
	for _, sk := range secretKeys {
		if sv := mergedEnv[sk]; len(sv) >= 4 {
			out = strings.ReplaceAll(out, sv, "[REDACTED]")
		}
	}

	return RunReleaseTaskResp{
		EnvID:      req.EnvID,
		TaskExecID: req.TaskExecID,
		ReleaseID:  activeRel,
		ExitCode:   res.ExitCode,
		TimedOut:   res.TimedOut,
		Truncated:  res.Truncated,
		DurationMS: max(int64(1), res.DurationMS),
		Output:     out,
	}, nil
}
