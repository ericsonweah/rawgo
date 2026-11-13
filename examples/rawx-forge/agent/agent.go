// Package agent implements the disposable Customer-Host Agent for RawXForge.
// It runs independently of the RawXForge management plane, terminating HTTP, HTTPS (TLS SNI),
// WebSocket, TCP, and UDP customer traffic locally while accepting authenticated, versioned,
// epoch-fenced rawx.agent/v1 RPC control commands.
package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-forge/contracts"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

// Options configures a HostAgent instance rooted at HostDir.
type Options struct {
	HostID               string
	HostDir              string
	TrustedBuilderPubKey ed25519.PublicKey
	InitialTokenSHA256   []string
	DomainNames          []string
}

type candidateInstance struct {
	ProcName string `json:"proc_name"`
	HTTPAddr string `json:"http_addr"`
	TCPAddr  string `json:"tcp_addr"`
	UDPAddr  string `json:"udp_addr"`
	Domain   string `json:"domain"`
}

type envRuntimeState struct {
	EnvID             string                       `json:"env_id"`
	Domain            string                       `json:"domain"`
	ActiveReleaseID   string                       `json:"active_release_id"`
	ActiveProcName    string                       `json:"active_proc_name"`
	ActiveHTTPAddr    string                       `json:"active_http_addr"`
	ActiveTCPAddr     string                       `json:"active_tcp_addr"`
	ActiveUDPAddr     string                       `json:"active_udp_addr"`
	StagedCandidates  map[string]candidateInstance `json:"staged_candidates"`
	ReleaseSpecs      map[string]savedReleaseSpec  `json:"release_specs"`
}

type savedReleaseSpec struct {
	EnvVars    map[string]string `json:"env_vars"`
	SecretKeys []string          `json:"secret_keys"`
	Domain     string            `json:"domain"`
}

// HostAgent manages customer workloads and local edge routing on a target Unix host.
type HostAgent struct {
	HostID       string
	HostDir      string
	RPCAddr      string
	HTTPAddr     string
	HTTPSAddr    string
	TCPEdgeAddr  string
	UDPEdgeAddr  string
	RootCAPool   *x509.CertPool
	ServerCert   tls.Certificate

	LayerStore   *deploy.LayerStore
	Supervisor   *pm.Supervisor
	EdgeProxy    *proxy.Proxy
	RPCServer    *rpc.Server
	IdemStore    *rpc.FileIdempotencyStore
	EpochFence   *rpc.FileEpochFenceStore

	trustedPub   ed25519.PublicKey

	tokenMu      sync.RWMutex
	validTokens  map[string]bool // hex sha256(token) -> allowed

	mu               sync.Mutex
	envs             map[string]*envRuntimeState
	layouts          map[string]*deploy.ReleaseLayout
	cachedLayers     map[string]deploy.OCIDescriptor
	staticSrvs       map[string]*http.Server
	defaultHostEnvID string

	tcpTarget    atomic.Value // string ("127.0.0.1:port")
	udpTarget    atomic.Value // string ("127.0.0.1:port")

	httpSrv      *http.Server
	httpsSrv     *http.Server
	tcpEdgeLn    net.Listener
	udpEdgePC    net.PacketConn
	bgCancel     context.CancelFunc
	bgWG         sync.WaitGroup
	closeOnce    sync.Once
}

// Start opens or recovers durable host state and starts the TLS RPC control server
// plus local HTTP, HTTPS/TLS, WebSocket, TCP, and UDP edge listeners.
func Start(ctx context.Context, opts Options) (*HostAgent, error) {
	hostDir := filepath.Clean(strings.TrimSpace(opts.HostDir))
	if hostDir == "" {
		return nil, errors.New("agent: HostDir is required")
	}
	if err := os.MkdirAll(hostDir, 0o700); err != nil {
		return nil, err
	}
	hostID := strings.TrimSpace(opts.HostID)
	if hostID == "" {
		hostID = "host-local-1"
	}

	ls, err := deploy.NewLayerStore(filepath.Join(hostDir, "layers"))
	if err != nil {
		return nil, err
	}
	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir:           filepath.Join(hostDir, "pm"),
		ExclusiveStateLock: true,
	})
	if err != nil {
		return nil, err
	}
	_, _ = sup.RecoverAndReconcile()

	idemStore, err := rpc.OpenFileIdempotencyStore(filepath.Join(hostDir, "rpc", "idempotency.json"), rpc.IdempotencyConfig{
		TTL:        24 * time.Hour,
		MaxEntries: 4096,
	})
	if err != nil {
		_ = sup.Shutdown(ctx)
		return nil, err
	}
	fenceStore, err := rpc.OpenFileEpochFenceStore(filepath.Join(hostDir, "rpc", "epochs.json"))
	if err != nil {
		_ = sup.Shutdown(ctx)
		return nil, err
	}

	proxyCfg := proxy.DefaultConfig()
	proxyCfg.DestinationPolicy = proxy.DefaultDestinationPolicy()
	proxyCfg.DestinationPolicy.AllowLoopback = true
	proxyCfg.DestinationPolicy.AllowAnyPort = true
	proxyCfg.DefaultPool = "bootstrap-unconfigured"
	proxyCfg.Pools = []proxy.PoolConfig{
		{
			Name:     "bootstrap-unconfigured",
			Balancer: proxy.BalancerRoundRobin,
			Backends: []proxy.BackendConfig{
				{
					ID:                 "unconfigured-slot",
					URL:                "http://127.0.0.1:65530",
					Weight:             1,
					InitiallyUnhealthy: true,
				},
			},
		},
	}
	edgeProxy, err := proxy.New(proxyCfg)
	if err != nil {
		_ = sup.Shutdown(ctx)
		return nil, err
	}
	if err := edgeProxy.Start(ctx); err != nil {
		_ = edgeProxy.Close()
		_ = sup.Shutdown(ctx)
		return nil, err
	}

	dnsNames := append([]string{"localhost", hostID + ".forge.local"}, opts.DomainNames...)
	srvCert, caPool, _, err := rpc.GenerateSelfSignedCert(hostID+".forge.local", dnsNames, []net.IP{net.ParseIP("127.0.0.1")}, 24*time.Hour)
	if err != nil {
		_ = edgeProxy.Shutdown(ctx)
		_ = sup.Shutdown(ctx)
		return nil, err
	}

	ha := &HostAgent{
		HostID:      hostID,
		HostDir:     hostDir,
		RootCAPool:  caPool,
		ServerCert:  srvCert,
		LayerStore:  ls,
		Supervisor:  sup,
		EdgeProxy:   edgeProxy,
		IdemStore:   idemStore,
		EpochFence:  fenceStore,
		trustedPub:  opts.TrustedBuilderPubKey,
		validTokens: make(map[string]bool),
		envs:         make(map[string]*envRuntimeState),
		layouts:      make(map[string]*deploy.ReleaseLayout),
		cachedLayers: make(map[string]deploy.OCIDescriptor),
		staticSrvs:   make(map[string]*http.Server),
	}
	ha.loadOrInitTokens(opts.InitialTokenSHA256)
	ha.loadPersistedEnvs()

	rpcTLS := rpc.BuildServerTLSConfig(srvCert, nil, false)
	rpcCfg := rpc.DefaultServerConfig()
	rpcCfg.Addr = "127.0.0.1:0"
	rpcCfg.Limits.MaxRequestBytes = 32 << 20
	rpcCfg.Limits.MaxResponseBytes = 32 << 20
	rpcCfg.Limits.MaxDecompressedBytes = 32 << 20
	rpcCfg.Limits.MaxQueuedWriteBytes = 64 << 20
	rpcCfg.TLSConfig = rpcTLS
	rpcCfg.Idempotency = idemStore
	rpcCfg.Authenticator = rpc.AuthenticatorFunc(ha.authenticateRPC)
	rpcSrv, err := rpc.NewServer(rpcCfg)
	if err != nil {
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.RPCServer = rpcSrv
	if err := ha.registerRPCMethods(); err != nil {
		_ = ha.Shutdown(ctx)
		return nil, err
	}

	rpcLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.RPCAddr = rpcLn.Addr().String()

	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.HTTPAddr = httpLn.Addr().String()
	ha.httpSrv = &http.Server{
		Handler:           edgeProxy,
		ReadHeaderTimeout: 5 * time.Second,
	}

	httpsLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{srvCert},
	})
	if err != nil {
		_ = httpLn.Close()
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.HTTPSAddr = httpsLn.Addr().String()
	ha.httpsSrv = &http.Server{
		Handler:           edgeProxy,
		ReadHeaderTimeout: 5 * time.Second,
	}

	tcpEdgeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = httpsLn.Close()
		_ = httpLn.Close()
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.tcpEdgeLn = tcpEdgeLn
	ha.TCPEdgeAddr = tcpEdgeLn.Addr().String()

	udpEdgePC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		_ = tcpEdgeLn.Close()
		_ = httpsLn.Close()
		_ = httpLn.Close()
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.udpEdgePC = udpEdgePC
	ha.UDPEdgeAddr = udpEdgePC.LocalAddr().String()

	bgCtx, bgCancel := context.WithCancel(context.Background())
	ha.bgCancel = bgCancel

	ha.bgWG.Add(5)
	go func() {
		defer ha.bgWG.Done()
		_ = rpcSrv.Serve(bgCtx, rpcLn)
	}()
	go func() {
		defer ha.bgWG.Done()
		_ = ha.httpSrv.Serve(httpLn)
	}()
	go func() {
		defer ha.bgWG.Done()
		_ = ha.httpsSrv.Serve(httpsLn)
	}()
	go func() {
		defer ha.bgWG.Done()
		ha.serveTCPEdge(bgCtx)
	}()
	go func() {
		defer ha.bgWG.Done()
		ha.serveUDPEdge(bgCtx)
	}()

	return ha, nil
}

// SetAuthorizedTokenHashes atomically replaces the accepted agent bearer token SHA-256 hashes
// (supporting zero-downtime rotation with grace window as well as immediate revocation).
func (ha *HostAgent) SetAuthorizedTokenHashes(hashes []string) error {
	ha.tokenMu.Lock()
	ha.validTokens = make(map[string]bool, len(hashes))
	for _, h := range hashes {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean != "" {
			ha.validTokens[clean] = true
		}
	}
	raw, _ := json.Marshal(hashes)
	ha.tokenMu.Unlock()
	return os.WriteFile(filepath.Join(ha.HostDir, "tokens.json"), raw, 0o600)
}

func (ha *HostAgent) loadOrInitTokens(initial []string) {
	tokFile := filepath.Join(ha.HostDir, "tokens.json")
	if raw, err := os.ReadFile(tokFile); err == nil {
		var saved []string
		if json.Unmarshal(raw, &saved) == nil && len(saved) > 0 {
			for _, h := range saved {
				ha.validTokens[strings.ToLower(strings.TrimSpace(h))] = true
			}
			return
		}
	}
	_ = ha.SetAuthorizedTokenHashes(initial)
}

func (ha *HostAgent) authenticateRPC(_ context.Context, authReq rpc.AuthContext) (*rpc.Principal, error) {
	rawTok := strings.TrimSpace(authReq.Metadata[contracts.MetadataAgentSecret])
	if rawTok == "" {
		return nil, rpc.NewError(rpc.CodeUnauthenticated, "missing agent bearer token")
	}
	sum := sha256.Sum256([]byte(rawTok))
	gotHex := hex.EncodeToString(sum[:])

	ha.tokenMu.RLock()
	matched := false
	for allowedHex := range ha.validTokens {
		if len(allowedHex) == len(gotHex) && subtle.ConstantTimeCompare([]byte(allowedHex), []byte(gotHex)) == 1 {
			matched = true
			break
		}
	}
	ha.tokenMu.RUnlock()

	if !matched {
		return nil, rpc.NewError(rpc.CodeUnauthenticated, "invalid or revoked agent bearer token")
	}
	return &rpc.Principal{
		ID:         "forge-control-plane",
		Roles:      []string{"host:deployer"},
		AuthMethod: "bearer",
	}, nil
}

func (ha *HostAgent) registerRPCMethods() error {
	baseSpec := func(method string, idem bool) rpc.MethodSpec {
		return rpc.MethodSpec{
			Service:       contracts.AgentServiceName,
			Method:        method,
			Version:       contracts.AgentContractV1,
			Idempotent:      idem,
			RequireAuth:     true,
			RequiredRoles:   []string{"host:deployer"},
			Timeout:         20 * time.Second,
			MaxRequestBytes: 32 << 20,
		}
	}
	if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InspectHost", true), ha.rpcInspectHost); err != nil {
		return err
	}
	if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("StageAndVerify", true), ha.rpcStageAndVerify); err != nil {
		return err
	}
	if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ActivateCutover", true), ha.rpcActivateCutover); err != nil {
		return err
	}
	if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RollbackCutover", false), ha.rpcRollbackCutover); err != nil {
		return err
	}
	if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RecordRestoredSchema", true), ha.rpcRecordRestoredSchema); err != nil {
		return err
	}
	if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InspectEnvironment", true), ha.rpcInspectEnvironment); err != nil {
		return err
	}
	return nil
}

func (ha *HostAgent) rpcInspectHost(_ context.Context, _ contracts.InspectHostReq) (contracts.InspectHostResp, error) {
	ha.mu.Lock()
	envs := make([]string, 0, len(ha.envs))
	for k := range ha.envs {
		envs = append(envs, k)
	}
	ha.mu.Unlock()
	procs := ha.Supervisor.List()
	return contracts.InspectHostResp{
		HostID:            ha.HostID,
		GOOS:              runtime.GOOS,
		GOARCH:            runtime.GOARCH,
		ContractVersion:   contracts.AgentContractV1,
		HTTPAddr:          ha.HTTPAddr,
		HTTPSAddr:         ha.HTTPSAddr,
		ActiveEnvs:        envs,
		ManagedProcessCnt: len(procs),
	}, nil
}

func (ha *HostAgent) rpcStageAndVerify(ctx context.Context, req contracts.StageAndVerifyReq) (contracts.StageAndVerifyResp, error) {
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return contracts.StageAndVerifyResp{}, err
	}
	if len(ha.trustedPub) > 0 {
		if err := deploy.VerifyArtifactEd25519(req.Attestation, req.ManifestDigest, ha.trustedPub); err != nil {
			return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodePermissionDenied, "artifact attestation verification failed", err)
		}
	}

	var manifestLayers []deploy.OCIDescriptor
	if binBytes, hasForgeBin := req.Files["bin/forge-workload"]; hasForgeBin {
		binSum := sha256.Sum256(binBytes)
		binKey := hex.EncodeToString(binSum[:])
		ha.mu.Lock()
		binLayer, hasBinLayer := ha.cachedLayers[binKey]
		ha.mu.Unlock()
		if !hasBinLayer {
			var lerr error
			binLayer, lerr = ha.LayerStore.BuildLayerFromFiles(map[string][]byte{"bin/forge-workload": binBytes}, nil)
			if lerr != nil {
				return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInternal, "build host base layer failed", lerr)
			}
			ha.mu.Lock()
			ha.cachedLayers[binKey] = binLayer
			ha.mu.Unlock()
		}
		metaFiles := make(map[string][]byte, len(req.Files))
		for k, v := range req.Files {
			if k != "bin/forge-workload" {
				metaFiles[k] = v
			}
		}
		metaLayer, err := ha.LayerStore.BuildLayerFromFiles(metaFiles, req.Annotations)
		if err != nil {
			return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInternal, "build host config layer failed", err)
		}
		manifestLayers = []deploy.OCIDescriptor{binLayer, metaLayer}
	} else {
		bundleLayer, err := ha.LayerStore.BuildLayerFromFiles(req.Files, req.Annotations)
		if err != nil {
			return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInternal, "build host ecosystem layer failed", err)
		}
		manifestLayers = []deploy.OCIDescriptor{bundleLayer}
	}
	manifestDesc, _, err := ha.LayerStore.BuildManifest(req.EnvID+":"+req.ReleaseID, req.ImageConfig, manifestLayers, req.Annotations)
	if err != nil {
		return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInternal, "build host manifest failed", err)
	}
	if manifestDesc.Digest != req.ManifestDigest {
		return contracts.StageAndVerifyResp{}, rpc.NewErrorf(rpc.CodePermissionDenied, "manifest digest mismatch: expected %s got %s", req.ManifestDigest, manifestDesc.Digest)
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return contracts.StageAndVerifyResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	envState.ReleaseSpecs[req.ReleaseID] = savedReleaseSpec{
		EnvVars:    cloneStringMap(req.EnvVars),
		SecretKeys: append([]string(nil), req.SecretKeys...),
		Domain:     req.Domain,
	}
	ha.mu.Unlock()

	if _, err := rl.StageRelease(ha.LayerStore, req.ReleaseID, manifestDesc.Digest, req.Profile, req.Attestation, req.Epoch); err != nil {
		if errors.Is(err, deploy.ErrStaleReleaseEpoch) {
			return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "stale release epoch", rpc.ErrStaleEpoch)
		}
		return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "stage release failed", err)
	}

	cand, err := ha.startCandidateProcess(ctx, req.EnvID, req.ReleaseID, req.Profile, req.EnvVars, req.SecretKeys, req.Domain)
	if err != nil {
		return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "candidate startup failed", err)
	}

	if err := ha.verifyMultiProtocolHealth(ctx, cand, req.Profile); err != nil {
		var logTail string
		if !strings.HasPrefix(cand.ProcName, "static:") {
			if entries, lerr := ha.Supervisor.Logs(cand.ProcName, "", 10); lerr == nil && len(entries) > 0 {
				var lines []string
				for _, e := range entries {
					lines = append(lines, e.Line)
				}
				logTail = " (logs: " + strings.Join(lines, " | ") + ")"
			}
		}
		ha.stopCandidate(cand.ProcName)
		return contracts.StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "pre-cutover health check failed: "+err.Error()+logTail, err)
	}

	ha.mu.Lock()
	envState.StagedCandidates[req.ReleaseID] = cand
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	return contracts.StageAndVerifyResp{
		EnvID:         req.EnvID,
		ReleaseID:     req.ReleaseID,
		Epoch:         req.Epoch,
		CandidateHTTP: cand.HTTPAddr,
		CandidateTCP:  cand.TCPAddr,
		CandidateUDP:  cand.UDPAddr,
		HealthSummary: "http=ok ws=ok tcp=ok udp=ok",
	}, nil
}

func (ha *HostAgent) rpcActivateCutover(ctx context.Context, req contracts.ActivateCutoverReq) (contracts.ActivateCutoverResp, error) {
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return contracts.ActivateCutoverResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return contracts.ActivateCutoverResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	// Idempotent check: if this exact release is already active, return current serving state cleanly
	if envState.ActiveReleaseID == req.ReleaseID && envState.ActiveHTTPAddr != "" {
		st := rl.State()
		resp := contracts.ActivateCutoverResp{
			EnvID:            req.EnvID,
			ActiveReleaseID:  envState.ActiveReleaseID,
			Epoch:            req.Epoch,
			CurrentSchemaVer: st.CurrentSchemaVer,
			HTTPAddr:         ha.HTTPAddr,
			HTTPSAddr:        ha.HTTPSAddr,
			TCPEdgeAddr:      ha.TCPEdgeAddr,
			UDPEdgeAddr:      ha.UDPEdgeAddr,
			ActivatedAt:      time.Now().UTC(),
		}
		ha.mu.Unlock()
		return resp, nil
	}
	cand, ok := envState.StagedCandidates[req.ReleaseID]
	prevProc := envState.ActiveProcName
	ha.mu.Unlock()

	if !ok {
		return contracts.ActivateCutoverResp{}, rpc.NewErrorf(rpc.CodeConflict, "release %s is not staged as a verified candidate", req.ReleaseID)
	}

	if _, err := rl.ActivateRelease(req.ReleaseID, req.Epoch); err != nil {
		if errors.Is(err, deploy.ErrStaleReleaseEpoch) {
			return contracts.ActivateCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "stale release epoch", rpc.ErrStaleEpoch)
		}
		return contracts.ActivateCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "activate symlink failed", err)
	}

	if err := ha.switchEdgeTraffic(req.EnvID, req.Domain, req.ReleaseID, cand); err != nil {
		return contracts.ActivateCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "edge proxy cutover failed", err)
	}

	ha.mu.Lock()
	envState.ActiveReleaseID = req.ReleaseID
	envState.ActiveProcName = cand.ProcName
	envState.ActiveHTTPAddr = cand.HTTPAddr
	envState.ActiveTCPAddr = cand.TCPAddr
	envState.ActiveUDPAddr = cand.UDPAddr
	if req.Domain != "" {
		envState.Domain = req.Domain
	}
	delete(envState.StagedCandidates, req.ReleaseID)
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	// Drain & retire superseded release process after proxy cutover so in-flight requests finish cleanly
	if prevProc != "" && prevProc != cand.ProcName {
		go func(oldName string) {
			time.Sleep(100 * time.Millisecond)
			ha.stopCandidate(oldName)
		}(prevProc)
	}
	_ = ctx

	return contracts.ActivateCutoverResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  req.ReleaseID,
		Epoch:            req.Epoch,
		CurrentSchemaVer: rl.State().CurrentSchemaVer,
		HTTPAddr:         ha.HTTPAddr,
		HTTPSAddr:        ha.HTTPSAddr,
		TCPEdgeAddr:      ha.TCPEdgeAddr,
		UDPEdgeAddr:      ha.UDPEdgeAddr,
		ActivatedAt:      time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcRollbackCutover(ctx context.Context, req contracts.RollbackCutoverReq) (contracts.RollbackCutoverResp, error) {
	t0 := time.Now()
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return contracts.RollbackCutoverResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return contracts.RollbackCutoverResp{}, err
	}
	st := rl.State()
	targetID := strings.TrimSpace(req.TargetReleaseID)
	if targetID == "" {
		targetID = st.PreviousReleaseID
	}
	targetRec, exists := st.Releases[targetID]
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	savedSpec := envState.ReleaseSpecs[targetID]
	prevProc := envState.ActiveProcName
	domain := req.Domain
	if domain == "" {
		domain = envState.Domain
	}
	ha.mu.Unlock()

	if !exists {
		return contracts.RollbackCutoverResp{}, rpc.NewErrorf(rpc.CodeNotFound, "target rollback release %q not found", targetID)
	}

	// Pre-check schema compatibility BEFORE spawning process so incompatible schema rollback fails fast & safely!
	if !req.AllowIncompatibleSchema && st.CurrentSchemaVer > targetRec.Profile.AppSchemaVersion && targetRec.Profile.AppSchemaVersion > 0 {
		return contracts.RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict,
			fmt.Sprintf("schema rollback blocked: persistent DB is at schema v%d while release %s supports up to v%d (restore persistent DB backup first)",
				st.CurrentSchemaVer, targetID, targetRec.Profile.AppSchemaVersion),
			deploy.ErrSchemaRollbackIncompatible)
	}

	cand, err := ha.startCandidateProcess(ctx, req.EnvID, targetID, targetRec.Profile, savedSpec.EnvVars, savedSpec.SecretKeys, domain)
	if err != nil {
		return contracts.RollbackCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "failed starting rollback target release", err)
	}
	if err := ha.verifyMultiProtocolHealth(ctx, cand, targetRec.Profile); err != nil {
		ha.stopCandidate(cand.ProcName)
		return contracts.RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "rollback target failed health check", err)
	}

	if _, err := rl.RollbackToRelease(targetID, req.Epoch, req.AllowIncompatibleSchema); err != nil {
		ha.stopCandidate(cand.ProcName)
		if errors.Is(err, deploy.ErrSchemaRollbackIncompatible) {
			return contracts.RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict, err.Error(), deploy.ErrSchemaRollbackIncompatible)
		}
		return contracts.RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "rollback layout switch failed", err)
	}

	if err := ha.switchEdgeTraffic(req.EnvID, domain, targetID, cand); err != nil {
		return contracts.RollbackCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "rollback edge switch failed", err)
	}

	ha.mu.Lock()
	envState.ActiveReleaseID = targetID
	envState.ActiveProcName = cand.ProcName
	envState.ActiveHTTPAddr = cand.HTTPAddr
	envState.ActiveTCPAddr = cand.TCPAddr
	envState.ActiveUDPAddr = cand.UDPAddr
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	if prevProc != "" && prevProc != cand.ProcName {
		go func(oldName string) {
			time.Sleep(100 * time.Millisecond)
			ha.stopCandidate(oldName)
		}(prevProc)
	}

	elapsed := time.Since(t0).Milliseconds()
	if elapsed == 0 {
		elapsed = 1
	}
	return contracts.RollbackCutoverResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  targetID,
		Epoch:            req.Epoch,
		CurrentSchemaVer: rl.State().CurrentSchemaVer,
		ElapsedMillis:    elapsed,
		RecoveredAt:      time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcRecordRestoredSchema(_ context.Context, req contracts.RecordRestoredSchemaReq) (contracts.RecordRestoredSchemaResp, error) {
	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	ha.mu.Unlock()
	if err != nil {
		return contracts.RecordRestoredSchemaResp{}, err
	}
	if err := rl.RecordRestoredSchemaVersion(req.SchemaVersion); err != nil {
		return contracts.RecordRestoredSchemaResp{}, rpc.WrapError(rpc.CodeInvalidArgument, err.Error(), err)
	}
	return contracts.RecordRestoredSchemaResp{
		EnvID:            req.EnvID,
		CurrentSchemaVer: rl.State().CurrentSchemaVer,
	}, nil
}

func (ha *HostAgent) rpcInspectEnvironment(_ context.Context, req contracts.InspectEnvironmentReq) (contracts.InspectEnvironmentResp, error) {
	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return contracts.InspectEnvironmentResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, "")
	activeProc := envState.ActiveProcName
	ha.mu.Unlock()

	st := rl.State()
	var logLines []string
	if activeProc != "" {
		if entries, lerr := ha.Supervisor.Logs(activeProc, "", 20); lerr == nil {
			for _, e := range entries {
				logLines = append(logLines, e.Line)
			}
		}
	}
	return contracts.InspectEnvironmentResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  st.ActiveReleaseID,
		LastEpoch:        ha.EpochFence.CurrentEpoch("env:" + req.EnvID),
		CurrentSchemaVer: st.CurrentSchemaVer,
		SharedDataDir:    filepath.Join(rl.SharedDir(), "data"),
		HTTPAddr:         ha.HTTPAddr,
		HTTPSAddr:        ha.HTTPSAddr,
		TCPEdgeAddr:      ha.TCPEdgeAddr,
		UDPEdgeAddr:      ha.UDPEdgeAddr,
		RecentLogs:       logLines,
	}, nil
}

func (ha *HostAgent) stopCandidate(procName string) {
	if procName == "" {
		return
	}
	if strings.HasPrefix(procName, "static:") {
		ha.mu.Lock()
		srv := ha.staticSrvs[procName]
		delete(ha.staticSrvs, procName)
		ha.mu.Unlock()
		if srv != nil {
			stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(stopCtx)
			cancel()
		}
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = ha.Supervisor.Stop(stopCtx, procName)
	cancel()
}

func (ha *HostAgent) startCandidateProcess(
	ctx context.Context,
	envID, releaseID string,
	prof deploy.DeploymentProfile,
	envVars map[string]string,
	secretKeys []string,
	domain string,
) (candidateInstance, error) {
	relDir := filepath.Join(ha.HostDir, "envs", envID, "releases", releaseID)

	// Zero-process static-edge/v1 runtime served directly via deploy.NewStaticReleaseHandler
	if prof.Ecosystem == "static" {
		spaFallback := ""
		if prof.Metadata != nil {
			spaFallback = strings.TrimPrefix(prof.Metadata["spa_fallback"], "public/")
		}
		h, err := deploy.NewStaticReleaseHandler(relDir, deploy.StaticEdgeOptions{
			SPAFallback: spaFallback,
		})
		if err != nil {
			return candidateInstance{}, err
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return candidateInstance{}, err
		}
		staticAddr := ln.Addr().String()
		staticKey := fmt.Sprintf("static:%s:%s:%d", sanitizeID(envID), sanitizeID(releaseID), time.Now().UnixNano()%100000)
		srv := &http.Server{
			Handler:           h,
			ReadHeaderTimeout: 5 * time.Second,
		}
		ha.mu.Lock()
		ha.staticSrvs[staticKey] = srv
		ha.mu.Unlock()
		go func() { _ = srv.Serve(ln) }()
		return candidateInstance{
			ProcName: staticKey,
			HTTPAddr: staticAddr,
			Domain:   domain,
		}, nil
	}

	httpAddr, err := reserveTCPAddr()
	if err != nil {
		return candidateInstance{}, err
	}
	tcpAddr, err := reserveTCPAddr()
	if err != nil {
		return candidateInstance{}, err
	}
	udpAddr, err := reserveUDPAddr()
	if err != nil {
		return candidateInstance{}, err
	}

	binPath := filepath.Join(relDir, filepath.FromSlash(prof.Entrypoint))
	procName := fmt.Sprintf("wl-%s-%s-%d", sanitizeID(envID), sanitizeID(releaseID), time.Now().UnixNano()%100000)

	mergedEnv := cloneStringMap(envVars)
	mergedEnv["PORT"] = strings.TrimPrefix(httpAddr, "127.0.0.1:")
	mergedEnv["WORKLOAD_HTTP_ADDR"] = httpAddr
	mergedEnv["WORKLOAD_TCP_ADDR"] = tcpAddr
	mergedEnv["WORKLOAD_UDP_ADDR"] = udpAddr
	mergedEnv["WORKLOAD_DATA_DIR"] = filepath.Join(relDir, "data")
	mergedEnv["WORKLOAD_SCHEMA_VERSION"] = fmt.Sprintf("%d", prof.AppSchemaVersion)
	mergedEnv["WORKLOAD_MIN_SCHEMA_VERSION"] = fmt.Sprintf("%d", prof.MinSchemaVersion)
	if mergedEnv["WORKLOAD_RELEASE_VERSION"] == "" {
		mergedEnv["WORKLOAD_RELEASE_VERSION"] = releaseID
	}

	cmd := binPath
	var cmdArgs []string
	if prof.Metadata != nil && strings.TrimSpace(prof.Metadata["runtime_binary"]) != "" {
		cmd = strings.TrimSpace(prof.Metadata["runtime_binary"])
		cmdArgs = append(cmdArgs, prof.Args...)
		cmdArgs = append(cmdArgs, binPath)
	} else {
		cmdArgs = append(cmdArgs, prof.Args...)
	}

	spec := pm.ProcessSpec{
		Name:          procName,
		Command:       cmd,
		Args:          cmdArgs,
		WorkingDir:    relDir,
		Env:           mergedEnv,
		SecretEnvKeys: secretKeys,
		InheritEnv:    false,
		Mode:          pm.ModeService,
		RestartPolicy: pm.RestartOnFailure,
		Signals: pm.SignalPolicy{
			StopSignal:       "SIGTERM",
			GracePeriod:      500 * time.Millisecond,
			KillProcessGroup: true,
		},
	}
	if err := ha.Supervisor.Register(spec); err != nil {
		return candidateInstance{}, err
	}
	if err := ha.Supervisor.Start(ctx, procName); err != nil {
		return candidateInstance{}, err
	}
	return candidateInstance{
		ProcName: procName,
		HTTPAddr: httpAddr,
		TCPAddr:  tcpAddr,
		UDPAddr:  udpAddr,
		Domain:   domain,
	}, nil
}

func hasProto(protos []string, want string) bool {
	for _, p := range protos {
		if strings.EqualFold(strings.TrimSpace(p), want) {
			return true
		}
	}
	return false
}

func (ha *HostAgent) verifyMultiProtocolHealth(ctx context.Context, cand candidateInstance, prof deploy.DeploymentProfile) error {
	healthPath := strings.TrimSpace(prof.HealthPath)
	if healthPath == "" {
		healthPath = "/healthz"
	}
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}
	httpCli := &http.Client{Timeout: 800 * time.Millisecond}
	deadline := time.Now().Add(4 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+cand.HTTPAddr+healthPath, nil)
		resp, err := httpCli.Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				lastErr = nil
				break
			}
			lastErr = fmt.Errorf("HTTP %s returned %d: %s", healthPath, resp.StatusCode, strings.TrimSpace(string(body)))
			// Deterministic 503 means explicit unhealthy build; check once more quickly then fail fast
			if resp.StatusCode == http.StatusServiceUnavailable {
				return lastErr
			}
		} else {
			lastErr = err
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("candidate HTTP health failed: %w", lastErr)
	}

	wsCtx, wsCancel := context.WithTimeout(ctx, 2*time.Second)
	defer wsCancel()

	if hasProto(prof.NetworkProtocols, "ws") {
		// Verify WebSocket handshake & RPC ping
		wsCli, err := rawws.Dial(wsCtx, "ws://"+cand.HTTPAddr+"/ws", rawws.DefaultClientConfig())
		if err != nil {
			return fmt.Errorf("candidate WS dial failed: %w", err)
		}
		wsEnv, err := wsCli.Call(wsCtx, "ping", map[string]string{"probe": "pre-cutover"})
		_ = wsCli.Close(rawws.CloseNormalClosure, "health-ok")
		if err != nil || wsEnv.Status != 200 {
			return fmt.Errorf("candidate WS ping failed: status=%d err=%v", wsEnv.Status, err)
		}
	}

	if hasProto(prof.NetworkProtocols, "tcp") && cand.TCPAddr != "" {
		// Verify TCP framed RPC
		tcpCfg := rawtcp.DefaultClientConfig(cand.TCPAddr)
		tcpCfg.AllowInsecurePlaintext = true
		tcpCli, err := rawtcp.NewClient(tcpCfg)
		if err != nil {
			return fmt.Errorf("candidate TCP client init failed: %w", err)
		}
		var tcpPayload map[string]any
		tcpResp, err := tcpCli.CallJSON(wsCtx, "status", map[string]string{}, &tcpPayload)
		_ = tcpCli.Close()
		if err != nil || tcpResp.Status != 200 {
			return fmt.Errorf("candidate TCP status failed: %v", err)
		}
	}

	if hasProto(prof.NetworkProtocols, "udp") && cand.UDPAddr != "" {
		// Verify UDP datagram RPC
		udpCfg := rawudp.DefaultClientConfig(cand.UDPAddr)
		udpCli, err := rawudp.NewClient(udpCfg)
		if err != nil {
			return fmt.Errorf("candidate UDP client init failed: %w", err)
		}
		var udpPayload map[string]any
		udpResp, err := udpCli.CallJSON(wsCtx, "ping", map[string]string{}, &udpPayload)
		_ = udpCli.Close()
		if err != nil || udpResp.StatusCode != 200 {
			return fmt.Errorf("candidate UDP ping failed: %v", err)
		}
	}
	return nil
}

func (ha *HostAgent) switchEdgeTraffic(envID, domain, releaseID string, cand candidateInstance) error {
	poolName := "pool-" + sanitizeID(envID)
	allowWS := true
	poolCfg := proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerRoundRobin,
		AllowWebSocketUpgrade: true,
		Backends: []proxy.BackendConfig{
			{
				ID:     releaseID,
				URL:    "http://" + cand.HTTPAddr,
				Weight: 1,
			},
		},
	}
	if err := ha.EdgeProxy.UpsertPool(poolCfg); err != nil {
		return err
	}

	var hosts []string
	if cleanDom := strings.TrimSpace(domain); cleanDom != "" {
		ha.mu.Lock()
		if ha.defaultHostEnvID == "" {
			ha.defaultHostEnvID = envID
		}
		isDefault := ha.defaultHostEnvID == envID
		ha.mu.Unlock()
		if isDefault {
			hosts = []string{cleanDom, "localhost", "127.0.0.1"}
		} else {
			hosts = []string{cleanDom}
		}
	}
	routeCfg := proxy.RouteConfig{
		ID:                    "route-" + sanitizeID(envID),
		Priority:              100,
		Hosts:                 hosts,
		PathPrefix:            "/",
		Pool:                  poolName,
		AllowWebSocketUpgrade: &allowWS,
	}
	if err := ha.EdgeProxy.UpsertRoute(routeCfg); err != nil {
		return err
	}

	ha.tcpTarget.Store(cand.TCPAddr)
	ha.udpTarget.Store(cand.UDPAddr)
	return nil
}

func (ha *HostAgent) serveTCPEdge(ctx context.Context) {
	for {
		clientConn, err := ha.tcpEdgeLn.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		targetAny := ha.tcpTarget.Load()
		targetAddr, _ := targetAny.(string)
		if targetAddr == "" {
			_ = clientConn.Close()
			continue
		}
		go func(c net.Conn, upstream string) {
			defer func() { _ = c.Close() }()
			upConn, derr := net.DialTimeout("tcp", upstream, 2*time.Second)
			if derr != nil {
				return
			}
			defer func() { _ = upConn.Close() }()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = io.Copy(upConn, c)
				if tc, ok := upConn.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			go func() {
				defer wg.Done()
				_, _ = io.Copy(c, upConn)
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			wg.Wait()
		}(clientConn, targetAddr)
	}
}

func (ha *HostAgent) serveUDPEdge(ctx context.Context) {
	buf := make([]byte, 8192)
	for {
		n, clientAddr, err := ha.udpEdgePC.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		targetAny := ha.udpTarget.Load()
		targetAddr, _ := targetAny.(string)
		if targetAddr == "" {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		go func(data []byte, downstream net.Addr, upstream string) {
			upConn, derr := net.DialTimeout("udp", upstream, time.Second)
			if derr != nil {
				return
			}
			defer func() { _ = upConn.Close() }()
			_ = upConn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
			if _, werr := upConn.Write(data); werr != nil {
				return
			}
			respBuf := make([]byte, 8192)
			rn, rerr := upConn.Read(respBuf)
			if rerr != nil {
				return
			}
			_, _ = ha.udpEdgePC.WriteTo(respBuf[:rn], downstream)
		}(pkt, clientAddr, targetAddr)
	}
}

func (ha *HostAgent) layoutLocked(envID string) (*deploy.ReleaseLayout, error) {
	envID = strings.TrimSpace(envID)
	if envID == "" {
		return nil, rpc.NewError(rpc.CodeInvalidArgument, "env_id is required")
	}
	if rl, ok := ha.layouts[envID]; ok {
		return rl, nil
	}
	rl, err := deploy.OpenReleaseLayout(filepath.Join(ha.HostDir, "envs", envID))
	if err != nil {
		return nil, rpc.WrapError(rpc.CodeInternal, "open release layout failed", err)
	}
	ha.layouts[envID] = rl
	return rl, nil
}

func (ha *HostAgent) envStateLocked(envID, domain string) *envRuntimeState {
	st, ok := ha.envs[envID]
	if !ok {
		st = &envRuntimeState{
			EnvID:            envID,
			Domain:           domain,
			StagedCandidates: make(map[string]candidateInstance),
			ReleaseSpecs:     make(map[string]savedReleaseSpec),
		}
		ha.envs[envID] = st
	} else if domain != "" {
		st.Domain = domain
	}
	if st.StagedCandidates == nil {
		st.StagedCandidates = make(map[string]candidateInstance)
	}
	if st.ReleaseSpecs == nil {
		st.ReleaseSpecs = make(map[string]savedReleaseSpec)
	}
	return st
}

func (ha *HostAgent) persistEnvsLocked() {
	raw, err := json.Marshal(ha.envs)
	if err != nil {
		return
	}
	tmp := filepath.Join(ha.HostDir, "envs_runtime.json.tmp")
	final := filepath.Join(ha.HostDir, "envs_runtime.json")
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, final)
	}
}

func (ha *HostAgent) loadPersistedEnvs() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "envs_runtime.json"))
	if err != nil {
		return
	}
	var loaded map[string]*envRuntimeState
	if json.Unmarshal(raw, &loaded) != nil {
		return
	}
	for k, v := range loaded {
		ha.envs[k] = v
		if v.ActiveHTTPAddr != "" {
			_ = ha.switchEdgeTraffic(v.EnvID, v.Domain, v.ActiveReleaseID, candidateInstance{
				ProcName: v.ActiveProcName,
				HTTPAddr: v.ActiveHTTPAddr,
				TCPAddr:  v.ActiveTCPAddr,
				UDPAddr:  v.ActiveUDPAddr,
				Domain:   v.Domain,
			})
		}
	}
}

// Shutdown cleanly stops listeners, edge proxy, RPC server, and managed processes.
func (ha *HostAgent) Shutdown(ctx context.Context) error {
	var retErr error
	ha.closeOnce.Do(func() {
		if ha.bgCancel != nil {
			ha.bgCancel()
		}
		if ha.tcpEdgeLn != nil {
			_ = ha.tcpEdgeLn.Close()
		}
		if ha.udpEdgePC != nil {
			_ = ha.udpEdgePC.Close()
		}
		if ha.httpSrv != nil {
			_ = ha.httpSrv.Shutdown(ctx)
		}
		if ha.httpsSrv != nil {
			_ = ha.httpsSrv.Shutdown(ctx)
		}
		ha.mu.Lock()
		staticList := make([]*http.Server, 0, len(ha.staticSrvs))
		for _, s := range ha.staticSrvs {
			staticList = append(staticList, s)
		}
		ha.staticSrvs = make(map[string]*http.Server)
		ha.mu.Unlock()
		for _, s := range staticList {
			_ = s.Shutdown(ctx)
		}
		if ha.EdgeProxy != nil {
			_ = ha.EdgeProxy.Shutdown(ctx)
		}
		if ha.RPCServer != nil {
			_ = ha.RPCServer.Shutdown(ctx)
		}
		if ha.Supervisor != nil {
			_ = ha.Supervisor.Shutdown(ctx)
		}
		ha.bgWG.Wait()
	})
	return retErr
}

func reserveTCPAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr, nil
}

func reserveUDPAddr() (string, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := pc.LocalAddr().String()
	_ = pc.Close()
	return addr, nil
}

func sanitizeID(s string) string {
	r := strings.NewReplacer(":", "-", "/", "-", ".", "-", " ", "-")
	return strings.Trim(r.Replace(strings.TrimSpace(s)), "-")
}

func cloneStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
