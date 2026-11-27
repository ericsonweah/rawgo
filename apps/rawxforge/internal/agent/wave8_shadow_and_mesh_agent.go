package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func (ha *HostAgent) rpcConfigureShadowMirror(ctx context.Context, req ConfigureShadowMirrorReq) (ConfigureShadowMirrorResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ConfigureShadowMirrorResp{}, err
	}

	ha.mu.Lock()
	envState := ha.envStateLocked(req.EnvID, "")
	envDom := envState.Domain
	activeRel := envState.ActiveReleaseID
	savedSpec := envState.ReleaseSpecs[activeRel]
	rl, rlErr := ha.layoutLocked(req.EnvID)
	ha.mu.Unlock()

	var hosts []string
	for _, d := range req.Domains {
		if nd := normalizeAgentLookupHost(d); nd != "" && !slices.Contains(hosts, nd) {
			hosts = append(hosts, nd)
		}
	}
	if nd := normalizeAgentLookupHost(envDom); nd != "" && !slices.Contains(hosts, nd) {
		hosts = append(hosts, nd)
	}
	for _, h := range ha.routeHostsForEnv(req.EnvID, envDom) {
		if nh := normalizeAgentLookupHost(h); nh != "" && !slices.Contains(hosts, nh) {
			hosts = append(hosts, nh)
		}
	}
	if len(hosts) == 0 {
		hosts = []string{"localhost"}
	}

	resolvedTarget := strings.TrimSpace(req.TargetURL)
	shadowProcRunning := false

	ha.shadowMu.Lock()
	oldShadowProc := ha.shadowProcs[req.EnvID]
	ha.shadowMu.Unlock()

	if !req.Enabled {
		if oldShadowProc != "" {
			ha.stopCandidate(oldShadowProc)
			ha.shadowMu.Lock()
			delete(ha.shadowProcs, req.EnvID)
			ha.shadowMu.Unlock()
		}
	} else if resolvedTarget == "" && strings.TrimSpace(req.ShadowReleaseID) != "" && rlErr == nil && rl != nil {
		shadowRelID := strings.TrimSpace(req.ShadowReleaseID)
		if err := validateSafeAgentID(shadowRelID, "shadow_release_id"); err != nil {
			return ConfigureShadowMirrorResp{}, err
		}
		relRec, exists := rl.State().Releases[shadowRelID]
		if !exists {
			return ConfigureShadowMirrorResp{}, rpc.NewErrorf(rpc.CodeNotFound, "shadow release %s not staged on host", shadowRelID)
		}
		if oldShadowProc != "" {
			ha.stopCandidate(oldShadowProc)
		}
		ha.mu.Lock()
		es := ha.envStateLocked(req.EnvID, envDom)
		relSpec, hasSpec := es.ReleaseSpecs[shadowRelID]
		ha.mu.Unlock()
		envVars := savedSpec.EnvVars
		secretKeys := savedSpec.SecretKeys
		allowRoot := savedSpec.AllowRoot
		runtimeUser := savedSpec.RuntimeUser
		if hasSpec && len(relSpec.EnvVars) > 0 {
			envVars = relSpec.EnvVars
			secretKeys = relSpec.SecretKeys
			allowRoot = relSpec.AllowRoot
			if relSpec.RuntimeUser != "" {
				runtimeUser = relSpec.RuntimeUser
			}
		}
		cand, cErr := ha.startCandidateProcess(ctx, req.EnvID, shadowRelID, relRec.Profile, cloneMap(envVars), slices.Clone(secretKeys), envDom, allowRoot, runtimeUser)
		if cErr != nil {
			return ConfigureShadowMirrorResp{}, rpc.WrapError(rpc.CodeInternal, "failed to launch dark shadow release process", cErr)
		}
		if _, hErr := ha.verifyMultiProtocolHealth(ctx, cand, relRec.Profile, envVars); hErr != nil {
			ha.stopCandidate(cand.ProcName)
			return ConfigureShadowMirrorResp{}, rpc.WrapError(rpc.CodeConflict, "dark shadow release failed health check", hErr)
		}
		resolvedTarget = "http://" + cand.HTTPAddr
		shadowProcRunning = true
		ha.shadowMu.Lock()
		ha.shadowProcs[req.EnvID] = cand.ProcName
		ha.shadowMu.Unlock()
	}

	pct := req.SamplePct
	if pct <= 0 {
		pct = 25
	}
	if pct > 100 {
		pct = 100
	}
	pol := proxy.ShadowDiffPolicy{
		Enabled:            req.Enabled && resolvedTarget != "",
		TargetURL:          resolvedTarget,
		SampleRateBps:      pct * 100,
		SafeMethodsOnly:    req.SafeMethodsOnly,
		RedactCredentials:  req.RedactCredentials,
		LatencyDeltaWarnMS: req.LatencyDeltaWarnMS,
	}
	for _, h := range hosts {
		if err := ha.ShadowRegistry.SetHostPolicy(h, pol); err != nil {
			return ConfigureShadowMirrorResp{}, rpc.WrapError(rpc.CodeInvalidArgument, err.Error(), err)
		}
	}

	req.Domains = hosts
	req.TargetURL = resolvedTarget
	req.SamplePct = pct
	ha.shadowMu.Lock()
	ha.shadowPolicies[req.EnvID] = req
	raw, _ := json.MarshalIndent(ha.shadowPolicies, "", "  ")
	_ = os.WriteFile(filepath.Join(ha.HostDir, "shadow_mirrors.json"), raw, 0o600)
	ha.shadowMu.Unlock()

	metrics := ha.ShadowRegistry.HostMetrics(hosts[0])
	return ConfigureShadowMirrorResp{
		EnvID:             req.EnvID,
		ResolvedTargetURL: resolvedTarget,
		ShadowProcRunning: shadowProcRunning,
		Metrics:           metrics,
	}, nil
}

func (ha *HostAgent) rpcGetShadowMirrorMetrics(_ context.Context, req GetShadowMirrorMetricsReq) (GetShadowMirrorMetricsResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return GetShadowMirrorMetricsResp{}, err
	}
	_ = ha.ShadowRegistry.WaitPending(context.Background())

	var lookupHost string
	for _, d := range req.Domains {
		if nd := normalizeAgentLookupHost(d); nd != "" {
			lookupHost = nd
			break
		}
	}
	if lookupHost == "" {
		ha.shadowMu.Lock()
		if saved, ok := ha.shadowPolicies[req.EnvID]; ok && len(saved.Domains) > 0 {
			lookupHost = saved.Domains[0]
		}
		ha.shadowMu.Unlock()
	}
	if lookupHost == "" {
		lookupHost = "localhost"
	}
	return GetShadowMirrorMetricsResp{
		EnvID:   req.EnvID,
		Metrics: ha.ShadowRegistry.HostMetrics(lookupHost),
	}, nil
}

func (ha *HostAgent) loadPersistedShadowMirrors() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "shadow_mirrors.json"))
	if err != nil {
		return
	}
	var saved map[string]ConfigureShadowMirrorReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	ha.shadowMu.Lock()
	ha.shadowPolicies = saved
	ha.shadowMu.Unlock()

	for _, req := range saved {
		if strings.TrimSpace(req.TargetURL) == "" {
			continue
		}
		pol := proxy.ShadowDiffPolicy{
			Enabled:            req.Enabled,
			TargetURL:          req.TargetURL,
			SampleRateBps:      max(1, min(100, req.SamplePct)) * 100,
			SafeMethodsOnly:    req.SafeMethodsOnly,
			RedactCredentials:  req.RedactCredentials,
			LatencyDeltaWarnMS: req.LatencyDeltaWarnMS,
		}
		for _, h := range req.Domains {
			_ = ha.ShadowRegistry.SetHostPolicy(h, pol)
		}
	}
}

func (ha *HostAgent) rpcProvisionWorkloadMeshCert(ctx context.Context, req ProvisionWorkloadMeshCertReq) (ProvisionWorkloadMeshCertResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ProvisionWorkloadMeshCertResp{}, err
	}
	verifiedID, serialHex, expiresAt, err := servicemesh.VerifyWorkloadPeerCert(
		[]byte(req.SVID.LeafCertPEM),
		[]byte(req.SVID.RootCAPEM),
		req.SVID.TrustDomain,
		time.Now().UTC(),
	)
	if err != nil {
		return ProvisionWorkloadMeshCertResp{}, rpc.WrapError(rpc.CodePermissionDenied, "untrusted SPIFFE workload SVID", err)
	}

	tlsCfg, err := servicemesh.BuildMutualTLSConfig(req.SVID, req.SVID.TrustDomain)
	if err != nil {
		return ProvisionWorkloadMeshCertResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "invalid SPIFFE mTLS keypair", err)
	}

	// Execute a real loopback TLS 1.3 mutual-TLS handshake self-verification on the customer host!
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ProvisionWorkloadMeshCertResp{}, rpc.WrapError(rpc.CodeInternal, "bind loopback mTLS verifier failed", err)
	}
	srv := &http.Server{
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 3 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(verifiedID))
		}),
	}
	go func() {
		_ = srv.ServeTLS(ln, "", "")
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	cliTLS := tlsCfg.Clone()
	httpCli := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{TLSClientConfig: cliTLS},
	}
	probeReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+ln.Addr().String()+"/mtls-self-check", nil)
	resp, err := httpCli.Do(probeReq)
	if err != nil {
		return ProvisionWorkloadMeshCertResp{}, rpc.WrapError(rpc.CodePermissionDenied, "loopback TLS 1.3 mTLS handshake verification failed", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	handshakeOK := resp.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == verifiedID

	meshRoot := filepath.Join(ha.HostDir, "mesh")
	if err := os.MkdirAll(meshRoot, 0o711); err != nil {
		return ProvisionWorkloadMeshCertResp{}, rpc.WrapError(rpc.CodeInternal, "mkdir host mesh root failed", err)
	}
	_ = os.Chmod(ha.HostDir, 0o711)
	_ = os.Chmod(meshRoot, 0o711)
	meshDir := filepath.Join(meshRoot, req.EnvID)
	if err := os.MkdirAll(meshDir, 0o700); err != nil {
		return ProvisionWorkloadMeshCertResp{}, rpc.WrapError(rpc.CodeInternal, "mkdir host mesh dir failed", err)
	}
	certPath := filepath.Join(meshDir, "svid_cert.pem")
	keyPath := filepath.Join(meshDir, "svid_key.pem")
	bundlePath := filepath.Join(meshDir, "mesh_ca_bundle.pem")

	if err := os.WriteFile(keyPath, []byte(req.SVID.PrivateKeyPEM), 0o600); err != nil {
		return ProvisionWorkloadMeshCertResp{}, err
	}
	if err := os.WriteFile(certPath, []byte(req.SVID.LeafCertPEM), 0o644); err != nil {
		return ProvisionWorkloadMeshCertResp{}, err
	}
	if err := os.WriteFile(bundlePath, []byte(req.SVID.RootCAPEM), 0o644); err != nil {
		return ProvisionWorkloadMeshCertResp{}, err
	}

	// On Linux hosts where rawxforge-agent runs as root and workloads run as non-root `rawxapp`,
	// grant ownership of this environment's isolated 0700 mesh directory and 0600 SVID key to its RuntimeUser.
	if os.Geteuid() == 0 {
		ha.mu.Lock()
		es := ha.envStateLocked(req.EnvID, "")
		rtUser := ""
		allowRoot := false
		if spec, ok := es.ReleaseSpecs[es.ActiveReleaseID]; ok {
			rtUser = strings.TrimSpace(spec.RuntimeUser)
			allowRoot = spec.AllowRoot
		}
		ha.mu.Unlock()
		if rtUser == "" && !allowRoot {
			rtUser = "rawxapp"
		}
		if rtUser != "" {
			if uid, gid, uerr := lookupRuntimeUserUIDGID(rtUser, true); uerr == nil && uid > 0 {
				_ = os.Chown(meshDir, uid, gid)
				_ = os.Chown(keyPath, uid, gid)
				_ = os.Chown(certPath, uid, gid)
				_ = os.Chown(bundlePath, uid, gid)
			}
		}
	}

	return ProvisionWorkloadMeshCertResp{
		EnvID:             req.EnvID,
		SPIFFEID:          verifiedID,
		SerialHex:         serialHex,
		CertPath:          certPath,
		KeyPath:           keyPath,
		BundlePath:        bundlePath,
		VerifiedHandshake: handshakeOK,
		ExpiresAt:         expiresAt,
	}, nil
}
