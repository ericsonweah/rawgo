package agent

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/acme"
	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	"github.com/ericsonweah/rawgo/primitives/waf"
	"github.com/ericsonweah/rawgo/primitives/wasm"
	"github.com/ericsonweah/rawgo/primitives/workflow"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

// Options configures a Customer-Host Agent rooted at HostDir.
type Options struct {
	HostID               string
	HostDir              string
	RPCListenAddr        string // defaults to "127.0.0.1:0"
	HTTPListenAddr       string // defaults to "127.0.0.1:0"
	HTTPSListenAddr      string // defaults to "127.0.0.1:0"
	TCPListenAddr        string // defaults to "127.0.0.1:0"
	UDPListenAddr        string // defaults to "127.0.0.1:0"
	TrustedBuilderPubKey ed25519.PublicKey
	InitialTokenSHA256   []string
	DomainNames          []string
}

type candidateInstance struct {
	ProcName  string   `json:"proc_name"`
	HTTPAddr  string   `json:"http_addr"`
	TCPAddr   string   `json:"tcp_addr"`
	UDPAddr   string   `json:"udp_addr"`
	Domain    string   `json:"domain"`
	Protocols []string `json:"protocols,omitempty"`
}

type savedReleaseSpec struct {
	EnvVars     map[string]string `json:"env_vars"`
	SecretKeys  []string          `json:"secret_keys"`
	Domain      string            `json:"domain"`
	AllowRoot   bool              `json:"allow_root,omitempty"`
	RuntimeUser string            `json:"runtime_user,omitempty"`
}

type persistedSNICert struct {
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}

type envL4Forwarder struct {
	tcpLn       net.Listener
	tcpEdgeAddr string
	tcpTarget   atomic.Value // string
	udpPC       net.PacketConn
	udpEdgeAddr string
	udpTarget   atomic.Value // string
}

type envRuntimeState struct {
	EnvID             string                        `json:"env_id"`
	Domain            string                        `json:"domain"`
	DomainAliases     []string                      `json:"domain_aliases,omitempty"`
	ActiveReleaseID   string                        `json:"active_release_id"`
	ActiveProcName    string                        `json:"active_proc_name"`
	ActiveHTTPAddr    string                        `json:"active_http_addr"`
	ActiveTCPAddr     string                        `json:"active_tcp_addr"`
	ActiveUDPAddr     string                        `json:"active_udp_addr"`
	ActiveProtocols   []string                      `json:"active_protocols,omitempty"`
	CanaryReleaseID   string                        `json:"canary_release_id,omitempty"`
	CanaryWeightPct   int                           `json:"canary_weight_pct,omitempty"`
	CanaryProcName    string                        `json:"canary_proc_name,omitempty"`
	CanaryHTTPAddr    string                        `json:"canary_http_addr,omitempty"`
	CanaryTCPAddr     string                        `json:"canary_tcp_addr,omitempty"`
	CanaryUDPAddr     string                        `json:"canary_udp_addr,omitempty"`
	CanaryProtocols   []string                      `json:"canary_protocols,omitempty"`
	TCPEdgeListenAddr string                        `json:"tcp_edge_listen_addr,omitempty"`
	UDPEdgeListenAddr string                        `json:"udp_edge_listen_addr,omitempty"`
	StagedCandidates  map[string]candidateInstance  `json:"staged_candidates"`
	ReleaseSpecs      map[string]savedReleaseSpec   `json:"release_specs"`
	Workers           []domain.SupervisedWorkerSpec `json:"workers,omitempty"`
	Schedules         []domain.ScheduledTaskSpec    `json:"schedules,omitempty"`
}

// HostAgent manages customer workloads and local edge routing on a customer-controlled Unix host.
type HostAgent struct {
	HostID            string
	HostDir           string
	RPCAddr           string
	HTTPAddr          string
	HTTPSAddr         string
	TCPEdgeAddr       string
	UDPEdgeAddr       string
	ServerCertPEM     string
	TLSFingerprintSHA string
	RootCAPool        *x509.CertPool
	rpcCertMu         sync.RWMutex
	ServerCert        tls.Certificate

	LayerStore *deploy.LayerStore
	Supervisor *pm.Supervisor
	EdgeProxy  *proxy.Proxy
	EdgeShield         *proxy.EdgeShield
	EdgeCache          *proxy.EdgeMicrocache
	ShadowRegistry     *proxy.HostShadowDiffRegistry
	WAFRegistry        *waf.HostWAFRegistry
	ResilienceRegistry *resilience.HostResilienceRegistry
	ChaosRegistry      *resilience.HostChaosGameDayRegistry
	TraceRegistry      *telemetry.HostTraceRegistry
	WasmRegistry       *wasm.HostEdgeWasmRegistry
	EgressRegistry     *security.ZeroTrustEgressRegistry
	AutoscalerRegistry *pidcontrol.ReplicaAutoscalerRegistry
	PrivacyRegistry    *privacy.PrivacyPipelineRegistry
	CRDTMesh           *crdt.EdgeStateMeshCoordinator
	SandboxRegistry    *security.BehavioralSandboxRegistry
	SagaOrchestrator   *workflow.SagaOrchestrator
	OLAPLakehouse      *olap.TelemetryLakehouse
	ComponentHost      *wasm.ComponentCapabilityHost
	DrainCoord         *discovery.HostPoolCoordinator
	RPCServer      *rpc.Server
	IdemStore      *rpc.FileIdempotencyStore
	EpochFence     *rpc.FileEpochFenceStore

	inFlightEdge   atomic.Int64
	shadowMu           sync.Mutex
	shadowProcs        map[string]string
	shadowPolicies     map[string]ConfigureShadowMirrorReq
	wafPolicies        map[string]ConfigureEdgeWAFReq
	resiliencePolicies map[string]ConfigureResiliencePolicyReq
	chaosPolicies      map[string]ConfigureChaosGameDayReq
	tracePolicies      map[string]ConfigureTracePolicyReq
	wasmPolicies       map[string]DeployEdgeWasmPluginReq
	egressPolicies     map[string]ConfigureEgressFirewallReq
	autoscalerPolicies map[string]ConfigureHostAutoscalerReq
	privacyPolicies    map[string]ConfigureHostPrivacyPipelineReq
	sandboxPolicies    map[string]ConfigureHostSandboxProfileReq
	thresholdShares    map[string]mpc.CustodianPrivateShare
	enclaveTamperSim   atomic.Bool
	flagMu         sync.RWMutex
	flagEngines   map[string]*feature.Engine
	flagDomainEnv map[string]string
	flagBundles   map[string]SyncFeatureFlagBundleReq

	trustedPubMu sync.RWMutex
	trustedPub   ed25519.PublicKey
	trustedPubs  []ed25519.PublicKey

	tokenMu     sync.RWMutex
	validTokens map[string]bool

	sniMu          sync.RWMutex
	sniCerts       map[string]*tls.Certificate
	sniCertPEMs    map[string]persistedSNICert
	acmeChallenges *acme.ChallengeRegistry

	mu               sync.Mutex
	envs             map[string]*envRuntimeState
	layouts          map[string]*deploy.ReleaseLayout
	l4Forwarders     map[string]*envL4Forwarder
	customL4         map[string]*customL4Listener
	shieldPolicies   map[string]ConfigureEdgeShieldReq
	cachePolicies    map[string]ConfigureEdgeCacheReq
	backingServices  map[string]*managedBackingRuntime
	defaultHostEnvID string
	defaultTCPEnvID  string
	defaultUDPEnvID  string

	tcpTarget atomic.Value // string
	udpTarget atomic.Value // string

	httpSrv   *http.Server
	httpsSrv  *http.Server
	tcpEdgeLn net.Listener
	udpEdgePC net.PacketConn
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	closeOnce sync.Once
	startedAt time.Time
	procSeq   atomic.Uint64
}

// Start opens or recovers durable host state and starts the TLS 1.3 RPC control listener
// alongside HTTP, HTTPS/SNI, WebSocket, TCP, and UDP customer edge listeners.
func Start(ctx context.Context, opts Options) (*HostAgent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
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
	proxyCfg.DestinationPolicy.AllowPrivateNetworks = true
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

	srvCert, caPool, certPEM, fpHex, err := loadOrCreateAgentCert(hostDir, hostID, opts.DomainNames)
	if err != nil {
		_ = edgeProxy.Shutdown(ctx)
		_ = sup.Shutdown(ctx)
		return nil, err
	}

	ha := &HostAgent{
		HostID:            hostID,
		HostDir:           hostDir,
		ServerCertPEM:     certPEM,
		TLSFingerprintSHA: fpHex,
		RootCAPool:        caPool,
		ServerCert:        srvCert,
		LayerStore:        ls,
		Supervisor:        sup,
		EdgeProxy:         edgeProxy,
		EdgeShield:         proxy.NewEdgeShield(),
		EdgeCache:          proxy.NewEdgeMicrocache(),
		ShadowRegistry:     proxy.NewHostShadowDiffRegistry(),
		WAFRegistry:        waf.NewHostWAFRegistry(),
		ResilienceRegistry: resilience.NewHostResilienceRegistry(),
		ChaosRegistry:      resilience.NewHostChaosGameDayRegistry(),
		TraceRegistry:      telemetry.NewHostTraceRegistry(),
		WasmRegistry:       wasm.NewHostEdgeWasmRegistry(),
		EgressRegistry:     security.NewZeroTrustEgressRegistry(),
		AutoscalerRegistry: pidcontrol.NewReplicaAutoscalerRegistry(),
		PrivacyRegistry:    privacy.NewPrivacyPipelineRegistry([]byte("rawxforge-host-privacy:" + hostID + ":" + fpHex)),
		CRDTMesh:           crdt.NewEdgeStateMeshCoordinator(),
		SandboxRegistry:    security.NewBehavioralSandboxRegistry([]byte("rawxforge-host-sandbox:" + hostID + ":" + fpHex)),
		OLAPLakehouse:      olap.NewTelemetryLakehouse(),
		ComponentHost:      wasm.NewComponentCapabilityHost(),
		DrainCoord:         discovery.NewHostPoolCoordinator(discovery.PoolCircuitConfig{FailureThreshold: 3, OpenCooldown: 30 * time.Second}),
		IdemStore:          idemStore,
		EpochFence:         fenceStore,
		trustedPub:         opts.TrustedBuilderPubKey,
		validTokens:        make(map[string]bool),
		shadowProcs:        make(map[string]string),
		shadowPolicies:     make(map[string]ConfigureShadowMirrorReq),
		wafPolicies:        make(map[string]ConfigureEdgeWAFReq),
		resiliencePolicies: make(map[string]ConfigureResiliencePolicyReq),
		chaosPolicies:      make(map[string]ConfigureChaosGameDayReq),
		tracePolicies:      make(map[string]ConfigureTracePolicyReq),
		wasmPolicies:       make(map[string]DeployEdgeWasmPluginReq),
		egressPolicies:     make(map[string]ConfigureEgressFirewallReq),
		autoscalerPolicies: make(map[string]ConfigureHostAutoscalerReq),
		privacyPolicies:    make(map[string]ConfigureHostPrivacyPipelineReq),
		sandboxPolicies:    make(map[string]ConfigureHostSandboxProfileReq),
		thresholdShares:    make(map[string]mpc.CustodianPrivateShare),
		sniCerts:          make(map[string]*tls.Certificate),
		sniCertPEMs:       make(map[string]persistedSNICert),
		acmeChallenges:    acme.NewChallengeRegistry(),
		envs:              make(map[string]*envRuntimeState),
		layouts:           make(map[string]*deploy.ReleaseLayout),
		l4Forwarders:      make(map[string]*envL4Forwarder),
		customL4:          make(map[string]*customL4Listener),
		shieldPolicies:    make(map[string]ConfigureEdgeShieldReq),
		cachePolicies:     make(map[string]ConfigureEdgeCacheReq),
		backingServices:   make(map[string]*managedBackingRuntime),
		startedAt:         time.Now().UTC(),
	}
	ha.loadPersistedTrustedBuilderKeys(opts.TrustedBuilderPubKey)
	ha.loadOrInitTokens(opts.InitialTokenSHA256)
	ha.loadPersistedSNICerts()
	ha.loadPersistedEdgeShields()
	ha.loadPersistedEdgeCaches()
	ha.loadPersistedFeatureFlags()
	ha.loadPersistedHostDrain()
	ha.loadPersistedShadowMirrors()
	ha.loadPersistedEdgeWAFs()
	ha.loadPersistedResiliencePolicies()
	ha.loadPersistedTracePolicies()
	ha.loadPersistedWasmPlugins()
	ha.loadPersistedChaosGameDays()
	ha.loadPersistedEgressPolicies()
	ha.loadPersistedAutoscalers()
	ha.loadPersistedPrivacyPipelines()
	ha.loadPersistedSandboxProfiles()
	ha.initHostSagaAndThresholdCustody()
	ha.recoverPersistedBackingServices()

	rpcTLS := rpc.BuildServerTLSConfig(srvCert, nil, false)
	rpcTLS.Certificates = nil
	rpcTLS.GetCertificate = ha.getActiveRPCCertificate
	rpcCfg := rpc.DefaultServerConfig()
	rpcCfg.Addr = defaultAddr(opts.RPCListenAddr)
	rpcCfg.Limits.MaxRequestBytes = 64 << 20
	rpcCfg.Limits.MaxResponseBytes = 64 << 20
	rpcCfg.Limits.MaxDecompressedBytes = 64 << 20
	rpcCfg.Limits.MaxQueuedWriteBytes = 128 << 20
	rpcCfg.Limits.MaxHandlerTimeout = 90 * time.Second
	rpcCfg.Limits.FrameReadTimeout = 45 * time.Second
	rpcCfg.Limits.WriteTimeout = 45 * time.Second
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

	rpcLn, err := net.Listen("tcp", defaultAddr(opts.RPCListenAddr))
	if err != nil {
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.RPCAddr = rpcLn.Addr().String()

	httpLn, err := net.Listen("tcp", defaultAddr(opts.HTTPListenAddr))
	if err != nil {
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.HTTPAddr = httpLn.Addr().String()
	shieldedEdge := ha.wrapHostEdgeDrainAndFlags(ha.TraceRegistry.Middleware(ha.EdgeShield.Wrap(ha.WAFRegistry.Middleware(ha.WasmRegistry.Middleware(ha.ChaosRegistry.Middleware(ha.ResilienceRegistry.Middleware(ha.EdgeCache.Wrap(ha.ShadowRegistry.Wrap(edgeProxy)))))))))
	ha.httpSrv = &http.Server{
		Handler:           ha.acmeChallenges.HTTP01Handler(shieldedEdge),
		ReadHeaderTimeout: 5 * time.Second,
	}

	httpsLn, err := tls.Listen("tcp", defaultAddr(opts.HTTPSListenAddr), &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1", acme.ALPNProtocol},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if hello != nil {
				sni := strings.ToLower(strings.TrimSpace(hello.ServerName))
				if slices.Contains(hello.SupportedProtos, acme.ALPNProtocol) {
					if sni != "" {
						if alpnCert, ok := ha.acmeChallenges.LookupTLSALPN01(sni); ok {
							return alpnCert, nil
						}
					}
					if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProtocol {
						return nil, acme.ErrChallengeNotFound
					}
				}
				if sni != "" {
					ha.sniMu.RLock()
					c, ok := ha.sniCerts[sni]
					ha.sniMu.RUnlock()
					if ok && c != nil {
						return c, nil
					}
				}
			}
			return ha.getActiveRPCCertificate(hello)
		},
	})
	if err != nil {
		_ = httpLn.Close()
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.HTTPSAddr = httpsLn.Addr().String()
	ha.httpsSrv = &http.Server{
		Handler:           shieldedEdge,
		ReadHeaderTimeout: 5 * time.Second,
	}

	tcpEdgeLn, err := net.Listen("tcp", defaultAddr(opts.TCPListenAddr))
	if err != nil {
		_ = httpsLn.Close()
		_ = httpLn.Close()
		_ = rpcLn.Close()
		_ = ha.Shutdown(ctx)
		return nil, err
	}
	ha.tcpEdgeLn = tcpEdgeLn
	ha.TCPEdgeAddr = tcpEdgeLn.Addr().String()

	udpEdgePC, err := net.ListenPacket("udp", defaultAddr(opts.UDPListenAddr))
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
	ha.bgCtx = bgCtx
	ha.bgCancel = bgCancel
	ha.loadPersistedEnvs(bgCtx)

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
		serveTCPForwarder(bgCtx, ha.tcpEdgeLn, &ha.tcpTarget)
	}()
	go func() {
		defer ha.bgWG.Done()
		serveUDPForwarder(bgCtx, ha.udpEdgePC, &ha.udpTarget)
	}()

	return ha, nil
}

func loadOrCreateAgentCert(hostDir, hostID string, domains []string) (tls.Certificate, *x509.CertPool, string, string, error) {
	certFile := filepath.Join(hostDir, "agent_cert.pem")
	keyFile := filepath.Join(hostDir, "agent_key.pem")
	if certBytes, err1 := os.ReadFile(certFile); err1 == nil {
		if keyBytes, err2 := os.ReadFile(keyFile); err2 == nil {
			if pair, err3 := tls.X509KeyPair(certBytes, keyBytes); err3 == nil && len(pair.Certificate) > 0 {
				if leaf, err4 := x509.ParseCertificate(pair.Certificate[0]); err4 == nil && time.Now().Add(time.Hour).Before(leaf.NotAfter) {
					pair.Leaf = leaf
					pool := x509.NewCertPool()
					pool.AddCert(leaf)
					sum := sha256.Sum256(leaf.Raw)
					return pair, pool, string(certBytes), hex.EncodeToString(sum[:]), nil
				}
			}
		}
	}
	dnsNames := append([]string{"localhost", hostID + ".forge.local"}, domains...)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, nil, "", "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: hostID + ".forge.local"},
		NotBefore:             time.Now().Add(-5 * time.Minute),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              dnsNames,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, nil, "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, nil, "", "", err
	}
	certPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	_ = os.WriteFile(certFile, certPEMBytes, 0o600)
	_ = os.WriteFile(keyFile, keyPEMBytes, 0o600)
	srvCert, err := tls.X509KeyPair(certPEMBytes, keyPEMBytes)
	if err != nil {
		return tls.Certificate{}, nil, "", "", err
	}
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(certPEMBytes)
	sum := sha256.Sum256(derBytes)
	fpHex := hex.EncodeToString(sum[:])
	return srvCert, caPool, string(certPEMBytes), fpHex, nil
}

func defaultAddr(addr string) string {
	if strings.TrimSpace(addr) == "" {
		return "127.0.0.1:0"
	}
	return strings.TrimSpace(addr)
}

// SetAuthorizedTokenHashes atomically updates accepted SHA-256 token hashes (supporting rotation grace windows and revocation).
func (ha *HostAgent) SetAuthorizedTokenHashes(hashes []string) error {
	ha.tokenMu.Lock()
	ha.validTokens = make(map[string]bool, len(hashes))
	cleanHashes := make([]string, 0, len(hashes))
	for _, h := range hashes {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean != "" && !ha.validTokens[clean] {
			ha.validTokens[clean] = true
			cleanHashes = append(cleanHashes, clean)
		}
	}
	raw, _ := json.Marshal(cleanHashes)
	ha.tokenMu.Unlock()
	return os.WriteFile(filepath.Join(ha.HostDir, "tokens.json"), raw, 0o600)
}

func (ha *HostAgent) loadOrInitTokens(initial []string) {
	if _, err := os.Stat(filepath.Join(ha.HostDir, "detached_at.json")); err == nil {
		return
	}
	tokFile := filepath.Join(ha.HostDir, "tokens.json")
	if raw, err := os.ReadFile(tokFile); err == nil {
		var saved []string
		if json.Unmarshal(raw, &saved) == nil {
			if len(saved) > 0 {
				for _, h := range saved {
					clean := strings.ToLower(strings.TrimSpace(h))
					if clean != "" {
						ha.validTokens[clean] = true
					}
				}
				return
			}
			// Honor an explicitly emptied tokens.json ("[]") so revoked tokens never resurrect on restart.
			if strings.TrimSpace(string(raw)) == "[]" {
				return
			}
		}
	}
	if len(initial) > 0 {
		_ = ha.SetAuthorizedTokenHashes(initial)
	}
}

func (ha *HostAgent) authenticateRPC(_ context.Context, authReq rpc.AuthContext) (*rpc.Principal, error) {
	rawTok := strings.TrimSpace(authReq.Metadata[MetadataAgentToken])
	if rawTok == "" {
		return nil, rpc.NewError(rpc.CodeUnauthenticated, "missing x-rawx-agent-token")
	}
	if scope := strings.TrimSpace(authReq.Metadata[MetadataHostScope]); scope != "" && scope != ha.HostID {
		return nil, rpc.NewErrorf(rpc.CodePermissionDenied, "credential scoped to host %q rejected by host %q", scope, ha.HostID)
	}
	if reqVer := strings.TrimSpace(authReq.Metadata[MetadataContractVer]); reqVer != "" && !slices.Contains(SupportedContractVersions(), reqVer) {
		return nil, rpc.NewErrorf(rpc.CodeUnsupportedVersion, "incompatible agent contract version %q (supported: %v)", reqVer, SupportedContractVersions())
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
		ID:         "rawxforge-control-plane",
		Roles:      []string{"host:deployer"},
		AuthMethod: "bearer",
	}, nil
}

func (ha *HostAgent) registerRPCMethods() error {
	for _, ver := range SupportedContractVersions() {
		baseSpec := func(method string, idem bool, timeout time.Duration) rpc.MethodSpec {
			return rpc.MethodSpec{
				Service:         AgentServiceName,
				Method:          method,
				Version:         ver,
				Idempotent:      idem,
				RequireAuth:     true,
				RequiredRoles:   []string{"host:deployer"},
				Timeout:         timeout,
				MaxRequestBytes: 64 << 20,
			}
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("NegotiateCapabilities", true, 10*time.Second), ha.rpcNegotiateCapabilities); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InspectHost", true, 10*time.Second), ha.rpcInspectHost); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("StageAndVerify", true, 120*time.Second), ha.rpcStageAndVerify); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ActivateCutover", true, 20*time.Second), ha.rpcActivateCutover); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RollbackCutover", false, 30*time.Second), ha.rpcRollbackCutover); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InspectEnvironment", true, 10*time.Second), ha.rpcInspectEnvironment); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CreateBackup", false, 30*time.Second), ha.rpcCreateBackup); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RestoreBackup", false, 30*time.Second), ha.rpcRestoreBackup); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("UpdateTLSConfig", true, 10*time.Second), ha.rpcUpdateTLSConfig); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SyncWorkersAndSchedules", true, 20*time.Second), ha.rpcSyncWorkers); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ExportEnvironmentData", true, 30*time.Second), ha.rpcExportEnvironment); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("UpdateAuthorizedTokens", true, 10*time.Second), ha.rpcUpdateAuthorizedTokens); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("DetachHost", true, 15*time.Second), ha.rpcDetachHost); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RunScheduledTask", false, 60*time.Second), ha.rpcRunScheduledTask); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("TeardownEnvironment", true, 20*time.Second), ha.rpcTeardownEnvironment); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RestartEnvironment", false, 30*time.Second), ha.rpcRestartEnvironment); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SetCanaryTraffic", true, 20*time.Second), ha.rpcSetCanaryTraffic); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("PromoteCanary", true, 20*time.Second), ha.rpcPromoteCanary); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("AbortCanary", true, 20*time.Second), ha.rpcAbortCanary); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ProvisionBackingService", true, 30*time.Second), ha.rpcProvisionBackingService); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SnapshotBackingService", false, 45*time.Second), ha.rpcSnapshotBackingService); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RotateBackingCredentials", false, 30*time.Second), ha.rpcRotateBackingCredentials); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RestoreBackingServiceSnapshot", false, 45*time.Second), ha.rpcRestoreBackingServiceSnapshot); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("TeardownBackingService", true, 20*time.Second), ha.rpcTeardownBackingService); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("PresentACMEChallenge", true, 15*time.Second), ha.rpcPresentACMEChallenge); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ClearACMEChallenge", true, 15*time.Second), ha.rpcClearACMEChallenge); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureEdgeShield", true, 15*time.Second), ha.rpcConfigureEdgeShield); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("UpsertL4Route", true, 15*time.Second), ha.rpcUpsertL4Route); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RemoveL4Route", true, 15*time.Second), ha.rpcRemoveL4Route); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("RunReleaseTask", false, 65*time.Second), ha.rpcRunReleaseTask); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureEdgeCache", true, 15*time.Second), ha.rpcConfigureEdgeCache); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("PurgeEdgeCache", true, 15*time.Second), ha.rpcPurgeEdgeCache); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetEdgeCacheMetrics", false, 10*time.Second), ha.rpcGetEdgeCacheMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SyncFeatureFlagBundle", true, 15*time.Second), ha.rpcSyncFeatureFlagBundle); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SetHostDrainState", false, 20*time.Second), ha.rpcSetHostDrainState); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureShadowMirror", true, 30*time.Second), ha.rpcConfigureShadowMirror); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetShadowMirrorMetrics", false, 10*time.Second), ha.rpcGetShadowMirrorMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ProvisionWorkloadMeshCert", true, 20*time.Second), ha.rpcProvisionWorkloadMeshCert); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureEdgeWAF", true, 15*time.Second), ha.rpcConfigureEdgeWAF); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetEdgeWAFMetrics", false, 10*time.Second), ha.rpcGetEdgeWAFMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureResiliencePolicy", true, 15*time.Second), ha.rpcConfigureResiliencePolicy); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetResilienceMetrics", false, 10*time.Second), ha.rpcGetResilienceMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureTracePolicy", true, 15*time.Second), ha.rpcConfigureTracePolicy); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetTraceMetrics", false, 10*time.Second), ha.rpcGetTraceMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("DeployEdgeWasmPlugin", true, 15*time.Second), ha.rpcDeployEdgeWasmPlugin); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetEdgeWasmMetrics", false, 10*time.Second), ha.rpcGetEdgeWasmMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHybridPQCRelease", true, 20*time.Second), ha.rpcVerifyHybridPQCRelease); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InspectEnvDesiredState", false, 10*time.Second), ha.rpcInspectEnvDesiredState); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureChaosGameDay", true, 15*time.Second), ha.rpcConfigureChaosGameDay); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetChaosGameDayMetrics", false, 10*time.Second), ha.rpcGetChaosGameDayMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureEgressFirewall", true, 15*time.Second), ha.rpcConfigureEgressFirewall); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyEgressDestination", false, 10*time.Second), ha.rpcVerifyEgressDestination); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetEgressFirewallMetrics", false, 10*time.Second), ha.rpcGetEgressFirewallMetrics); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CaptureHostRuntimeProfile", false, 15*time.Second), ha.rpcCaptureHostRuntimeProfile); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("AttestHostEnclave", false, 15*time.Second), ha.rpcAttestHostEnclave); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("UnsealHostPCRBundle", true, 15*time.Second), ha.rpcUnsealHostPCRBundle); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureHostAutoscaler", true, 15*time.Second), ha.rpcConfigureHostAutoscaler); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("EvaluateHostAutoscaler", true, 15*time.Second), ha.rpcEvaluateHostAutoscaler); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureHostPrivacyPipeline", true, 15*time.Second), ha.rpcConfigureHostPrivacyPipeline); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ScrubHostTelemetryPayload", true, 15*time.Second), ha.rpcScrubHostTelemetryPayload); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("MutateHostCRDTState", true, 15*time.Second), ha.rpcMutateHostCRDTState); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SyncHostCRDTDelta", true, 15*time.Second), ha.rpcSyncHostCRDTDelta); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureHostSandboxProfile", true, 15*time.Second), ha.rpcConfigureHostSandboxProfile); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("AuditHostSandboxEvent", true, 15*time.Second), ha.rpcAuditHostSandboxEvent); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("StoreHostThresholdShare", true, 15*time.Second), ha.rpcStoreHostThresholdShare); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("EvaluateHostThresholdShare", true, 15*time.Second), ha.rpcEvaluateHostThresholdShare); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ExecuteHostWorkflowSaga", true, 30*time.Second), ha.rpcExecuteHostWorkflowSaga); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ReplayHostWorkflowSaga", true, 15*time.Second), ha.rpcReplayHostWorkflowSaga); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("IngestHostOLAPLakehouse", true, 15*time.Second), ha.rpcIngestHostOLAPLakehouse); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("QueryHostOLAPLakehouse", false, 15*time.Second), ha.rpcQueryHostOLAPLakehouse); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SealHostFHEUsageEnvelope", true, 15*time.Second), ha.rpcSealHostFHEUsageEnvelope); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("DeployHostWasmComponent", true, 15*time.Second), ha.rpcDeployHostWasmComponent); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InvokeHostWasmComponent", true, 15*time.Second), ha.rpcInvokeHostWasmComponent); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("StoreHostErasureShard", true, 15*time.Second), ha.rpcStoreHostErasureShard); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ScrubHostErasureShard", true, 15*time.Second), ha.rpcScrubHostErasureShard); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("MeasureHostSpotCapacity", false, 10*time.Second), ha.rpcMeasureHostSpotCapacity); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SignHostWitnessCheckpoint", false, 10*time.Second), ha.rpcSignHostWitnessCheckpoint); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostArtifactReproducibility", false, 20*time.Second), ha.rpcVerifyHostArtifactReproducibility); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostRunbookPetriNet", false, 15*time.Second), ha.rpcVerifyHostRunbookPetriNet); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("MeasureHostLatencyHistogram", false, 10*time.Second), ha.rpcMeasureHostLatencyHistogram); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("InspectHostDDoSSketchWindow", false, 15*time.Second), ha.rpcInspectHostDDoSSketchWindow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostGarbledSLACircuit", false, 15*time.Second), ha.rpcVerifyHostGarbledSLACircuit); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostTimedLeaseAutomaton", false, 15*time.Second), ha.rpcVerifyHostTimedLeaseAutomaton); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostCutoverSessionFidelity", false, 15*time.Second), ha.rpcVerifyHostCutoverSessionFidelity); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostDDLHybridSafety", false, 15*time.Second), ha.rpcVerifyHostDDLHybridSafety); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostSepLogicFrame", false, 15*time.Second), ha.rpcVerifyHostSepLogicFrame); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("EvaluateHostCBFSafetyFilter", false, 15*time.Second), ha.rpcEvaluateHostCBFSafetyFilter); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostRelyGuarantee", false, 15*time.Second), ha.rpcVerifyHostRelyGuarantee); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("OptimizeHostRHMPC", false, 15*time.Second), ha.rpcOptimizeHostRHMPC); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CompileHostChoreography", false, 15*time.Second), ha.rpcCompileHostChoreography); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostHInfinity", false, 15*time.Second), ha.rpcSynthesizeHostHInfinity); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostHJIReachability", false, 15*time.Second), ha.rpcVerifyHostHJIReachability); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostByzantineQuorum", false, 15*time.Second), ha.rpcVerifyHostByzantineQuorum); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostRamadgeSupervisor", false, 15*time.Second), ha.rpcSynthesizeHostRamadgeSupervisor); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostPRISMMDP", false, 15*time.Second), ha.rpcVerifyHostPRISMMDP); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("AnalyzeHostHawkesCascade", false, 15*time.Second), ha.rpcAnalyzeHostHawkesCascade); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SolveHostMeanFieldEquilibrium", false, 15*time.Second), ha.rpcSolveHostMeanFieldEquilibrium); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSNCDelayBound", false, 15*time.Second), ha.rpcCertifyHostSNCDelayBound); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostZonotopeReachability", false, 15*time.Second), ha.rpcVerifyHostZonotopeReachability); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("PlanHostPOMDPCanary", false, 15*time.Second), ha.rpcPlanHostPOMDPCanary); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("AnalyzeHostTropicalEventGraph", false, 15*time.Second), ha.rpcAnalyzeHostTropicalEventGraph); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SolveHostCMDPController", false, 15*time.Second), ha.rpcSolveHostCMDPController); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("EvaluateHostDriftPenalty", false, 15*time.Second), ha.rpcEvaluateHostDriftPenalty); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostParityGame", false, 15*time.Second), ha.rpcSynthesizeHostParityGame); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostMeanPayoff", false, 15*time.Second), ha.rpcSynthesizeHostMeanPayoff); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("VerifyHostIntervalODE", false, 15*time.Second), ha.rpcVerifyHostIntervalODE); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("OptimizeHostDantzigWolfe", false, 15*time.Second), ha.rpcOptimizeHostDantzigWolfe); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CoordinateHostAumannCEP", false, 15*time.Second), ha.rpcCoordinateHostAumannCEP); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SolveHostBranchBound", false, 15*time.Second), ha.rpcSolveHostBranchBound); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostPontryagin", false, 15*time.Second), ha.rpcSynthesizeHostPontryagin); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ScheduleHostGittinsIndex", false, 15*time.Second), ha.rpcScheduleHostGittinsIndex); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("DecomposeHostBirkhoffSwitch", false, 15*time.Second), ha.rpcDecomposeHostBirkhoffSwitch); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SolveHostHungarianAssignment", false, 15*time.Second), ha.rpcSolveHostHungarianAssignment); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("OptimizeHostLagrangianDual", false, 15*time.Second), ha.rpcOptimizeHostLagrangianDual); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SolveHostADMMConvex", false, 15*time.Second), ha.rpcSolveHostADMMConvex); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostEdmondsKarpMaxFlow", false, 15*time.Second), ha.rpcCertifyHostEdmondsKarpMaxFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("DetectHostBellmanFordCycle", false, 15*time.Second), ha.rpcDetectHostBellmanFordCycle); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CondenseHostTarjanSCC", false, 15*time.Second), ha.rpcCondenseHostTarjanSCC); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ComputeHostFloydWarshallClosure", false, 15*time.Second), ha.rpcComputeHostFloydWarshallClosure); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostBoruvkaForest", false, 15*time.Second), ha.rpcSynthesizeHostBoruvkaForest); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("PlanHostAStarFailover", false, 15*time.Second), ha.rpcPlanHostAStarFailover); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKruskalMatroid", false, 15*time.Second), ha.rpcCertifyHostKruskalMatroid); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostDijkstraShortestTree", false, 15*time.Second), ha.rpcCertifyHostDijkstraShortestTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SynthesizeHostPrimBroadcastTree", false, 15*time.Second), ha.rpcSynthesizeHostPrimBroadcastTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSimplexPlacement", false, 15*time.Second), ha.rpcCertifyHostSimplexPlacement); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("AuditHostPageRankCentrality", false, 15*time.Second), ha.rpcAuditHostPageRankCentrality); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCholeskyInertia", false, 15*time.Second), ha.rpcCertifyHostCholeskyInertia); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostFordFulkersonScalingFlow", false, 15*time.Second), ha.rpcCertifyHostFordFulkersonScalingFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostEdmondsBlossomMatching", false, 15*time.Second), ha.rpcCertifyHostEdmondsBlossomMatching); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostJohnsonsAPSP", false, 15*time.Second), ha.rpcCertifyHostJohnsonsAPSP); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKuhnMunkresAssignment", false, 15*time.Second), ha.rpcCertifyHostKuhnMunkresAssignment); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGrahamScanHull", false, 15*time.Second), ha.rpcCertifyHostGrahamScanHull); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTarjanBridgeResilience", false, 15*time.Second), ha.rpcCertifyHostTarjanBridgeResilience); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGlobalMinCut", false, 15*time.Second), ha.rpcCertifyHostGlobalMinCut); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKosarajuSCC", false, 15*time.Second), ha.rpcCertifyHostKosarajuSCC); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostJarvisMarchHull", false, 15*time.Second), ha.rpcCertifyHostJarvisMarchHull); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostEdmondsBranching", false, 15*time.Second), ha.rpcCertifyHostEdmondsBranching); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostMonotoneChainEnvelope", false, 15*time.Second), ha.rpcCertifyHostMonotoneChainEnvelope); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGabowSCC", false, 15*time.Second), ha.rpcCertifyHostGabowSCC); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostChanHull", false, 15*time.Second), ha.rpcCertifyHostChanHull); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTarjanLCA", false, 15*time.Second), ha.rpcCertifyHostTarjanLCA); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKirkpatrickSeidel", false, 15*time.Second), ha.rpcCertifyHostKirkpatrickSeidel); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBiconnected", false, 15*time.Second), ha.rpcCertifyHostBiconnected); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostQuickhull", false, 15*time.Second), ha.rpcCertifyHostQuickhull); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostEulerian", false, 15*time.Second), ha.rpcCertifyHostEulerian); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSPFA", false, 15*time.Second), ha.rpcCertifyHostSPFA); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostFloydCycle", false, 15*time.Second), ha.rpcCertifyHostFloydCycle); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostDialShortest", false, 15*time.Second), ha.rpcCertifyHostDialShortest); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostAhoCorasick", false, 15*time.Second), ha.rpcCertifyHostAhoCorasick); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSplayTree", false, 15*time.Second), ha.rpcCertifyHostSplayTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKMP", false, 15*time.Second), ha.rpcCertifyHostKMP); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTreap", false, 15*time.Second), ha.rpcCertifyHostTreap); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostRabinKarp", false, 15*time.Second), ha.rpcCertifyHostRabinKarp); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSkipList", false, 15*time.Second), ha.rpcCertifyHostSkipList); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostHorspool", false, 15*time.Second), ha.rpcCertifyHostHorspool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostAVLTree", false, 15*time.Second), ha.rpcCertifyHostAVLTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSundaySearch", false, 15*time.Second), ha.rpcCertifyHostSundaySearch); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostRedBlack", false, 15*time.Second), ha.rpcCertifyHostRedBlack); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostShiftOr", false, 15*time.Second), ha.rpcCertifyHostShiftOr); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostPatriciaTrie", false, 15*time.Second), ha.rpcCertifyHostPatriciaTrie); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBNDM", false, 15*time.Second), ha.rpcCertifyHostBNDM); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostAATree", false, 15*time.Second), ha.rpcCertifyHostAATree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGalilSeiferas", false, 15*time.Second), ha.rpcCertifyHostGalilSeiferas); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostScapegoatTree", false, 15*time.Second), ha.rpcCertifyHostScapegoatTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostApostolico", false, 15*time.Second), ha.rpcCertifyHostApostolico); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostWBTree", false, 15*time.Second), ha.rpcCertifyHostWBTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostColussi", false, 15*time.Second), ha.rpcCertifyHostColussi); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostLinkCutTree", false, 15*time.Second), ha.rpcCertifyHostLinkCutTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCrochemorePerrin", false, 15*time.Second), ha.rpcCertifyHostCrochemorePerrin); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostEulerTourTree", false, 15*time.Second), ha.rpcCertifyHostEulerTourTree); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSimonStrings", false, 15*time.Second), ha.rpcCertifyHostSimonStrings); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostHeavyEdgePath", false, 15*time.Second), ha.rpcCertifyHostHeavyEdgePath); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGalilGiancarlo", false, 15*time.Second), ha.rpcCertifyHostGalilGiancarlo); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTarjanVishkin", false, 15*time.Second), ha.rpcCertifyHostTarjanVishkin); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTurboBM", false, 15*time.Second), ha.rpcCertifyHostTurboBM); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostNagamochi", false, 15*time.Second), ha.rpcCertifyHostNagamochi); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostRaita", false, 15*time.Second), ha.rpcCertifyHostRaita); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostHaoOrlin", false, 15*time.Second), ha.rpcCertifyHostHaoOrlin); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSmithSearch", false, 15*time.Second), ha.rpcCertifyHostSmithSearch); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKargerStein", false, 15*time.Second), ha.rpcCertifyHostKargerStein); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBerryRavindran", false, 15*time.Second), ha.rpcCertifyHostBerryRavindran); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGusfield", false, 15*time.Second), ha.rpcCertifyHostGusfield); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostZhuTakaoka", false, 15*time.Second), ha.rpcCertifyHostZhuTakaoka); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGoldbergTarjan", false, 15*time.Second), ha.rpcCertifyHostGoldbergTarjan); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostFJS", false, 15*time.Second), ha.rpcCertifyHostFJS); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostNagamochiIbaraki", false, 15*time.Second), ha.rpcCertifyHostNagamochiIbaraki); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostReverseColussi", false, 15*time.Second), ha.rpcCertifyHostReverseColussi); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostMatula", false, 15*time.Second), ha.rpcCertifyHostMatula); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTunedBM", false, 15*time.Second), ha.rpcCertifyHostTunedBM); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGabowMinCut", false, 15*time.Second), ha.rpcCertifyHostGabowMinCut); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostApostolicoGiancarlo", false, 15*time.Second), ha.rpcCertifyHostApostolicoGiancarlo); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostPadbergRao", false, 15*time.Second), ha.rpcCertifyHostPadbergRao); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBreslauerColussiMignosi", false, 15*time.Second), ha.rpcCertifyHostBreslauerColussiMignosi); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGoldbergRao", false, 15*time.Second), ha.rpcCertifyHostGoldbergRao); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostColussiGalil", false, 15*time.Second), ha.rpcCertifyHostColussiGalil); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCherkasskyGoldberg", false, 15*time.Second), ha.rpcCertifyHostCherkasskyGoldberg); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCrochemoreRiposta", false, 15*time.Second), ha.rpcCertifyHostCrochemoreRiposta); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostOrlinMaxFlow", false, 15*time.Second), ha.rpcCertifyHostOrlinMaxFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTwoAlphabet", false, 15*time.Second), ha.rpcCertifyHostTwoAlphabet); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKingRao", false, 15*time.Second), ha.rpcCertifyHostKingRao); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCrochemoreRytter", false, 15*time.Second), ha.rpcCertifyHostCrochemoreRytter); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostPreflowPush", false, 15*time.Second), ha.rpcCertifyHostPreflowPush); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGalilAmir", false, 15*time.Second), ha.rpcCertifyHostGalilAmir); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostMKMFlow", false, 15*time.Second), ha.rpcCertifyHostMKMFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostVishkinWitness", false, 15*time.Second), ha.rpcCertifyHostVishkinWitness); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKarzanovFlow", false, 15*time.Second), ha.rpcCertifyHostKarzanovFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostColeDuel", false, 15*time.Second), ha.rpcCertifyHostColeDuel); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCheriyanFlow", false, 15*time.Second), ha.rpcCertifyHostCheriyanFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBreslauerDuel", false, 15*time.Second), ha.rpcCertifyHostBreslauerDuel); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostAhujaOrlinFlow", false, 15*time.Second), ha.rpcCertifyHostAhujaOrlinFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGalilPark", false, 15*time.Second), ha.rpcCertifyHostGalilPark); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGabowScaling", false, 15*time.Second), ha.rpcCertifyHostGabowScaling); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCrochemoreGalil", false, 15*time.Second), ha.rpcCertifyHostCrochemoreGalil); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSleatorTarjanFlow", false, 15*time.Second), ha.rpcCertifyHostSleatorTarjanFlow); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGasieniecGalil", false, 15*time.Second), ha.rpcCertifyHostGasieniecGalil); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGoldbergBlocking", false, 15*time.Second), ha.rpcCertifyHostGoldbergBlocking); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKarpPratt", false, 15*time.Second), ha.rpcCertifyHostKarpPratt); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCherkasskyBlocking", false, 15*time.Second), ha.rpcCertifyHostCherkasskyBlocking); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("UpdateTrustedBuilderKeys", true, 15*time.Second), ha.rpcUpdateTrustedBuilderKeys); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostSimonAutomaton", false, 15*time.Second), ha.rpcCertifyHostSimonAutomaton); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostOrlinScaling", false, 15*time.Second), ha.rpcCertifyHostOrlinScaling); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCrochemoreLecroq", false, 15*time.Second), ha.rpcCertifyHostCrochemoreLecroq); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostAhujaOrlinRadix", false, 15*time.Second), ha.rpcCertifyHostAhujaOrlinRadix); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureSplitHorizonPool", true, 20*time.Second), ha.rpcConfigureSplitHorizonPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("PrepareAgentRPCCert", false, 15*time.Second), ha.rpcPrepareAgentRPCCert); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ActivateAgentRPCCert", true, 15*time.Second), ha.rpcActivateAgentRPCCert); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostColussiHancart", false, 15*time.Second), ha.rpcCertifyHostColussiHancart); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostGoldbergTarjanRadix", false, 15*time.Second), ha.rpcCertifyHostGoldbergTarjanRadix); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureActiveActiveOutlierPool", true, 20*time.Second), ha.rpcConfigureActiveActiveOutlierPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetActiveActiveOutlierSnapshot", false, 10*time.Second), ha.rpcGetActiveActiveOutlierSnapshot); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostReverseFactor", false, 15*time.Second), ha.rpcCertifyHostReverseFactor); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostOrlinLinMinCost", false, 15*time.Second), ha.rpcCertifyHostOrlinLinMinCost); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureConsistentHashSessionPool", true, 20*time.Second), ha.rpcConfigureConsistentHashSessionPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SetConsistentHashPeerDrain", true, 15*time.Second), ha.rpcSetConsistentHashPeerDrain); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostAllauzenRaffinot", false, 15*time.Second), ha.rpcCertifyHostAllauzenRaffinot); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostTardosMinCost", false, 15*time.Second), ha.rpcCertifyHostTardosMinCost); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureLeastInFlightPool", true, 20*time.Second), ha.rpcConfigureLeastInFlightPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetLeastInFlightPoolSnapshot", false, 10*time.Second), ha.rpcGetLeastInFlightPoolSnapshot); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostWuManber", false, 15*time.Second), ha.rpcCertifyHostWuManber); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostOutOfKilter", false, 15*time.Second), ha.rpcCertifyHostOutOfKilter); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureMaglevPool", true, 20*time.Second), ha.rpcConfigureMaglevPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SetMaglevBackendDrain", true, 15*time.Second), ha.rpcSetMaglevBackendDrain); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("GetMaglevPoolSnapshot", false, 10*time.Second), ha.rpcGetMaglevPoolSnapshot); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostCommentzWalter", false, 15*time.Second), ha.rpcCertifyHostCommentzWalter); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostKleinCycleCanceling", false, 15*time.Second), ha.rpcCertifyHostKleinCycleCanceling); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureWeightedCanaryPool", true, 20*time.Second), ha.rpcConfigureWeightedCanaryPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBaezaYatesGonnet", false, 15*time.Second), ha.rpcCertifyHostBaezaYatesGonnet); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostBarahonaTardos", false, 15*time.Second), ha.rpcCertifyHostBarahonaTardos); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ConfigureBlueGreenStandbyPool", true, 20*time.Second), ha.rpcConfigureBlueGreenStandbyPool); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("SwitchBlueGreenActiveBackend", true, 20*time.Second), ha.rpcSwitchBlueGreenActiveBackend); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostMyersBitVector", false, 15*time.Second), ha.rpcCertifyHostMyersBitVector); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("CertifyHostWeintraubCycle", false, 15*time.Second), ha.rpcCertifyHostWeintraubCycle); err != nil {
			return err
		}
		if err := rpc.RegisterServerMethod(ha.RPCServer, baseSpec("ExecuteDualProtocolCutover", true, 20*time.Second), ha.rpcExecuteDualProtocolCutover); err != nil {
			return err
		}
	}
	return nil
}

func (ha *HostAgent) rpcNegotiateCapabilities(_ context.Context, req NegotiateCapabilitiesReq) (NegotiateCapabilitiesResp, error) {
	desired := strings.TrimSpace(req.DesiredContractVersion)
	if desired == "" {
		desired = AgentContractV2
	}
	caps := deploy.ProbeHostCapabilities(deploy.HostProbeOptions{})
	if !slices.Contains(SupportedContractVersions(), desired) {
		return NegotiateCapabilitiesResp{
			Accepted:          false,
			SupportedVersions: SupportedContractVersions(),
			AgentVersion:      EffectiveAgentVersion(),
			HostID:            ha.HostID,
			HostCapabilities:  caps,
			RejectReason:      fmt.Sprintf("unsupported contract version %q", desired),
		}, rpc.NewErrorf(rpc.CodeUnsupportedVersion, "incompatible contract version %q", desired)
	}
	return NegotiateCapabilitiesResp{
		Accepted:                  true,
		NegotiatedContractVersion: desired,
		SupportedVersions:         SupportedContractVersions(),
		AgentVersion:              EffectiveAgentVersion(),
		HostID:                    ha.HostID,
		HostCapabilities:          caps,
	}, nil
}

func (ha *HostAgent) rpcInspectHost(_ context.Context, _ InspectHostReq) (InspectHostResp, error) {
	ha.mu.Lock()
	envs := make([]string, 0, len(ha.envs))
	var drifted []string
	var workerCount int
	adoptedLiveCnt := 0
	for envID, st := range ha.envs {
		envs = append(envs, envID)
		for _, w := range st.Workers {
			if w.Enabled {
				workerCount++
			}
		}
		if st.ActiveProcName != "" {
			pst, err := ha.Supervisor.Status(st.ActiveProcName)
			supRunning := err == nil && (pst.State == pm.StateRunning || pst.State == pm.StateReady)
			if !supRunning {
				if probeLocalAddrAlive(st.ActiveHTTPAddr) {
					adoptedLiveCnt++
				} else {
					drifted = append(drifted, envID+":process_not_running")
				}
			}
		}
	}
	sort.Strings(envs)
	ha.mu.Unlock()

	ha.sniMu.RLock()
	sniCnt := len(ha.sniCerts)
	ha.sniMu.RUnlock()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	diskFree, diskTotal := queryDiskSpace(ha.HostDir)
	uptimeSec := int64(0)
	if !ha.startedAt.IsZero() {
		uptimeSec = max(int64(1), int64(time.Since(ha.startedAt).Seconds()))
	}

	procs := ha.Supervisor.List()
	return InspectHostResp{
		HostID:            ha.HostID,
		GOOS:              runtime.GOOS,
		GOARCH:            runtime.GOARCH,
		OSDistro:          detectHostOSDistro(),
		AgentVersion:      EffectiveAgentVersion(),
		ContractVersion:   AgentContractV2,
		TLSFingerprintSHA: ha.TLSFingerprintSHA,
		RPCAddr:           ha.RPCAddr,
		HTTPAddr:          ha.HTTPAddr,
		HTTPSAddr:         ha.HTTPSAddr,
		TCPEdgeAddr:       ha.TCPEdgeAddr,
		UDPEdgeAddr:       ha.UDPEdgeAddr,
		ActiveEnvs:        envs,
		ManagedProcessCnt: len(procs) + adoptedLiveCnt,
		UptimeSec:         uptimeSec,
		Goroutines:        runtime.NumGoroutine(),
		HeapAllocBytes:    mem.HeapAlloc,
		DiskFreeBytes:     diskFree,
		DiskTotalBytes:    diskTotal,
		SNICertCount:      sniCnt,
		WorkerCount:       workerCount,
		DriftSummary:      strings.Join(drifted, "; "),
	}, nil
}

func detectHostOSDistro() string {
	if runtime.GOOS == "linux" {
		if raw, err := os.ReadFile("/etc/os-release"); err == nil {
			var pretty, name, ver string
			for _, line := range strings.Split(string(raw), "\n") {
				k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
				if !ok {
					continue
				}
				v = strings.Trim(v, `"' `)
				switch k {
				case "PRETTY_NAME":
					pretty = v
				case "NAME":
					name = v
				case "VERSION_ID":
					ver = v
				}
			}
			if pretty != "" {
				return pretty
			}
			if name != "" {
				return strings.TrimSpace(name + " " + ver)
			}
		}
		return "Linux"
	}
	if runtime.GOOS == "darwin" {
		return "macOS"
	}
	return runtime.GOOS
}

func (ha *HostAgent) rpcStageAndVerify(ctx context.Context, req StageAndVerifyReq) (StageAndVerifyResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return StageAndVerifyResp{}, err
	}
	if err := validateSafeAgentID(req.ReleaseID, "release_id"); err != nil {
		return StageAndVerifyResp{}, err
	}
	if err := profiles.ValidateCommandTokens(append([]string{req.Profile.Entrypoint}, req.Profile.Args...)); err != nil {
		return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "rejected unsafe profile entrypoint or args", err)
	}
	cleanRuntimeUser := strings.TrimSpace(req.RuntimeUser)
	if cleanRuntimeUser != "" {
		if err := validateSafeAgentID(cleanRuntimeUser, "runtime_user"); err != nil {
			return StageAndVerifyResp{}, err
		}
		if strings.EqualFold(cleanRuntimeUser, "root") && !req.AllowRoot {
			return StageAndVerifyResp{}, rpc.NewError(rpc.CodePermissionDenied, "runtime_user cannot be root (UID 0) when allow_root is false")
		}
	}
	if os.Geteuid() == 0 && !req.AllowRoot && cleanRuntimeUser == "" {
		return StageAndVerifyResp{}, rpc.NewError(rpc.CodePermissionDenied, "refusing to execute customer workload as root (UID 0) without dedicated runtime user")
	}
	trustedPubs := ha.currentTrustedBuilderPubs()
	if len(trustedPubs) > 0 {
		attOK := false
		var lastAttErr error
		for _, pub := range trustedPubs {
			if err := deploy.VerifyArtifactEd25519(req.Attestation, req.ManifestDigest, pub); err == nil {
				attOK = true
				break
			} else {
				lastAttErr = err
			}
		}
		if !attOK {
			return StageAndVerifyResp{}, rpc.WrapError(rpc.CodePermissionDenied, "artifact Ed25519 attestation verification failed", lastAttErr)
		}
	}
	supplyChainAdmitted := false
	if req.RequireSignedSBOM || req.SLSAEnvelope != nil {
		if req.SLSAEnvelope == nil || req.SBOMInventory == nil {
			return StageAndVerifyResp{}, rpc.NewError(rpc.CodePermissionDenied, "release SBOM and signed SLSA v1.0 provenance envelope required by environment supply-chain policy")
		}
		if len(trustedPubs) > 0 {
			manifestHex := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.ManifestDigest)), "sha256:")
			admittedAny := false
			var lastAdmErr error
			for _, pub := range trustedPubs {
				verdict, err := sbom.VerifyReleaseAdmission(sbom.AdmissionPolicy{
					TrustedPublicKey:          pub,
					AllowedBuilders:           []string{"rawxforge-control-plane"},
					RequireZeroThirdPartyDeps: req.RequireZeroThirdPartySBOM,
				}, *req.SLSAEnvelope, *req.SBOMInventory, map[string]string{
					"oci-manifest": manifestHex,
				})
				if err == nil && verdict.Admitted {
					admittedAny = true
					break
				}
				lastAdmErr = err
			}
			if !admittedAny {
				return StageAndVerifyResp{}, rpc.WrapError(rpc.CodePermissionDenied, "release SBOM/SLSA supply-chain admission rejected", lastAdmErr)
			}
			supplyChainAdmitted = true
		}
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return StageAndVerifyResp{}, err
	}

	bundleLayer, err := ha.LayerStore.BuildLayerFromFiles(req.Files, req.Annotations)
	if err != nil {
		return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInternal, "build host OCI layer failed", err)
	}
	manifestDesc, _, err := ha.LayerStore.BuildManifest(req.EnvID+":"+req.ReleaseID, req.ImageConfig, []deploy.OCIDescriptor{bundleLayer}, req.Annotations)
	if err != nil {
		return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeInternal, "build host OCI manifest failed", err)
	}
	if manifestDesc.Digest != req.ManifestDigest {
		return StageAndVerifyResp{}, rpc.NewErrorf(rpc.CodePermissionDenied, "manifest digest mismatch: expected %s got %s", req.ManifestDigest, manifestDesc.Digest)
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return StageAndVerifyResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	envState.ReleaseSpecs[req.ReleaseID] = savedReleaseSpec{
		EnvVars:     cloneMap(req.EnvVars),
		SecretKeys:  slices.Clone(req.SecretKeys),
		Domain:      req.Domain,
		AllowRoot:   req.AllowRoot,
		RuntimeUser: cleanRuntimeUser,
	}
	ha.mu.Unlock()

	if _, err := rl.StageRelease(ha.LayerStore, req.ReleaseID, manifestDesc.Digest, req.Profile, req.Attestation, req.Epoch); err != nil {
		if errors.Is(err, deploy.ErrStaleReleaseEpoch) {
			return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "stale release epoch", rpc.ErrStaleEpoch)
		}
		return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "stage release failed", err)
	}

	// Ensure executable bit on bin/* and *.sh inside staged release directory
	relDir := filepath.Join(ha.HostDir, "envs", req.EnvID, "releases", req.ReleaseID)
	markReleaseExecutables(relDir, req.Profile.Entrypoint)

	cand, err := ha.startCandidateProcess(ctx, req.EnvID, req.ReleaseID, req.Profile, req.EnvVars, req.SecretKeys, req.Domain, req.AllowRoot, cleanRuntimeUser)
	if err != nil {
		return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "candidate startup failed", err)
	}

	summary, err := ha.verifyMultiProtocolHealth(ctx, cand, req.Profile, req.EnvVars)
	if err != nil {
		logTail := ha.collectScrubbedLogTail(cand.ProcName, req.EnvVars, req.SecretKeys, 12)
		ha.stopCandidate(cand.ProcName)
		return StageAndVerifyResp{}, rpc.WrapError(rpc.CodeConflict, "pre-cutover health check failed: "+err.Error()+logTail, err)
	}

	ha.mu.Lock()
	envState.StagedCandidates[req.ReleaseID] = cand
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	return StageAndVerifyResp{
		EnvID:               req.EnvID,
		ReleaseID:           req.ReleaseID,
		Epoch:               req.Epoch,
		CandidateHTTP:       cand.HTTPAddr,
		CandidateTCP:        cand.TCPAddr,
		CandidateUDP:        cand.UDPAddr,
		HealthSummary:       summary,
		SupplyChainAdmitted: supplyChainAdmitted,
	}, nil
}

func (ha *HostAgent) rpcActivateCutover(ctx context.Context, req ActivateCutoverReq) (ActivateCutoverResp, error) {
	t0 := time.Now()
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return ActivateCutoverResp{}, err
	}
	if err := validateSafeAgentID(req.ReleaseID, "release_id"); err != nil {
		return ActivateCutoverResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return ActivateCutoverResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return ActivateCutoverResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	if envState.ActiveReleaseID == req.ReleaseID && envState.ActiveHTTPAddr != "" {
		st := rl.State()
		resp := ActivateCutoverResp{
			EnvID:            req.EnvID,
			ActiveReleaseID:  envState.ActiveReleaseID,
			Epoch:            req.Epoch,
			CurrentSchemaVer: st.CurrentSchemaVer,
			HTTPAddr:         ha.HTTPAddr,
			HTTPSAddr:        ha.HTTPSAddr,
			TCPEdgeAddr:      envState.TCPEdgeListenAddr,
			UDPEdgeAddr:      envState.UDPEdgeListenAddr,
			ElapsedMillis:    max(int64(1), time.Since(t0).Milliseconds()),
			ActivatedAt:      time.Now().UTC(),
		}
		ha.mu.Unlock()
		return resp, nil
	}
	cand, ok := envState.StagedCandidates[req.ReleaseID]
	if !ok && envState.CanaryReleaseID == req.ReleaseID && envState.CanaryHTTPAddr != "" {
		cand = candidateInstance{
			ProcName:  envState.CanaryProcName,
			HTTPAddr:  envState.CanaryHTTPAddr,
			TCPAddr:   envState.CanaryTCPAddr,
			UDPAddr:   envState.CanaryUDPAddr,
			Domain:    envState.Domain,
			Protocols: slices.Clone(envState.CanaryProtocols),
		}
		ok = true
	}
	prevProc := envState.ActiveProcName
	prevCanaryProc := envState.CanaryProcName
	ha.mu.Unlock()

	if !ok {
		return ActivateCutoverResp{}, rpc.NewErrorf(rpc.CodeConflict, "release %s is not staged as a verified candidate", req.ReleaseID)
	}

	if _, err := rl.ActivateRelease(req.ReleaseID, req.Epoch); err != nil {
		if errors.Is(err, deploy.ErrStaleReleaseEpoch) {
			return ActivateCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "stale release epoch", rpc.ErrStaleEpoch)
		}
		return ActivateCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "activate symlink failed", err)
	}

	tcpEdge, udpEdge, err := ha.switchEdgeTraffic(req.EnvID, req.Domain, req.ReleaseID, cand)
	if err != nil {
		return ActivateCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "edge proxy cutover failed", err)
	}

	ha.mu.Lock()
	envState.ActiveReleaseID = req.ReleaseID
	envState.ActiveProcName = cand.ProcName
	envState.ActiveHTTPAddr = cand.HTTPAddr
	envState.ActiveTCPAddr = cand.TCPAddr
	envState.ActiveUDPAddr = cand.UDPAddr
	envState.ActiveProtocols = slices.Clone(cand.Protocols)
	envState.CanaryReleaseID = ""
	envState.CanaryWeightPct = 0
	envState.CanaryProcName = ""
	envState.CanaryHTTPAddr = ""
	envState.CanaryTCPAddr = ""
	envState.CanaryUDPAddr = ""
	envState.CanaryProtocols = nil
	envState.TCPEdgeListenAddr = tcpEdge
	envState.UDPEdgeListenAddr = udpEdge
	if req.Domain != "" {
		envState.Domain = req.Domain
	}
	delete(envState.StagedCandidates, req.ReleaseID)
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	for _, oldName := range []string{prevProc, prevCanaryProc} {
		if oldName != "" && oldName != cand.ProcName {
			go func(proc string) {
				time.Sleep(100 * time.Millisecond)
				ha.stopCandidate(proc)
			}(oldName)
		}
	}
	_ = ctx

	return ActivateCutoverResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  req.ReleaseID,
		Epoch:            req.Epoch,
		CurrentSchemaVer: rl.State().CurrentSchemaVer,
		HTTPAddr:         ha.HTTPAddr,
		HTTPSAddr:        ha.HTTPSAddr,
		TCPEdgeAddr:      tcpEdge,
		UDPEdgeAddr:      udpEdge,
		ElapsedMillis:    max(int64(1), time.Since(t0).Milliseconds()),
		ActivatedAt:      time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcRollbackCutover(ctx context.Context, req RollbackCutoverReq) (RollbackCutoverResp, error) {
	t0 := time.Now()
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return RollbackCutoverResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return RollbackCutoverResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return RollbackCutoverResp{}, err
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
	prevCanaryProc := envState.CanaryProcName
	dom := req.Domain
	if dom == "" {
		dom = envState.Domain
	}
	ha.mu.Unlock()

	if err := validateSafeAgentID(targetID, "target_release_id"); err != nil {
		return RollbackCutoverResp{}, err
	}
	if !exists {
		return RollbackCutoverResp{}, rpc.NewErrorf(rpc.CodeNotFound, "target rollback release %q not found", targetID)
	}

	if !req.AllowIncompatibleSchema && st.CurrentSchemaVer > targetRec.Profile.AppSchemaVersion && targetRec.Profile.AppSchemaVersion > 0 {
		return RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict,
			fmt.Sprintf("schema rollback blocked: persistent DB is at schema v%d while release %s supports up to v%d (restore verified backup first)",
				st.CurrentSchemaVer, targetID, targetRec.Profile.AppSchemaVersion),
			deploy.ErrSchemaRollbackIncompatible)
	}

	cand, err := ha.startCandidateProcess(ctx, req.EnvID, targetID, targetRec.Profile, savedSpec.EnvVars, savedSpec.SecretKeys, dom, savedSpec.AllowRoot, savedSpec.RuntimeUser)
	if err != nil {
		return RollbackCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "failed starting rollback target release: "+err.Error(), err)
	}
	if _, err := ha.verifyMultiProtocolHealth(ctx, cand, targetRec.Profile, savedSpec.EnvVars); err != nil {
		ha.stopCandidate(cand.ProcName)
		return RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "rollback target failed health check: "+err.Error(), err)
	}

	if _, err := rl.RollbackToRelease(targetID, req.Epoch, req.AllowIncompatibleSchema); err != nil {
		ha.stopCandidate(cand.ProcName)
		if errors.Is(err, deploy.ErrSchemaRollbackIncompatible) {
			return RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict, err.Error(), deploy.ErrSchemaRollbackIncompatible)
		}
		return RollbackCutoverResp{}, rpc.WrapError(rpc.CodeConflict, "rollback layout switch failed", err)
	}

	tcpEdge, udpEdge, err := ha.switchEdgeTraffic(req.EnvID, dom, targetID, cand)
	if err != nil {
		return RollbackCutoverResp{}, rpc.WrapError(rpc.CodeInternal, "rollback edge switch failed", err)
	}

	ha.mu.Lock()
	envState.ActiveReleaseID = targetID
	envState.ActiveProcName = cand.ProcName
	envState.ActiveHTTPAddr = cand.HTTPAddr
	envState.ActiveTCPAddr = cand.TCPAddr
	envState.ActiveUDPAddr = cand.UDPAddr
	envState.ActiveProtocols = slices.Clone(cand.Protocols)
	envState.CanaryReleaseID = ""
	envState.CanaryWeightPct = 0
	envState.CanaryProcName = ""
	envState.CanaryHTTPAddr = ""
	envState.CanaryTCPAddr = ""
	envState.CanaryUDPAddr = ""
	envState.CanaryProtocols = nil
	envState.TCPEdgeListenAddr = tcpEdge
	envState.UDPEdgeListenAddr = udpEdge
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	for _, oldName := range []string{prevProc, prevCanaryProc} {
		if oldName != "" && oldName != cand.ProcName {
			go func(proc string) {
				time.Sleep(100 * time.Millisecond)
				ha.stopCandidate(proc)
			}(oldName)
		}
	}

	return RollbackCutoverResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  targetID,
		Epoch:            req.Epoch,
		CurrentSchemaVer: rl.State().CurrentSchemaVer,
		ElapsedMillis:    max(int64(1), time.Since(t0).Milliseconds()),
		RecoveredAt:      time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcInspectEnvironment(ctx context.Context, req InspectEnvironmentReq) (InspectEnvironmentResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return InspectEnvironmentResp{}, err
	}
	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return InspectEnvironmentResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, "")
	activeProc := envState.ActiveProcName
	activeHTTP := envState.ActiveHTTPAddr
	activeRel := envState.ActiveReleaseID
	canaryRel := envState.CanaryReleaseID
	canaryPct := envState.CanaryWeightPct
	canaryProc := envState.CanaryProcName
	canarySpec := envState.ReleaseSpecs[canaryRel]
	tcpEdge := envState.TCPEdgeListenAddr
	udpEdge := envState.UDPEdgeListenAddr
	savedSpec := envState.ReleaseSpecs[activeRel]
	workers := slices.Clone(envState.Workers)
	ha.mu.Unlock()

	st := rl.State()
	liveHealthy := false
	var driftNotes []string
	if activeRel != "" {
		currentLink, lerr := os.Readlink(filepath.Join(ha.HostDir, "envs", req.EnvID, "current"))
		if lerr != nil || !strings.HasSuffix(filepath.ToSlash(currentLink), "/"+activeRel) && filepath.Base(currentLink) != activeRel {
			driftNotes = append(driftNotes, "current symlink diverges from active release")
		}
		if activeHTTP != "" {
			cli := &http.Client{Timeout: 1500 * time.Millisecond}
			hreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+activeHTTP+"/healthz", nil)
			if resp, herr := cli.Do(hreq); herr == nil {
				_ = resp.Body.Close()
				liveHealthy = resp.StatusCode == http.StatusOK
			}
			if !liveHealthy {
				driftNotes = append(driftNotes, "active release HTTP /healthz probe unhealthy")
			}
		}
	}

	for i := range workers {
		pName := workerProcName(req.EnvID, workers[i].WorkerID)
		if pst, perr := ha.Supervisor.Status(pName); perr == nil {
			workers[i].ObservedState = string(pst.State)
			workers[i].ObservedPID = pst.PID
		}
	}

	logLimit := req.LogLines
	if logLimit <= 0 {
		logLimit = 40
	} else if logLimit > 200 {
		logLimit = 200
	}
	var logLines []string
	if activeProc != "" {
		if entries, lerr := ha.Supervisor.Logs(activeProc, "", logLimit); lerr == nil {
			for _, e := range entries {
				logLines = append(logLines, scrubSecretsFromLine(e.Line, savedSpec.EnvVars, savedSpec.SecretKeys))
			}
		}
	}
	if canaryProc != "" && canaryProc != activeProc {
		if entries, lerr := ha.Supervisor.Logs(canaryProc, "", min(25, logLimit)); lerr == nil {
			for _, e := range entries {
				logLines = append(logLines, "[canary:"+canaryRel+"] "+scrubSecretsFromLine(e.Line, canarySpec.EnvVars, canarySpec.SecretKeys))
			}
		}
	}

	return InspectEnvironmentResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  st.ActiveReleaseID,
		CanaryReleaseID:  canaryRel,
		CanaryWeightPct:  canaryPct,
		LastEpoch:        ha.EpochFence.CurrentEpoch("env:" + req.EnvID),
		CurrentSchemaVer: st.CurrentSchemaVer,
		SharedDataDir:    filepath.Join(rl.SharedDir(), "data"),
		LiveHealthy:      liveHealthy,
		DriftDetected:    len(driftNotes) > 0,
		DriftNotes:       strings.Join(driftNotes, "; "),
		HTTPAddr:         ha.HTTPAddr,
		HTTPSAddr:        ha.HTTPSAddr,
		TCPEdgeAddr:      tcpEdge,
		UDPEdgeAddr:      udpEdge,
		Workers:          workers,
		RecentLogs:       logLines,
	}, nil
}

func (ha *HostAgent) rpcCreateBackup(ctx context.Context, req CreateBackupReq) (CreateBackupResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return CreateBackupResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return CreateBackupResp{}, err
	}
	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	var activeSpec savedReleaseSpec
	if err == nil {
		es := ha.envStateLocked(req.EnvID, "")
		activeSpec = es.ReleaseSpecs[rl.State().ActiveReleaseID]
	}
	ha.mu.Unlock()
	if err != nil {
		return CreateBackupResp{}, err
	}
	st := rl.State()
	sharedDir := rl.SharedDir()
	files := make(map[string][]byte)
	engine := "persistent_tar"

	if dbSock := strings.TrimSpace(activeSpec.EnvVars["DB_SOCKET"]); dbSock != "" {
		if dumpBin := findHostBin("mariadb-dump", "/usr/bin/mariadb-dump", "/usr/local/bin/mariadb-dump", "mysqldump"); dumpBin != "" {
			dbName := defaultIfEmpty(strings.TrimSpace(activeSpec.EnvVars["DB_NAME"]), "rawpress")
			dbUser := defaultIfEmpty(strings.TrimSpace(activeSpec.EnvVars["DB_USER"]), "rawpress")
			dbPass := activeSpec.EnvVars["DB_PASS"]
			dumpCmd := exec.CommandContext(ctx, dumpBin, "--socket="+dbSock, "-u", dbUser, "--single-transaction", dbName)
			dumpEnv := []string{"PATH=/usr/local/bin:/usr/bin:/bin"}
			if dbPass != "" {
				dumpEnv = append(dumpEnv, "MYSQL_PWD="+dbPass)
			}
			dumpCmd.Env = dumpEnv
			sqlBytes, derr := dumpCmd.Output()
			if derr != nil {
				return CreateBackupResp{}, rpc.WrapError(rpc.CodeInternal, "mariadb-dump over unix socket failed", derr)
			}
			files["db/mariadb_dump.sql"] = sqlBytes
			engine = "mariadb_unix_socket"
		}
	}

	sqliteBin := findHostBin("sqlite3", "/usr/bin/sqlite3")
	tmpSnapDir, err := os.MkdirTemp(ha.HostDir, "bk-snap-*")
	if err != nil {
		return CreateBackupResp{}, err
	}
	defer func() { _ = os.RemoveAll(tmpSnapDir) }()

	sqliteIdx := 0
	err = filepath.WalkDir(sharedDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !d.Type().IsRegular() {
			return walkErr
		}
		rel, rerr := filepath.Rel(sharedDir, p)
		if rerr != nil || strings.HasSuffix(rel, ".lock") {
			return nil
		}
		// Skip volatile SQLite WAL/SHM/journal sidecars when online .backup captures a self-contained DB image
		if sqliteBin != "" && (strings.HasSuffix(rel, ".sqlite3-wal") || strings.HasSuffix(rel, ".sqlite3-shm") || strings.HasSuffix(rel, ".sqlite3-journal") ||
			strings.HasSuffix(rel, ".sqlite-wal") || strings.HasSuffix(rel, ".sqlite-shm") || strings.HasSuffix(rel, ".sqlite-journal")) {
			return nil
		}
		// Consistent online SQLite backup via sqlite3 .backup when sqlite database detected
		if sqliteBin != "" && (strings.HasSuffix(rel, ".sqlite3") || strings.HasSuffix(rel, ".sqlite")) {
			if engine == "persistent_tar" {
				engine = "sqlite"
			}
			sqliteIdx++
			consistentCopy := filepath.Join(tmpSnapDir, fmt.Sprintf("snap_%d.sqlite3", sqliteIdx))
			escapedCopy := strings.ReplaceAll(consistentCopy, "'", "''")
			cmd := exec.CommandContext(ctx, sqliteBin, p, fmt.Sprintf(".backup '%s'", escapedCopy))
			if cmd.Run() == nil {
				if raw, cerr := os.ReadFile(consistentCopy); cerr == nil {
					files[filepath.ToSlash(rel)] = raw
					return nil
				}
			}
		}
		if strings.HasSuffix(filepath.ToSlash(rel), "store/snapshot.json") {
			engine = "store"
		}
		raw, ferr := os.ReadFile(p)
		if ferr != nil {
			return ferr
		}
		files[filepath.ToSlash(rel)] = raw
		return nil
	})
	if err != nil {
		return CreateBackupResp{}, rpc.WrapError(rpc.CodeInternal, "collect persistent files failed", err)
	}

	archiveBytes, shaHex, err := profiles.CreateDeterministicTarGz(files)
	if err != nil {
		return CreateBackupResp{}, rpc.WrapError(rpc.CodeInternal, "build backup archive failed", err)
	}

	disposableOK := false
	var restoreMS int64
	summary := fmt.Sprintf("captured %d persistent files (%d bytes, engine=%s)", len(files), len(archiveBytes), engine)

	if req.VerifyDisposableRestore {
		t0 := time.Now()
		dispDir, derr := os.MkdirTemp(ha.HostDir, "bk-verify-*")
		if derr != nil {
			return CreateBackupResp{}, derr
		}
		defer func() { _ = os.RemoveAll(dispDir) }()

		cnt, xerr := profiles.ExtractVerifiedTarGz(archiveBytes, shaHex, dispDir)
		if xerr != nil {
			return CreateBackupResp{}, rpc.WrapError(rpc.CodeInternal, "disposable restore verification failed", xerr)
		}
		// Run engine-specific integrity check on restored disposable tree
		if sqliteBin != "" && engine == "sqlite" {
			_ = filepath.WalkDir(dispDir, func(p string, d fs.DirEntry, _ error) error {
				if d != nil && !d.IsDir() && (strings.HasSuffix(p, ".sqlite3") || strings.HasSuffix(p, ".sqlite")) {
					out, ierr := exec.CommandContext(ctx, sqliteBin, p, "PRAGMA integrity_check;").CombinedOutput()
					if ierr != nil || !strings.Contains(strings.ToLower(string(out)), "ok") {
						xerr = fmt.Errorf("sqlite integrity_check failed: %s", strings.TrimSpace(string(out)))
					}
				}
				return nil
			})
			if xerr != nil {
				return CreateBackupResp{}, rpc.WrapError(rpc.CodeInternal, xerr.Error(), xerr)
			}
		}
		if engine == "mariadb_unix_socket" {
			sqlSnap, serr := os.ReadFile(filepath.Join(dispDir, "db", "mariadb_dump.sql"))
			if serr != nil || len(bytes.TrimSpace(sqlSnap)) == 0 {
				return CreateBackupResp{}, rpc.NewError(rpc.CodeInternal, "disposable mariadb_dump.sql verification failed: empty SQL snapshot")
			}
		}
		if engine == "store" {
			storeSub := filepath.Join(dispDir, "data", "store")
			if _, serr := os.Stat(filepath.Join(storeSub, "snapshot.json")); serr == nil {
				if db, oerr := store.Open(storeSub); oerr == nil {
					_ = db.Ping(ctx)
					_ = db.Close()
				} else {
					return CreateBackupResp{}, rpc.WrapError(rpc.CodeInternal, "disposable store.Open check failed", oerr)
				}
			}
		}
		disposableOK = true
		restoreMS = max(int64(1), time.Since(t0).Milliseconds())
		summary = fmt.Sprintf("verified %d files via disposable restore (%s, %d ms)", cnt, engine, restoreMS)
	}

	return CreateBackupResp{
		EnvID:               req.EnvID,
		ActiveReleaseID:     st.ActiveReleaseID,
		SchemaVersion:       max(1, st.CurrentSchemaVer),
		Engine:              engine,
		ArchiveBytes:        archiveBytes,
		SHA256:              shaHex,
		SizeBytes:           int64(len(archiveBytes)),
		IntegrityVerified:   true,
		DisposableRestored:  disposableOK,
		RestoreDurationMS:   restoreMS,
		VerificationSummary: summary,
	}, nil
}

func (ha *HostAgent) rpcRestoreBackup(ctx context.Context, req RestoreBackupReq) (RestoreBackupResp, error) {
	t0 := time.Now()
	if err := validateSafeAgentID(req.TargetEnvID, "target_env_id"); err != nil {
		return RestoreBackupResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.TargetEnvID, req.Epoch); err != nil {
		return RestoreBackupResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.TargetEnvID)
	if err != nil {
		ha.mu.Unlock()
		return RestoreBackupResp{}, err
	}
	envState := ha.envStateLocked(req.TargetEnvID, "")
	activeRel := envState.ActiveReleaseID
	oldProc := envState.ActiveProcName
	dom := envState.Domain
	savedSpec := envState.ReleaseSpecs[activeRel]
	ha.mu.Unlock()

	if oldProc != "" {
		ha.stopCandidate(oldProc)
	}

	sharedDir := rl.SharedDir()
	// Stage into clean temporary dir first so corrupt archives never clobber existing shared/ state!
	stageRestore, err := os.MkdirTemp(ha.HostDir, "restore-stage-*")
	if err != nil {
		return RestoreBackupResp{}, err
	}
	defer func() { _ = os.RemoveAll(stageRestore) }()

	restoredFiles, err := profiles.ExtractVerifiedTarGz(req.ArchiveBytes, req.ExpectedSHA256, stageRestore)
	if err != nil {
		return RestoreBackupResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "backup verification/extraction failed", err)
	}

	// Atomically replace shared/ subdirectories from verified stageRestore
	_ = os.RemoveAll(sharedDir)
	if err := os.Rename(stageRestore, sharedDir); err != nil {
		return RestoreBackupResp{}, rpc.WrapError(rpc.CodeInternal, "swap restored shared directory failed", err)
	}
	for _, sub := range []string{"data", "uploads", "db", "storage", "views"} {
		_ = os.MkdirAll(filepath.Join(sharedDir, sub), 0o750)
	}

	if dumpSQL, rerr := os.ReadFile(filepath.Join(sharedDir, "db", "mariadb_dump.sql")); rerr == nil && len(bytes.TrimSpace(dumpSQL)) > 0 {
		dbSock := strings.TrimSpace(savedSpec.EnvVars["DB_SOCKET"])
		dbName := strings.TrimSpace(savedSpec.EnvVars["DB_NAME"])
		dbUser := strings.TrimSpace(savedSpec.EnvVars["DB_USER"])
		dbPass := savedSpec.EnvVars["DB_PASS"]
		if dbSock == "" {
			ha.mu.Lock()
			for _, sp := range envState.ReleaseSpecs {
				if strings.TrimSpace(sp.EnvVars["DB_SOCKET"]) != "" {
					dbSock = strings.TrimSpace(sp.EnvVars["DB_SOCKET"])
					dbName = strings.TrimSpace(sp.EnvVars["DB_NAME"])
					dbUser = strings.TrimSpace(sp.EnvVars["DB_USER"])
					dbPass = sp.EnvVars["DB_PASS"]
					break
				}
			}
			ha.mu.Unlock()
		}
		if dbSock != "" {
			if mariaBin := findHostBin("mariadb", "/usr/bin/mariadb", "/usr/local/bin/mariadb", "mysql"); mariaBin != "" {
				impCmd := exec.CommandContext(ctx, mariaBin, "--socket="+dbSock, "-u", defaultIfEmpty(dbUser, "rawpress"), defaultIfEmpty(dbName, "rawpress"))
				impEnv := []string{"PATH=/usr/local/bin:/usr/bin:/bin"}
				if dbPass != "" {
					impEnv = append(impEnv, "MYSQL_PWD="+dbPass)
				}
				impCmd.Env = impEnv
				impCmd.Stdin = bytes.NewReader(dumpSQL)
				if out, ierr := impCmd.CombinedOutput(); ierr != nil {
					return RestoreBackupResp{}, rpc.WrapError(rpc.CodeInternal, "mariadb restore over unix socket failed: "+strings.TrimSpace(string(out)), ierr)
				}
			}
		}
	}

	schemaVer := req.SchemaVersion
	if schemaVer <= 0 {
		schemaVer = 1
	}
	if err := rl.RecordRestoredSchemaVersion(schemaVer); err != nil {
		return RestoreBackupResp{}, rpc.WrapError(rpc.CodeInvalidArgument, err.Error(), err)
	}

	healthyAfter := true
	st := rl.State()
	if activeRel != "" {
		if rec, ok := st.Releases[activeRel]; ok {
			if rec.Profile.AppSchemaVersion > schemaVer || rec.Profile.MinSchemaVersion > schemaVer {
				// Active release expects a newer schema than the restored backup; keep shared/ untouched
				// at schemaVer until the operator rolls back to a schema-compatible release.
				healthyAfter = false
				ha.mu.Lock()
				envState.ActiveProcName = ""
				envState.ActiveHTTPAddr = ""
				envState.ActiveTCPAddr = ""
				envState.ActiveUDPAddr = ""
				ha.persistEnvsLocked()
				ha.mu.Unlock()
			} else {
				// Re-establish persistent dir symlinks in active release if needed and restart
				cand, serr := ha.startCandidateProcess(ctx, req.TargetEnvID, activeRel, rec.Profile, savedSpec.EnvVars, savedSpec.SecretKeys, dom, savedSpec.AllowRoot, savedSpec.RuntimeUser)
				if serr == nil {
					if _, herr := ha.verifyMultiProtocolHealth(ctx, cand, rec.Profile, savedSpec.EnvVars); herr == nil {
						tcpEdge, udpEdge, _ := ha.switchEdgeTraffic(req.TargetEnvID, dom, activeRel, cand)
						ha.mu.Lock()
						envState.ActiveProcName = cand.ProcName
						envState.ActiveHTTPAddr = cand.HTTPAddr
						envState.ActiveTCPAddr = cand.TCPAddr
						envState.ActiveUDPAddr = cand.UDPAddr
						envState.ActiveProtocols = slices.Clone(cand.Protocols)
						envState.TCPEdgeListenAddr = tcpEdge
						envState.UDPEdgeListenAddr = udpEdge
						ha.persistEnvsLocked()
						ha.mu.Unlock()
					} else {
						healthyAfter = false
						ha.stopCandidate(cand.ProcName)
					}
				} else {
					healthyAfter = false
				}
			}
		}
	}

	return RestoreBackupResp{
		TargetEnvID:       req.TargetEnvID,
		RestoredFiles:     restoredFiles,
		CurrentSchemaVer:  rl.State().CurrentSchemaVer,
		RestoreDurationMS: max(int64(1), time.Since(t0).Milliseconds()),
		HealthyAfter:      healthyAfter,
	}, nil
}

func (ha *HostAgent) rpcUpdateTLSConfig(_ context.Context, req UpdateTLSConfigReq) (UpdateTLSConfigResp, error) {
	dom := strings.ToLower(strings.TrimSpace(req.Domain))
	if dom == "" {
		return UpdateTLSConfigResp{}, rpc.NewError(rpc.CodeInvalidArgument, "domain is required")
	}
	rot, err := deploy.NewDynamicCertRotatorFromPEM([]byte(req.CertPEM), []byte(req.KeyPEM), nil)
	if err != nil {
		return UpdateTLSConfigResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "invalid TLS certificate/key PEM", err)
	}
	snap := rot.Snapshot()
	pair, err := tls.X509KeyPair([]byte(req.CertPEM), []byte(req.KeyPEM))
	if err != nil {
		return UpdateTLSConfigResp{}, rpc.WrapError(rpc.CodeInvalidArgument, err.Error(), err)
	}
	if len(pair.Certificate) > 0 {
		if leaf, lerr := x509.ParseCertificate(pair.Certificate[0]); lerr == nil {
			pair.Leaf = leaf
		}
	}
	ha.sniMu.Lock()
	ha.sniCerts[dom] = &pair
	ha.sniCertPEMs[dom] = persistedSNICert{CertPEM: req.CertPEM, KeyPEM: req.KeyPEM}
	ha.persistSNICertsLocked()
	ha.sniMu.Unlock()

	if cleanEnvID := strings.TrimSpace(req.EnvID); cleanEnvID != "" {
		var shouldUpsertRoute bool
		var primaryDom string
		ha.mu.Lock()
		es := ha.envStateLocked(cleanEnvID, "")
		if !slices.Contains(es.DomainAliases, dom) && dom != strings.ToLower(strings.TrimSpace(es.Domain)) {
			es.DomainAliases = append(es.DomainAliases, dom)
		}
		if es.Domain == "" {
			es.Domain = dom
		}
		primaryDom = es.Domain
		shouldUpsertRoute = es.ActiveReleaseID != ""
		ha.persistEnvsLocked()
		ha.mu.Unlock()

		if shouldUpsertRoute {
			allowWS := true
			_ = ha.EdgeProxy.UpsertRoute(proxy.RouteConfig{
				ID:                    "route-" + sanitizeID(cleanEnvID),
				Priority:              100,
				Hosts:                 ha.routeHostsForEnv(cleanEnvID, primaryDom),
				PathPrefix:            "/",
				Pool:                  "pool-" + sanitizeID(cleanEnvID),
				AllowWebSocketUpgrade: &allowWS,
			})
		}
	}

	return UpdateTLSConfigResp{
		Domain:     dom,
		Thumbprint: snap.LeafThumbprintSHA256,
		NotAfter:   snap.NotAfter,
		HTTPSAddr:  ha.HTTPSAddr,
	}, nil
}

func (ha *HostAgent) rpcSyncWorkers(ctx context.Context, req SyncWorkersReq) (SyncWorkersResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return SyncWorkersResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return SyncWorkersResp{}, err
	}
	for _, w := range req.Workers {
		tokens := append([]string{w.Command}, w.Args...)
		if err := profiles.ValidateCommandTokens(tokens); err != nil {
			return SyncWorkersResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "unsafe worker command rejected", err)
		}
	}

	ha.mu.Lock()
	envState := ha.envStateLocked(req.EnvID, "")
	activeRel := envState.ActiveReleaseID
	prevWorkers := slices.Clone(envState.Workers)
	ha.mu.Unlock()

	// Stop removed or disabled workers
	wantIDs := make(map[string]bool, len(req.Workers))
	for _, w := range req.Workers {
		if w.Enabled {
			wantIDs[w.WorkerID] = true
		}
	}
	for _, old := range prevWorkers {
		if !wantIDs[old.WorkerID] {
			ha.stopCandidate(workerProcName(req.EnvID, old.WorkerID))
		}
	}

	workDir := filepath.Join(ha.HostDir, "envs", req.EnvID, "shared")
	if activeRel != "" {
		workDir = filepath.Join(ha.HostDir, "envs", req.EnvID, "releases", activeRel)
	}
	_ = os.MkdirAll(workDir, 0o750)

	reconciled := make([]domain.SupervisedWorkerSpec, 0, len(req.Workers))
	for _, w := range req.Workers {
		pName := workerProcName(req.EnvID, w.WorkerID)
		if !w.Enabled {
			w.ObservedState = "stopped"
			reconciled = append(reconciled, w)
			continue
		}
		_ = ha.Supervisor.Stop(ctx, pName)
		cmdBin := findHostBin(w.Command, filepath.Join(workDir, w.Command))
		pol := pm.RestartOnFailure
		if w.RestartPolicy == "always" {
			pol = pm.RestartAlways
		}
		spec := pm.ProcessSpec{
			Name:          pName,
			Command:       cmdBin,
			Args:          w.Args,
			WorkingDir:    workDir,
			Env:           cloneMap(req.EnvVars),
			SecretEnvKeys: slices.Clone(req.SecretKey),
			InheritEnv:    false,
			Mode:          pm.ModeService,
			RestartPolicy: pol,
			Signals: pm.SignalPolicy{
				StopSignal:       "SIGTERM",
				GracePeriod:      time.Second,
				KillProcessGroup: true,
			},
		}
		_ = ha.Supervisor.Register(spec)
		if err := ha.Supervisor.Start(ctx, pName); err != nil {
			w.ObservedState = "failed"
		} else if pst, serr := ha.Supervisor.Status(pName); serr == nil {
			w.ObservedState = string(pst.State)
			w.ObservedPID = pst.PID
		}
		reconciled = append(reconciled, w)
	}

	ha.mu.Lock()
	envState.Workers = reconciled
	envState.Schedules = slices.Clone(req.Schedules)
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	return SyncWorkersResp{
		EnvID:   req.EnvID,
		Workers: reconciled,
	}, nil
}

func (ha *HostAgent) rpcRunScheduledTask(ctx context.Context, req RunScheduledTaskReq) (RunScheduledTaskResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return RunScheduledTaskResp{}, err
	}
	tokens := append([]string{req.Command}, req.Args...)
	if err := profiles.ValidateCommandTokens(tokens); err != nil {
		return RunScheduledTaskResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "unsafe scheduled task command rejected", err)
	}
	ha.mu.Lock()
	envState := ha.envStateLocked(req.EnvID, "")
	activeRel := envState.ActiveReleaseID
	ha.mu.Unlock()

	workDir := filepath.Join(ha.HostDir, "envs", req.EnvID, "shared")
	if activeRel != "" {
		relCandidate := filepath.Join(ha.HostDir, "envs", req.EnvID, "releases", activeRel)
		if st, err := os.Stat(relCandidate); err == nil && st.IsDir() {
			workDir = relCandidate
		}
	}
	_ = os.MkdirAll(workDir, 0o750)

	timeout := time.Duration(req.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 45*time.Second {
		timeout = 20 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmdBin := findHostBin(req.Command, filepath.Join(workDir, req.Command))
	cmd := exec.CommandContext(runCtx, cmdBin, req.Args...)
	cmd.Dir = workDir
	envList := []string{"PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + workDir}
	for k, v := range req.EnvVars {
		if strings.TrimSpace(k) != "" && !strings.ContainsAny(k, "=\x00") {
			envList = append(envList, k+"="+v)
		}
	}
	cmd.Env = envList

	t0 := time.Now()
	out, err := cmd.CombinedOutput()
	dur := max(int64(1), time.Since(t0).Milliseconds())
	exitCode := 0
	if err != nil {
		exitCode = 1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
	}
	summary := strings.TrimSpace(string(out))
	for _, sk := range req.SecretKeys {
		if sv := req.EnvVars[sk]; sv != "" {
			summary = strings.ReplaceAll(summary, sv, "[REDACTED]")
		}
	}
	if len(summary) > 512 {
		summary = summary[:512] + "..."
	}
	return RunScheduledTaskResp{
		EnvID:         req.EnvID,
		TaskID:        req.TaskID,
		ExitCode:      exitCode,
		DurationMS:    dur,
		OutputSummary: summary,
	}, nil
}

func (ha *HostAgent) rpcTeardownEnvironment(_ context.Context, req TeardownEnvironmentReq) (TeardownEnvironmentResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return TeardownEnvironmentResp{}, err
	}
	if req.Epoch > 0 {
		if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
			return TeardownEnvironmentResp{}, err
		}
	}

	var procsToStop []string
	var envDomain string
	ha.mu.Lock()
	if st, ok := ha.envs[req.EnvID]; ok {
		envDomain = strings.ToLower(strings.TrimSpace(st.Domain))
		if st.ActiveProcName != "" {
			procsToStop = append(procsToStop, st.ActiveProcName)
		}
		if st.CanaryProcName != "" {
			procsToStop = append(procsToStop, st.CanaryProcName)
		}
		for _, cand := range st.StagedCandidates {
			if cand.ProcName != "" {
				procsToStop = append(procsToStop, cand.ProcName)
			}
		}
		for _, w := range st.Workers {
			procsToStop = append(procsToStop, workerProcName(req.EnvID, w.WorkerID))
		}
		delete(ha.envs, req.EnvID)
	}
	delete(ha.layouts, req.EnvID)
	if fwd, ok := ha.l4Forwarders[req.EnvID]; ok {
		if fwd.tcpLn != nil {
			_ = fwd.tcpLn.Close()
		}
		if fwd.udpPC != nil {
			_ = fwd.udpPC.Close()
		}
		delete(ha.l4Forwarders, req.EnvID)
	}
	ha.removeCustomL4ForEnvLocked(req.EnvID)
	if ha.defaultHostEnvID == req.EnvID {
		ha.defaultHostEnvID = ""
	}
	if ha.defaultTCPEnvID == req.EnvID {
		ha.defaultTCPEnvID = ""
		ha.tcpTarget.Store("")
	}
	if ha.defaultUDPEnvID == req.EnvID {
		ha.defaultUDPEnvID = ""
		ha.udpTarget.Store("")
	}
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	for _, pName := range procsToStop {
		ha.stopCandidate(pName)
	}
	_ = ha.EdgeProxy.RemoveRoute("route-" + sanitizeID(req.EnvID))
	if envDomain != "" {
		ha.sniMu.Lock()
		delete(ha.sniCerts, envDomain)
		delete(ha.sniCertPEMs, envDomain)
		ha.persistSNICertsLocked()
		ha.sniMu.Unlock()
	}
	if req.PurgeFiles {
		_ = os.RemoveAll(filepath.Join(ha.HostDir, "envs", req.EnvID))
	}
	return TeardownEnvironmentResp{
		EnvID:            req.EnvID,
		StoppedProcesses: len(procsToStop),
		Removed:          true,
	}, nil
}

func (ha *HostAgent) rpcRestartEnvironment(ctx context.Context, req RestartEnvironmentReq) (RestartEnvironmentResp, error) {
	t0 := time.Now()
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return RestartEnvironmentResp{}, err
	}
	cleanRuntimeUser := strings.TrimSpace(req.RuntimeUser)
	if cleanRuntimeUser != "" {
		if err := validateSafeAgentID(cleanRuntimeUser, "runtime_user"); err != nil {
			return RestartEnvironmentResp{}, err
		}
		if strings.EqualFold(cleanRuntimeUser, "root") && !req.AllowRoot {
			return RestartEnvironmentResp{}, rpc.NewError(rpc.CodePermissionDenied, "runtime_user cannot be root (UID 0) when allow_root is false")
		}
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return RestartEnvironmentResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return RestartEnvironmentResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	st := rl.State()
	activeRel := defaultIfEmpty(envState.ActiveReleaseID, st.ActiveReleaseID)
	relRec, exists := st.Releases[activeRel]
	prevProc := envState.ActiveProcName
	canaryRel := envState.CanaryReleaseID
	canaryPct := envState.CanaryWeightPct
	canaryCand := candidateInstance{
		ProcName:  envState.CanaryProcName,
		HTTPAddr:  envState.CanaryHTTPAddr,
		TCPAddr:   envState.CanaryTCPAddr,
		UDPAddr:   envState.CanaryUDPAddr,
		Domain:    envState.Domain,
		Protocols: slices.Clone(envState.CanaryProtocols),
	}
	dom := defaultIfEmpty(req.Domain, envState.Domain)
	saved := envState.ReleaseSpecs[activeRel]
	ha.mu.Unlock()

	if activeRel == "" || !exists {
		return RestartEnvironmentResp{}, rpc.NewErrorf(rpc.CodeConflict, "environment %s has no active release to restart", req.EnvID)
	}

	envVars := req.EnvVars
	secretKeys := req.SecretKeys
	allowRoot := req.AllowRoot
	runtimeUser := defaultIfEmpty(cleanRuntimeUser, saved.RuntimeUser)
	if len(envVars) == 0 && len(saved.EnvVars) > 0 {
		envVars = cloneMap(saved.EnvVars)
		secretKeys = slices.Clone(saved.SecretKeys)
		allowRoot = allowRoot || saved.AllowRoot
	}
	if os.Geteuid() == 0 && !allowRoot && runtimeUser == "" {
		return RestartEnvironmentResp{}, rpc.NewError(rpc.CodePermissionDenied, "refusing to execute customer workload as root (UID 0) without dedicated runtime user")
	}

	cand, err := ha.startCandidateProcess(ctx, req.EnvID, activeRel, relRec.Profile, envVars, secretKeys, dom, allowRoot, runtimeUser)
	if err != nil {
		return RestartEnvironmentResp{}, rpc.WrapError(rpc.CodeInternal, "graceful restart process launch failed: "+err.Error(), err)
	}
	summary, err := ha.verifyMultiProtocolHealth(ctx, cand, relRec.Profile, envVars)
	if err != nil {
		logTail := ha.collectScrubbedLogTail(cand.ProcName, envVars, secretKeys, 12)
		ha.stopCandidate(cand.ProcName)
		return RestartEnvironmentResp{}, rpc.WrapError(rpc.CodeConflict, "graceful restart aborted (new process unhealthy): "+err.Error()+logTail, err)
	}

	var tcpEdge, udpEdge string
	if canaryRel != "" && canaryPct > 0 && canaryPct < 100 && canaryCand.HTTPAddr != "" {
		if err := ha.upsertWeightedCanaryPool(req.EnvID, dom, activeRel, cand, canaryRel, canaryCand, canaryPct); err != nil {
			ha.stopCandidate(cand.ProcName)
			return RestartEnvironmentResp{}, rpc.WrapError(rpc.CodeInternal, "preserve weighted canary pool failed", err)
		}
		tcpEdge = envState.TCPEdgeListenAddr
		udpEdge = envState.UDPEdgeListenAddr
	} else {
		tcpEdge, udpEdge, err = ha.switchEdgeTraffic(req.EnvID, dom, activeRel, cand)
		if err != nil {
			ha.stopCandidate(cand.ProcName)
			return RestartEnvironmentResp{}, rpc.WrapError(rpc.CodeInternal, "edge proxy switch failed", err)
		}
	}

	ha.mu.Lock()
	envState.ActiveReleaseID = activeRel
	envState.ActiveProcName = cand.ProcName
	envState.ActiveHTTPAddr = cand.HTTPAddr
	envState.ActiveTCPAddr = cand.TCPAddr
	envState.ActiveUDPAddr = cand.UDPAddr
	envState.ActiveProtocols = slices.Clone(cand.Protocols)
	envState.TCPEdgeListenAddr = tcpEdge
	envState.UDPEdgeListenAddr = udpEdge
	if dom != "" {
		envState.Domain = dom
	}
	envState.ReleaseSpecs[activeRel] = savedReleaseSpec{
		EnvVars:     cloneMap(envVars),
		SecretKeys:  slices.Clone(secretKeys),
		Domain:      dom,
		AllowRoot:   allowRoot,
		RuntimeUser: runtimeUser,
	}
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	if prevProc != "" && prevProc != cand.ProcName {
		go func(oldName string) {
			time.Sleep(100 * time.Millisecond)
			ha.stopCandidate(oldName)
		}(prevProc)
	}

	return RestartEnvironmentResp{
		EnvID:           req.EnvID,
		ActiveReleaseID: activeRel,
		Epoch:           req.Epoch,
		HTTPAddr:        ha.HTTPAddr,
		HTTPSAddr:       ha.HTTPSAddr,
		ElapsedMillis:   max(int64(1), time.Since(t0).Milliseconds()),
		HealthSummary:   summary,
		RestartedAt:     time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcSetCanaryTraffic(_ context.Context, req SetCanaryTrafficReq) (SetCanaryTrafficResp, error) {
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return SetCanaryTrafficResp{}, err
	}
	if err := validateSafeAgentID(req.CanaryReleaseID, "canary_release_id"); err != nil {
		return SetCanaryTrafficResp{}, err
	}
	if req.WeightPct <= 0 || req.WeightPct >= 100 {
		return SetCanaryTrafficResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "canary weight_pct must be between 1 and 99 (got %d)", req.WeightPct)
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return SetCanaryTrafficResp{}, err
	}

	ha.mu.Lock()
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	activeRel := envState.ActiveReleaseID
	activeCand := candidateInstance{
		ProcName:  envState.ActiveProcName,
		HTTPAddr:  envState.ActiveHTTPAddr,
		TCPAddr:   envState.ActiveTCPAddr,
		UDPAddr:   envState.ActiveUDPAddr,
		Domain:    envState.Domain,
		Protocols: slices.Clone(envState.ActiveProtocols),
	}
	dom := defaultIfEmpty(req.Domain, envState.Domain)
	var canaryCand candidateInstance
	var found bool
	var oldCanaryProc string
	if envState.CanaryReleaseID == req.CanaryReleaseID && envState.CanaryHTTPAddr != "" {
		canaryCand = candidateInstance{
			ProcName:  envState.CanaryProcName,
			HTTPAddr:  envState.CanaryHTTPAddr,
			TCPAddr:   envState.CanaryTCPAddr,
			UDPAddr:   envState.CanaryUDPAddr,
			Domain:    dom,
			Protocols: slices.Clone(envState.CanaryProtocols),
		}
		found = true
	} else if staged, ok := envState.StagedCandidates[req.CanaryReleaseID]; ok {
		canaryCand = staged
		found = true
		oldCanaryProc = envState.CanaryProcName
	}
	ha.mu.Unlock()

	if activeRel == "" || activeCand.HTTPAddr == "" {
		return SetCanaryTrafficResp{}, rpc.NewError(rpc.CodeConflict, "active serving release required before splitting canary traffic")
	}
	if !found {
		return SetCanaryTrafficResp{}, rpc.NewErrorf(rpc.CodeConflict, "canary release %s is not staged as a verified candidate", req.CanaryReleaseID)
	}

	if err := ha.upsertWeightedCanaryPool(req.EnvID, dom, activeRel, activeCand, req.CanaryReleaseID, canaryCand, req.WeightPct); err != nil {
		return SetCanaryTrafficResp{}, rpc.WrapError(rpc.CodeInternal, "configure weighted canary pool failed", err)
	}

	ha.mu.Lock()
	envState.CanaryReleaseID = req.CanaryReleaseID
	envState.CanaryWeightPct = req.WeightPct
	envState.CanaryProcName = canaryCand.ProcName
	envState.CanaryHTTPAddr = canaryCand.HTTPAddr
	envState.CanaryTCPAddr = canaryCand.TCPAddr
	envState.CanaryUDPAddr = canaryCand.UDPAddr
	envState.CanaryProtocols = slices.Clone(canaryCand.Protocols)
	if dom != "" {
		envState.Domain = dom
	}
	delete(envState.StagedCandidates, req.CanaryReleaseID)
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	if oldCanaryProc != "" && oldCanaryProc != canaryCand.ProcName && oldCanaryProc != activeCand.ProcName {
		go func(proc string) {
			time.Sleep(100 * time.Millisecond)
			ha.stopCandidate(proc)
		}(oldCanaryProc)
	}

	return SetCanaryTrafficResp{
		EnvID:           req.EnvID,
		ActiveReleaseID: activeRel,
		CanaryReleaseID: req.CanaryReleaseID,
		ActiveWeightPct: 100 - req.WeightPct,
		CanaryWeightPct: req.WeightPct,
		HTTPAddr:        ha.HTTPAddr,
		HTTPSAddr:       ha.HTTPSAddr,
	}, nil
}

func (ha *HostAgent) rpcPromoteCanary(_ context.Context, req PromoteCanaryReq) (PromoteCanaryResp, error) {
	t0 := time.Now()
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return PromoteCanaryResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return PromoteCanaryResp{}, err
	}

	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return PromoteCanaryResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	canaryRel := envState.CanaryReleaseID
	canaryCand := candidateInstance{
		ProcName:  envState.CanaryProcName,
		HTTPAddr:  envState.CanaryHTTPAddr,
		TCPAddr:   envState.CanaryTCPAddr,
		UDPAddr:   envState.CanaryUDPAddr,
		Domain:    defaultIfEmpty(req.Domain, envState.Domain),
		Protocols: slices.Clone(envState.CanaryProtocols),
	}
	prevProc := envState.ActiveProcName
	dom := defaultIfEmpty(req.Domain, envState.Domain)
	ha.mu.Unlock()

	if canaryRel == "" || canaryCand.HTTPAddr == "" {
		return PromoteCanaryResp{}, rpc.NewError(rpc.CodeConflict, "no active canary release staged for promotion")
	}

	if _, err := rl.ActivateRelease(canaryRel, req.Epoch); err != nil {
		if errors.Is(err, deploy.ErrStaleReleaseEpoch) {
			return PromoteCanaryResp{}, rpc.WrapError(rpc.CodeConflict, "stale release epoch", rpc.ErrStaleEpoch)
		}
		return PromoteCanaryResp{}, rpc.WrapError(rpc.CodeConflict, "promote canary symlink failed", err)
	}

	tcpEdge, udpEdge, err := ha.switchEdgeTraffic(req.EnvID, dom, canaryRel, canaryCand)
	if err != nil {
		return PromoteCanaryResp{}, rpc.WrapError(rpc.CodeInternal, "promote canary edge switch failed", err)
	}

	ha.mu.Lock()
	envState.ActiveReleaseID = canaryRel
	envState.ActiveProcName = canaryCand.ProcName
	envState.ActiveHTTPAddr = canaryCand.HTTPAddr
	envState.ActiveTCPAddr = canaryCand.TCPAddr
	envState.ActiveUDPAddr = canaryCand.UDPAddr
	envState.ActiveProtocols = slices.Clone(canaryCand.Protocols)
	envState.CanaryReleaseID = ""
	envState.CanaryWeightPct = 0
	envState.CanaryProcName = ""
	envState.CanaryHTTPAddr = ""
	envState.CanaryTCPAddr = ""
	envState.CanaryUDPAddr = ""
	envState.CanaryProtocols = nil
	envState.TCPEdgeListenAddr = tcpEdge
	envState.UDPEdgeListenAddr = udpEdge
	if dom != "" {
		envState.Domain = dom
	}
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	if prevProc != "" && prevProc != canaryCand.ProcName {
		go func(oldName string) {
			time.Sleep(100 * time.Millisecond)
			ha.stopCandidate(oldName)
		}(prevProc)
	}

	return PromoteCanaryResp{
		EnvID:            req.EnvID,
		ActiveReleaseID:  canaryRel,
		Epoch:            req.Epoch,
		CurrentSchemaVer: rl.State().CurrentSchemaVer,
		HTTPAddr:         ha.HTTPAddr,
		HTTPSAddr:        ha.HTTPSAddr,
		TCPEdgeAddr:      tcpEdge,
		UDPEdgeAddr:      udpEdge,
		ElapsedMillis:    max(int64(1), time.Since(t0).Milliseconds()),
		PromotedAt:       time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcAbortCanary(_ context.Context, req AbortCanaryReq) (AbortCanaryResp, error) {
	t0 := time.Now()
	if err := validateSafeAgentID(req.EnvID, "env_id"); err != nil {
		return AbortCanaryResp{}, err
	}
	if _, err := ha.EpochFence.VerifyAndAdvance("env:"+req.EnvID, req.Epoch); err != nil {
		return AbortCanaryResp{}, err
	}

	ha.mu.Lock()
	envState := ha.envStateLocked(req.EnvID, req.Domain)
	activeRel := envState.ActiveReleaseID
	activeCand := candidateInstance{
		ProcName:  envState.ActiveProcName,
		HTTPAddr:  envState.ActiveHTTPAddr,
		TCPAddr:   envState.ActiveTCPAddr,
		UDPAddr:   envState.ActiveUDPAddr,
		Domain:    defaultIfEmpty(req.Domain, envState.Domain),
		Protocols: slices.Clone(envState.ActiveProtocols),
	}
	abortedCanaryID := envState.CanaryReleaseID
	canaryProc := envState.CanaryProcName
	dom := defaultIfEmpty(req.Domain, envState.Domain)
	ha.mu.Unlock()

	if activeRel != "" && activeCand.HTTPAddr != "" {
		if _, _, err := ha.switchEdgeTraffic(req.EnvID, dom, activeRel, activeCand); err != nil {
			return AbortCanaryResp{}, rpc.WrapError(rpc.CodeInternal, "restore stable edge traffic failed", err)
		}
	}

	ha.mu.Lock()
	envState.CanaryReleaseID = ""
	envState.CanaryWeightPct = 0
	envState.CanaryProcName = ""
	envState.CanaryHTTPAddr = ""
	envState.CanaryTCPAddr = ""
	envState.CanaryUDPAddr = ""
	envState.CanaryProtocols = nil
	ha.persistEnvsLocked()
	ha.mu.Unlock()

	if canaryProc != "" && canaryProc != activeCand.ProcName {
		go func(oldName string) {
			time.Sleep(100 * time.Millisecond)
			ha.stopCandidate(oldName)
		}(canaryProc)
	}

	return AbortCanaryResp{
		EnvID:           req.EnvID,
		ActiveReleaseID: activeRel,
		AbortedCanaryID: abortedCanaryID,
		ElapsedMillis:   max(int64(1), time.Since(t0).Milliseconds()),
		AbortedAt:       time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) upsertWeightedCanaryPool(
	envID, dom, activeRel string,
	activeCand candidateInstance,
	canaryRel string,
	canaryCand candidateInstance,
	canaryWeightPct int,
) error {
	poolName := "pool-" + sanitizeID(envID)
	allowWS := true
	activeWeight := max(1, 100-canaryWeightPct)
	canaryWeight := max(1, canaryWeightPct)
	poolCfg := proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerWeighted,
		AllowWebSocketUpgrade: true,
		Backends: []proxy.BackendConfig{
			{
				ID:     defaultIfEmpty(activeCand.ProcName, activeRel),
				URL:    "http://" + activeCand.HTTPAddr,
				Weight: activeWeight,
			},
			{
				ID:     defaultIfEmpty(canaryCand.ProcName, canaryRel),
				URL:    "http://" + canaryCand.HTTPAddr,
				Weight: canaryWeight,
			},
		},
	}
	if err := ha.EdgeProxy.UpsertPool(poolCfg); err != nil {
		return err
	}

	routeCfg := proxy.RouteConfig{
		ID:                    "route-" + sanitizeID(envID),
		Priority:              100,
		Hosts:                 ha.routeHostsForEnv(envID, dom),
		PathPrefix:            "/",
		Pool:                  poolName,
		AllowWebSocketUpgrade: &allowWS,
	}
	return ha.EdgeProxy.UpsertRoute(routeCfg)
}

// BuildPortableEnvironmentFiles generates self-contained systemd, Caddy, manifest, and POSIX launcher files
// for running an exported customer application with zero RawXForge runtime or agent dependency.
func BuildPortableEnvironmentFiles(
	envID, dom, activeRel string,
	prof deploy.DeploymentProfile,
	releaseSHA256, persistentSHA256 string,
) map[string]string {
	cleanEntry := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(prof.Entrypoint)), "/")
	var argParts []string
	for _, a := range prof.Args {
		if strings.TrimSpace(a) != "" {
			argParts = append(argParts, fmt.Sprintf("%q", a))
		}
	}
	joinedArgs := strings.Join(argParts, " ")

	systemdExec := "/srv/app/current/" + cleanEntry
	shellExec := `"$APP_ROOT/current/` + cleanEntry + `"`
	portableRT := ""
	if rt := strings.TrimSpace(prof.Metadata["runtime_binary"]); rt != "" {
		portableRT = filepath.Base(rt)
		if joinedArgs != "" {
			systemdExec = "/usr/bin/env " + portableRT + " " + joinedArgs + " " + systemdExec
			shellExec = "/usr/bin/env " + portableRT + " " + joinedArgs + " " + shellExec
		} else {
			systemdExec = "/usr/bin/env " + portableRT + " " + systemdExec
			shellExec = "/usr/bin/env " + portableRT + " " + shellExec
		}
	} else if joinedArgs != "" {
		systemdExec = systemdExec + " " + joinedArgs
		shellExec = shellExec + " " + joinedArgs
	}

	systemdUnit := fmt.Sprintf(`[Unit]
Description=Customer Standalone Application (%s)
After=network.target

[Service]
Type=simple
User=appuser
WorkingDirectory=/srv/app/current
EnvironmentFile=-/etc/app/%s.env
Environment=PORT=8080
Environment=DATA_DIR=/srv/app/shared/data
ExecStart=%s
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
`, envID, envID, systemdExec)

	caddySnippet := fmt.Sprintf(`%s {
    reverse_proxy 127.0.0.1:8080
    encode zstd gzip
}
`, defaultIfEmpty(dom, "app.example.com"))

	chmodLine := ""
	if portableRT == "" && cleanEntry != "" {
		chmodLine = fmt.Sprintf("chmod +x \"$APP_ROOT/current/%s\" 2>/dev/null || true\n", cleanEntry)
	}

	shellRunner := fmt.Sprintf(`#!/bin/sh
# Standalone Launcher — Zero RawXForge Dependency Required
set -eu
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BUNDLE_DIR=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
APP_ROOT="${APP_ROOT:-$BUNDLE_DIR/runtime}"
mkdir -p "$APP_ROOT"
if [ ! -d "$APP_ROOT/current" ] && [ -f "$BUNDLE_DIR/release_current.tar.gz" ]; then
  mkdir -p "$APP_ROOT/current"
  tar -xzf "$BUNDLE_DIR/release_current.tar.gz" -C "$APP_ROOT/current"
fi
if [ ! -d "$APP_ROOT/shared" ]; then
  mkdir -p "$APP_ROOT/shared/data"
  if [ -f "$BUNDLE_DIR/persistent_shared.tar.gz" ]; then
    tar -xzf "$BUNDLE_DIR/persistent_shared.tar.gz" -C "$APP_ROOT/shared"
  fi
fi
if [ -f "$BUNDLE_DIR/config.env" ]; then
  set -a
  . "$BUNDLE_DIR/config.env"
  set +a
elif [ -f "/etc/app/%s.env" ]; then
  set -a
  . "/etc/app/%s.env"
  set +a
fi
export HOST="${HOST:-127.0.0.1}"
export PORT="${PORT:-8080}"
export DATA_DIR="${DATA_DIR:-$APP_ROOT/shared/data}"
export HOME="${HOME:-$APP_ROOT/shared}"
export SCHEMA_VERSION="${SCHEMA_VERSION:-%d}"
export MIN_SCHEMA_VERSION="${MIN_SCHEMA_VERSION:-%d}"
export RELEASE_VERSION="${RELEASE_VERSION:-%s}"
mkdir -p "$DATA_DIR"
%scd "$APP_ROOT/current"
exec %s
`, envID, envID, max(1, prof.AppSchemaVersion), max(1, prof.MinSchemaVersion), defaultIfEmpty(activeRel, "standalone"), chmodLine, shellExec)

	manifestDoc := map[string]any{
		"env_id":            envID,
		"domain":            defaultIfEmpty(dom, "app.example.com"),
		"active_release_id": activeRel,
		"framework":         prof.Ecosystem,
		"profile_name":      prof.Name,
		"entrypoint":        cleanEntry,
		"runtime_binary":    portableRT,
		"args":              prof.Args,
		"health_path":       defaultIfEmpty(prof.HealthPath, "/healthz"),
		"release_sha256":    releaseSHA256,
		"persistent_sha256": persistentSHA256,
	}
	manifestBytes, _ := json.MarshalIndent(manifestDoc, "", "  ")

	return map[string]string{
		"systemd/app.service":   systemdUnit,
		"proxy/Caddyfile":       caddySnippet,
		"bin/run-standalone.sh": shellRunner,
		"release_manifest.json": string(manifestBytes) + "\n",
	}
}

func (ha *HostAgent) rpcExportEnvironment(_ context.Context, req ExportEnvironmentReq) (ExportEnvironmentResp, error) {
	ha.mu.Lock()
	rl, err := ha.layoutLocked(req.EnvID)
	if err != nil {
		ha.mu.Unlock()
		return ExportEnvironmentResp{}, err
	}
	envState := ha.envStateLocked(req.EnvID, "")
	dom := envState.Domain
	ha.mu.Unlock()

	st := rl.State()
	activeRel := st.ActiveReleaseID
	var prof deploy.DeploymentProfile
	if rec, ok := st.Releases[activeRel]; ok {
		prof = rec.Profile
	}

	var relBytes []byte
	var relSHA string
	if activeRel != "" {
		relDir := filepath.Join(ha.HostDir, "envs", req.EnvID, "releases", activeRel)
		relFiles := make(map[string][]byte)
		_ = filepath.WalkDir(relDir, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			if rel, rerr := filepath.Rel(relDir, p); rerr == nil {
				if b, ferr := os.ReadFile(p); ferr == nil {
					relFiles[filepath.ToSlash(rel)] = b
				}
			}
			return nil
		})
		if len(relFiles) > 0 {
			relBytes, relSHA, _ = profiles.CreateDeterministicTarGz(relFiles)
		}
	}

	sharedFiles := make(map[string][]byte)
	_ = filepath.WalkDir(rl.SharedDir(), func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if rel, rerr := filepath.Rel(rl.SharedDir(), p); rerr == nil && !strings.HasSuffix(rel, ".lock") {
			if b, ferr := os.ReadFile(p); ferr == nil {
				sharedFiles[filepath.ToSlash(rel)] = b
			}
		}
		return nil
	})
	tarBytes, shaHex, _ := profiles.CreateDeterministicTarGz(sharedFiles)

	return ExportEnvironmentResp{
		EnvID:             req.EnvID,
		ActiveReleaseID:   activeRel,
		StandaloneFiles:   BuildPortableEnvironmentFiles(req.EnvID, dom, activeRel, prof, relSHA, shaHex),
		ReleaseArchive:    relBytes,
		ReleaseSHA256:     relSHA,
		ReleaseProfile:    prof,
		PersistentArchive: tarBytes,
		PersistentSHA256:  shaHex,
	}, nil
}

func (ha *HostAgent) rpcUpdateAuthorizedTokens(_ context.Context, req UpdateAuthorizedTokensReq) (UpdateAuthorizedTokensResp, error) {
	if err := ha.SetAuthorizedTokenHashes(req.TokenHashesSHA256); err != nil {
		return UpdateAuthorizedTokensResp{}, err
	}
	ha.tokenMu.RLock()
	cnt := len(ha.validTokens)
	ha.tokenMu.RUnlock()
	return UpdateAuthorizedTokensResp{
		HostID:           ha.HostID,
		ActiveTokenCount: cnt,
		UpdatedAt:        time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcDetachHost(_ context.Context, req DetachHostReq) (DetachHostResp, error) {
	now := time.Now().UTC()
	ha.mu.Lock()
	activeEnvs := make([]string, 0, len(ha.envs))
	for envID, st := range ha.envs {
		if st != nil && st.ActiveReleaseID != "" {
			activeEnvs = append(activeEnvs, envID)
		}
	}
	sort.Strings(activeEnvs)
	ha.mu.Unlock()

	runningProcs := 0
	for _, p := range ha.Supervisor.List() {
		if p.State == pm.StateRunning {
			runningProcs++
		}
	}

	detachDoc := map[string]any{
		"host_id":             ha.HostID,
		"detached_at":         now.Format(time.RFC3339),
		"reason":              strings.TrimSpace(req.Reason),
		"active_envs":         activeEnvs,
		"managed_process_cnt": runningProcs,
	}
	if raw, err := json.MarshalIndent(detachDoc, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(ha.HostDir, "detached_at.json"), append(raw, '\n'), 0o600)
	}
	if err := ha.SetAuthorizedTokenHashes([]string{}); err != nil {
		return DetachHostResp{}, err
	}
	return DetachHostResp{
		HostID:            ha.HostID,
		Detached:          true,
		ActiveEnvs:        activeEnvs,
		ManagedProcessCnt: runningProcs,
		DetachedAt:        now,
	}, nil
}

func lookupRuntimeUserUIDGID(username string, allowRoot bool) (int, int, error) {
	clean := strings.TrimSpace(username)
	if u, err := user.Lookup(clean); err == nil && u != nil {
		uid, uerr := strconv.Atoi(u.Uid)
		gid, gerr := strconv.Atoi(u.Gid)
		if uerr == nil && gerr == nil {
			if uid == 0 && !allowRoot {
				return 0, 0, errors.New("runtime_user resolves to UID 0 while allow_root is false")
			}
			return uid, gid, nil
		}
	}
	raw, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return 0, 0, fmt.Errorf("lookup runtime_user %q: %w", clean, err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) >= 4 && fields[0] == clean {
			uid, uerr := strconv.Atoi(fields[2])
			gid, gerr := strconv.Atoi(fields[3])
			if uerr != nil || gerr != nil {
				return 0, 0, fmt.Errorf("invalid UID/GID in /etc/passwd for %q", clean)
			}
			if uid == 0 && !allowRoot {
				return 0, 0, errors.New("runtime_user resolves to UID 0 while allow_root is false")
			}
			return uid, gid, nil
		}
	}
	return 0, 0, fmt.Errorf("runtime_user %q not found on host", clean)
}

func prepareNonRootEnvironmentPermissions(hostDir, envID, relDir, pyCacheDir string, uid, gid int) {
	// Grant traverse-only (0711) on hostDir & envs root so unprivileged runtime_user can chdir
	// into its own release directory without listing or reading HostAgent secrets (tokens.json, agent_key.pem, pm/, rpc/).
	for _, dir := range []string{
		hostDir,
		filepath.Join(hostDir, "envs"),
		filepath.Join(hostDir, "envs", envID),
		filepath.Join(hostDir, "envs", envID, "releases"),
	} {
		_ = os.Chmod(dir, 0o711)
	}
	_ = os.Chmod(pyCacheDir, 0o777)

	// Keep immutable release directory owned by root:root (0:0) with read+exec permissions (0755/0644)
	// so runtime_user can execute code read-only while kernel DAC blocks in-place file self-mutation.
	_ = filepath.WalkDir(relDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o755)
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			if info.Mode()&0o111 != 0 {
				_ = os.Chmod(p, 0o755)
			} else {
				_ = os.Chmod(p, 0o644)
			}
		}
		return nil
	})

	// Grant runtime_user full ownership of persistent envs/<envID>/shared/* directories and files.
	sharedRoot := filepath.Join(hostDir, "envs", envID, "shared")
	for _, sub := range []string{"data", "uploads", "db", "storage", "views"} {
		_ = os.MkdirAll(filepath.Join(sharedRoot, sub), 0o750)
	}
	_ = filepath.WalkDir(sharedRoot, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		_ = os.Chown(p, uid, gid)
		if d.IsDir() {
			_ = os.Chmod(p, 0o750)
		} else {
			_ = os.Chmod(p, 0o640)
		}
		return nil
	})
}

func (ha *HostAgent) startCandidateProcess(
	ctx context.Context,
	envID, releaseID string,
	prof deploy.DeploymentProfile,
	envVars map[string]string,
	secretKeys []string,
	dom string,
	allowRoot bool,
	runtimeUser string,
) (candidateInstance, error) {
	relDir := filepath.Join(ha.HostDir, "envs", envID, "releases", releaseID)
	sharedDataDir := filepath.Join(ha.HostDir, "envs", envID, "shared", "data")
	_ = os.MkdirAll(sharedDataDir, 0o750)

	httpAddr, err := reserveTCPAddr()
	if err != nil {
		return candidateInstance{}, err
	}
	var tcpAddr, udpAddr string
	if prof.Ecosystem == domain.FrameworkNexosJS {
		// NexosJs binds RawNode Unified HTTP, TCP, and UDP on the same numeric port
		if hasProto(prof.NetworkProtocols, "tcp") {
			tcpAddr = httpAddr
		}
		if hasProto(prof.NetworkProtocols, "udp") {
			udpAddr = httpAddr
		}
	} else {
		if hasProto(prof.NetworkProtocols, "tcp") {
			tcpAddr, err = reserveTCPAddr()
			if err != nil {
				return candidateInstance{}, err
			}
		}
		if hasProto(prof.NetworkProtocols, "udp") {
			udpAddr, err = reserveUDPAddr()
			if err != nil {
				return candidateInstance{}, err
			}
		}
	}

	binPath := filepath.Join(relDir, filepath.FromSlash(prof.Entrypoint))
	procName := fmt.Sprintf("wl-%s-%s-%d", sanitizeID(envID), sanitizeID(releaseID), ha.procSeq.Add(1))

	mergedEnv := cloneMap(envVars)
	mergedEnv["PATH"] = "/usr/local/opt/php@8.4/bin:/usr/local/opt/php@8.4/sbin:/Library/Frameworks/Python.framework/Versions/3.12/bin:/usr/local/bin:/usr/bin:/bin"
	mergedEnv["HOME"] = filepath.Join(ha.HostDir, "envs", envID, "shared")
	mergedEnv["TMPDIR"] = os.TempDir()
	mergedEnv["PORT"] = strings.TrimPrefix(httpAddr, "127.0.0.1:")
	if tcpAddr != "" {
		mergedEnv["TCP_PORT"] = strings.TrimPrefix(tcpAddr, "127.0.0.1:")
	} else {
		delete(mergedEnv, "TCP_PORT")
	}
	if udpAddr != "" {
		mergedEnv["UDP_PORT"] = strings.TrimPrefix(udpAddr, "127.0.0.1:")
	} else {
		delete(mergedEnv, "UDP_PORT")
	}
	pyCacheDir := filepath.Join(ha.HostDir, "pycache")
	_ = os.MkdirAll(pyCacheDir, 0o700)
	mergedEnv["DATA_DIR"] = sharedDataDir
	mergedEnv["PYTHONPYCACHEPREFIX"] = pyCacheDir
	mergedEnv["SCHEMA_VERSION"] = fmt.Sprintf("%d", max(1, prof.AppSchemaVersion))
	mergedEnv["MIN_SCHEMA_VERSION"] = fmt.Sprintf("%d", max(1, prof.MinSchemaVersion))
	if allowRoot {
		mergedEnv["ALLOW_ROOT_FIXTURE"] = "true"
	}
	if mergedEnv["RELEASE_VERSION"] == "" {
		mergedEnv["RELEASE_VERSION"] = releaseID
	}

	cmd := binPath
	var cmdArgs []string
	if prof.Metadata != nil && strings.TrimSpace(prof.Metadata["runtime_binary"]) != "" {
		cmd = findHostBin(strings.TrimSpace(prof.Metadata["runtime_binary"]))
		cmdArgs = append(cmdArgs, prof.Args...)
		cmdArgs = append(cmdArgs, binPath)
	} else {
		cmdArgs = append(cmdArgs, prof.Args...)
	}

	cleanRuntimeUser := strings.TrimSpace(runtimeUser)
	if os.Geteuid() == 0 && cleanRuntimeUser != "" {
		uid, gid, uerr := lookupRuntimeUserUIDGID(cleanRuntimeUser, allowRoot)
		if uerr != nil {
			return candidateInstance{}, uerr
		}
		prepareNonRootEnvironmentPermissions(ha.HostDir, envID, relDir, pyCacheDir, uid, gid)
		runuserBin := findHostBin("runuser", "/usr/sbin/runuser", "/sbin/runuser")
		if runuserBin == "" {
			return candidateInstance{}, errors.New("runuser executable required on host to drop privileges to runtime_user")
		}
		cmdArgs = append([]string{"-u", cleanRuntimeUser, "--", cmd}, cmdArgs...)
		cmd = runuserBin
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
			GracePeriod:      800 * time.Millisecond,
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
		ProcName:  procName,
		HTTPAddr:  httpAddr,
		TCPAddr:   tcpAddr,
		UDPAddr:   udpAddr,
		Domain:    dom,
		Protocols: slices.Clone(prof.NetworkProtocols),
	}, nil
}

func (ha *HostAgent) verifyMultiProtocolHealth(
	ctx context.Context,
	cand candidateInstance,
	prof deploy.DeploymentProfile,
	envVars map[string]string,
) (string, error) {
	healthPath := strings.TrimSpace(prof.HealthPath)
	if healthPath == "" {
		healthPath = "/healthz"
	}
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}
	timeout := prof.HealthTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	if (runtime.GOARCH == "arm64" || runtime.GOOS == "linux") && timeout < 45*time.Second {
		timeout = 45 * time.Second
	}
	httpCli := &http.Client{Timeout: 1200 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	var lastErr error
	consecutive503 := 0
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
			if resp.StatusCode == http.StatusServiceUnavailable {
				consecutive503++
				if consecutive503 >= 2 {
					return "", lastErr
				}
			}
		} else {
			lastErr = err
		}
		time.Sleep(40 * time.Millisecond)
	}
	if lastErr != nil {
		return "", fmt.Errorf("candidate HTTP health failed: %w", lastErr)
	}

	parts := []string{"http=ok"}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	// NexosJs management plane auth check (401 unauthenticated, 200 authenticated)
	if prof.Ecosystem == domain.FrameworkNexosJS {
		unauthReq, _ := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+cand.HTTPAddr+"/internal/nexos/overview", nil)
		if uresp, uerr := httpCli.Do(unauthReq); uerr == nil {
			_ = uresp.Body.Close()
			if uresp.StatusCode != http.StatusUnauthorized {
				return "", fmt.Errorf("NexosJs management overview expected 401 unauthorized, got %d", uresp.StatusCode)
			}
		}
		mgmtTok := envVars["NEXOS_MANAGEMENT_TOKEN"]
		if mgmtTok == "" {
			mgmtTok = "nexos-forge-mgmt-token"
		}
		authReq, _ := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+cand.HTTPAddr+"/internal/nexos/overview", nil)
		authReq.Header.Set("Authorization", "Bearer "+mgmtTok)
		if aresp, aerr := httpCli.Do(authReq); aerr != nil || aresp.StatusCode != http.StatusOK {
			if aresp != nil {
				_ = aresp.Body.Close()
			}
			return "", fmt.Errorf("NexosJs authenticated overview check failed: %v", aerr)
		} else {
			_ = aresp.Body.Close()
		}
		parts = append(parts, "nexos_mgmt=ok")
	}

	if hasProto(prof.NetworkProtocols, "ws") {
		wsCli, err := rawws.Dial(pctx, "ws://"+cand.HTTPAddr+"/ws", rawws.DefaultClientConfig())
		if err != nil {
			return "", fmt.Errorf("candidate WS dial failed: %w", err)
		}
		wsEnv, err := wsCli.Call(pctx, "ping", map[string]string{"probe": "pre-cutover"})
		_ = wsCli.Close(rawws.CloseNormalClosure, "health-ok")
		if err != nil || wsEnv.Status != 200 {
			return "", fmt.Errorf("candidate WS ping failed: status=%d err=%v", wsEnv.Status, err)
		}
		parts = append(parts, "ws=ok")
	}

	if hasProto(prof.NetworkProtocols, "tcp") && cand.TCPAddr != "" {
		if prof.Ecosystem == domain.FrameworkRawGo {
			tcpCfg := rawtcp.DefaultClientConfig(cand.TCPAddr)
			tcpCfg.AllowInsecurePlaintext = true
			tcpCli, err := rawtcp.NewClient(tcpCfg)
			if err != nil {
				return "", fmt.Errorf("candidate TCP client init failed: %w", err)
			}
			var tcpPayload map[string]any
			tcpResp, err := tcpCli.CallJSON(pctx, "status", map[string]string{}, &tcpPayload)
			_ = tcpCli.Close()
			if err != nil || tcpResp.Status != 200 {
				return "", fmt.Errorf("candidate TCP status failed: %v", err)
			}
			parts = append(parts, "tcp=ok")
		} else if prof.Ecosystem == domain.FrameworkNexosJS {
			c, err := net.DialTimeout("tcp", cand.TCPAddr, time.Second)
			if err != nil {
				return "", fmt.Errorf("candidate TCP connect failed: %w", err)
			}
			_ = c.Close()
			parts = append(parts, "tcp=ok")
		}
	}

	if hasProto(prof.NetworkProtocols, "udp") && cand.UDPAddr != "" {
		if prof.Ecosystem == domain.FrameworkRawGo {
			udpCfg := rawudp.DefaultClientConfig(cand.UDPAddr)
			udpCli, err := rawudp.NewClient(udpCfg)
			if err != nil {
				return "", fmt.Errorf("candidate UDP client init failed: %w", err)
			}
			var udpPayload map[string]any
			udpResp, err := udpCli.CallJSON(pctx, "ping", map[string]string{}, &udpPayload)
			_ = udpCli.Close()
			if err != nil || udpResp.StatusCode != 200 {
				return "", fmt.Errorf("candidate UDP ping failed: %v", err)
			}
			parts = append(parts, "udp=ok")
		} else if prof.Ecosystem == domain.FrameworkRawPy || prof.Ecosystem == domain.FrameworkRawRust || prof.Ecosystem == domain.FrameworkRawCPP {
			uc, err := net.DialTimeout("udp", cand.UDPAddr, time.Second)
			if err != nil {
				return "", fmt.Errorf("candidate UDP dial failed: %w", err)
			}
			_ = uc.SetDeadline(time.Now().Add(1500 * time.Millisecond))
			_, _ = uc.Write([]byte(`{"probe":"ping"}`))
			buf := make([]byte, 1024)
			n, rerr := uc.Read(buf)
			_ = uc.Close()
			if rerr != nil || !strings.Contains(string(buf[:n]), `"ok":true`) && !strings.Contains(string(buf[:n]), `"ok": true`) {
				return "", fmt.Errorf("candidate UDP probe failed: err=%v reply=%q", rerr, string(buf[:max(0, n)]))
			}
			parts = append(parts, "udp=ok")
		}
	}

	return strings.Join(parts, " "), nil
}

func (ha *HostAgent) switchEdgeTraffic(envID, dom, releaseID string, cand candidateInstance) (string, string, error) {
	poolName := "pool-" + sanitizeID(envID)
	allowWS := true
	poolCfg := proxy.PoolConfig{
		Name:                  poolName,
		Balancer:              proxy.BalancerRoundRobin,
		AllowWebSocketUpgrade: true,
		Backends: []proxy.BackendConfig{
			{
				ID:     defaultIfEmpty(cand.ProcName, releaseID),
				URL:    "http://" + cand.HTTPAddr,
				Weight: 1,
			},
		},
	}
	if err := ha.EdgeProxy.UpsertPool(poolCfg); err != nil {
		return "", "", err
	}

	routeCfg := proxy.RouteConfig{
		ID:                    "route-" + sanitizeID(envID),
		Priority:              100,
		Hosts:                 ha.routeHostsForEnv(envID, dom),
		PathPrefix:            "/",
		Pool:                  poolName,
		AllowWebSocketUpgrade: &allowWS,
	}
	if err := ha.EdgeProxy.UpsertRoute(routeCfg); err != nil {
		return "", "", err
	}
	ha.maybePurgeEdgeCacheOnCutover(envID, dom)

	// Route L4 TCP and UDP per-environment so non-L4 environments never clobber live L4 edges
	// and multiple L4 environments coexist simultaneously on dedicated ports.
	var tcpEdge, udpEdge string
	ha.mu.Lock()
	envState := ha.envStateLocked(envID, dom)
	fwd := ha.l4Forwarders[envID]
	if fwd == nil {
		fwd = &envL4Forwarder{}
		ha.l4Forwarders[envID] = fwd
	}
	if cand.TCPAddr != "" && (len(cand.Protocols) == 0 || hasProto(cand.Protocols, "tcp")) {
		if (ha.defaultTCPEnvID == "" || ha.defaultTCPEnvID == envID) &&
			(envState.TCPEdgeListenAddr == "" || envState.TCPEdgeListenAddr == ha.TCPEdgeAddr) &&
			ha.TCPEdgeAddr != "" {
			ha.defaultTCPEnvID = envID
			ha.tcpTarget.Store(cand.TCPAddr)
			tcpEdge = ha.TCPEdgeAddr
		} else {
			if fwd.tcpLn == nil {
				wantBind := envState.TCPEdgeListenAddr
				if wantBind == "" || wantBind == ha.TCPEdgeAddr {
					wantBind = "127.0.0.1:0"
				}
				ln, lerr := net.Listen("tcp", wantBind)
				if lerr != nil && wantBind != "127.0.0.1:0" {
					ln, lerr = net.Listen("tcp", "127.0.0.1:0")
				}
				if lerr != nil {
					ha.mu.Unlock()
					return "", "", lerr
				}
				fwd.tcpLn = ln
				fwd.tcpEdgeAddr = ln.Addr().String()
				if ha.bgCtx != nil {
					ha.bgWG.Add(1)
					go func(l net.Listener, tgt *atomic.Value) {
						defer ha.bgWG.Done()
						serveTCPForwarder(ha.bgCtx, l, tgt)
					}(ln, &fwd.tcpTarget)
				}
			}
			fwd.tcpTarget.Store(cand.TCPAddr)
			tcpEdge = fwd.tcpEdgeAddr
		}
	}

	if cand.UDPAddr != "" && (len(cand.Protocols) == 0 || hasProto(cand.Protocols, "udp")) {
		if (ha.defaultUDPEnvID == "" || ha.defaultUDPEnvID == envID) &&
			(envState.UDPEdgeListenAddr == "" || envState.UDPEdgeListenAddr == ha.UDPEdgeAddr) &&
			ha.UDPEdgeAddr != "" {
			ha.defaultUDPEnvID = envID
			ha.udpTarget.Store(cand.UDPAddr)
			udpEdge = ha.UDPEdgeAddr
		} else {
			if fwd.udpPC == nil {
				wantBind := envState.UDPEdgeListenAddr
				if wantBind == "" || wantBind == ha.UDPEdgeAddr {
					wantBind = "127.0.0.1:0"
				}
				pc, perr := net.ListenPacket("udp", wantBind)
				if perr != nil && wantBind != "127.0.0.1:0" {
					pc, perr = net.ListenPacket("udp", "127.0.0.1:0")
				}
				if perr != nil {
					ha.mu.Unlock()
					return "", "", perr
				}
				fwd.udpPC = pc
				fwd.udpEdgeAddr = pc.LocalAddr().String()
				if ha.bgCtx != nil {
					ha.bgWG.Add(1)
					go func(p net.PacketConn, tgt *atomic.Value) {
						defer ha.bgWG.Done()
						serveUDPForwarder(ha.bgCtx, p, tgt)
					}(pc, &fwd.udpTarget)
				}
			}
			fwd.udpTarget.Store(cand.UDPAddr)
			udpEdge = fwd.udpEdgeAddr
		}
	}
	ha.mu.Unlock()
	return tcpEdge, udpEdge, nil
}

func serveTCPForwarder(ctx context.Context, ln net.Listener, target *atomic.Value) {
	if ln == nil {
		return
	}
	for {
		clientConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		targetAny := target.Load()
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

func serveUDPForwarder(ctx context.Context, pc net.PacketConn, target *atomic.Value) {
	if pc == nil {
		return
	}
	type udpSession struct {
		conn     net.Conn
		upstream string
		lastUsed atomic.Int64
	}
	var sessMu sync.Mutex
	sessions := make(map[string]*udpSession)
	defer func() {
		sessMu.Lock()
		for k, s := range sessions {
			_ = s.conn.Close()
			delete(sessions, k)
		}
		sessMu.Unlock()
	}()

	buf := make([]byte, 65535)
	for {
		n, clientAddr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		targetAny := target.Load()
		targetAddr, _ := targetAny.(string)
		if targetAddr == "" || clientAddr == nil {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		key := clientAddr.String()

		sessMu.Lock()
		sess, ok := sessions[key]
		if ok && sess.upstream != targetAddr {
			_ = sess.conn.Close()
			delete(sessions, key)
			ok = false
		}
		if !ok {
			if len(sessions) >= 512 {
				cutoff := time.Now().Add(-15 * time.Second).UnixNano()
				for k, old := range sessions {
					if old.lastUsed.Load() < cutoff {
						_ = old.conn.Close()
						delete(sessions, k)
					}
				}
			}
			upConn, derr := net.DialTimeout("udp", targetAddr, time.Second)
			if derr != nil {
				sessMu.Unlock()
				continue
			}
			sess = &udpSession{conn: upConn, upstream: targetAddr}
			sess.lastUsed.Store(time.Now().UnixNano())
			sessions[key] = sess
			go func(sessionKey string, s *udpSession, downstream net.Addr) {
				respBuf := make([]byte, 65535)
				for {
					_ = s.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
					rn, rerr := s.conn.Read(respBuf)
					if rerr != nil {
						sessMu.Lock()
						if cur, exists := sessions[sessionKey]; exists && cur == s {
							delete(sessions, sessionKey)
						}
						sessMu.Unlock()
						_ = s.conn.Close()
						return
					}
					s.lastUsed.Store(time.Now().UnixNano())
					_, _ = pc.WriteTo(respBuf[:rn], downstream)
				}
			}(key, sess, clientAddr)
		}
		sess.lastUsed.Store(time.Now().UnixNano())
		conn := sess.conn
		sessMu.Unlock()

		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = conn.Write(pkt)
	}
}

func (ha *HostAgent) stopCandidate(procName string) {
	if procName == "" {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = ha.Supervisor.Stop(stopCtx, procName)
	cancel()
}

func (ha *HostAgent) collectScrubbedLogTail(procName string, envVars map[string]string, secretKeys []string, limit int) string {
	entries, err := ha.Supervisor.Logs(procName, "", limit)
	if err != nil || len(entries) == 0 {
		return ""
	}
	var lines []string
	for _, e := range entries {
		lines = append(lines, scrubSecretsFromLine(e.Line, envVars, secretKeys))
	}
	return " (logs: " + strings.Join(lines, " | ") + ")"
}

func scrubSecretsFromLine(line string, envVars map[string]string, secretKeys []string) string {
	out := line
	var vals []string
	for _, k := range secretKeys {
		if val := envVars[k]; len(val) >= 1 {
			vals = append(vals, val)
		}
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, val := range vals {
		out = strings.ReplaceAll(out, val, "[REDACTED]")
	}
	return out
}

func validateSafeAgentID(id, field string) error {
	clean := strings.TrimSpace(id)
	if clean == "" || len(clean) > 128 {
		return rpc.NewErrorf(rpc.CodeInvalidArgument, "%s is required and must be <= 128 chars", field)
	}
	if clean == "." || clean == ".." || strings.Contains(clean, "..") || strings.ContainsAny(clean, "/\\ \t\r\n\x00") {
		return rpc.NewErrorf(rpc.CodeInvalidArgument, "%s contains forbidden path traversal or control characters", field)
	}
	return nil
}

func (ha *HostAgent) layoutLocked(envID string) (*deploy.ReleaseLayout, error) {
	if err := validateSafeAgentID(envID, "env_id"); err != nil {
		return nil, err
	}
	envID = strings.TrimSpace(envID)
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

func (ha *HostAgent) envStateLocked(envID, dom string) *envRuntimeState {
	st, ok := ha.envs[envID]
	if !ok {
		st = &envRuntimeState{
			EnvID:            envID,
			Domain:           dom,
			StagedCandidates: make(map[string]candidateInstance),
			ReleaseSpecs:     make(map[string]savedReleaseSpec),
		}
		ha.envs[envID] = st
	} else if dom != "" {
		st.Domain = dom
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
	ha.refreshAllCustomL4TargetsLocked()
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

func (ha *HostAgent) persistSNICertsLocked() {
	raw, err := json.Marshal(ha.sniCertPEMs)
	if err != nil {
		return
	}
	tmp := filepath.Join(ha.HostDir, "sni_certs.json.tmp")
	final := filepath.Join(ha.HostDir, "sni_certs.json")
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, final)
	}
}

func (ha *HostAgent) loadPersistedSNICerts() {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "sni_certs.json"))
	if err != nil {
		return
	}
	var loaded map[string]persistedSNICert
	if json.Unmarshal(raw, &loaded) != nil {
		return
	}
	ha.sniMu.Lock()
	defer ha.sniMu.Unlock()
	for dom, item := range loaded {
		pair, err := tls.X509KeyPair([]byte(item.CertPEM), []byte(item.KeyPEM))
		if err != nil {
			continue
		}
		if len(pair.Certificate) > 0 {
			if leaf, lerr := x509.ParseCertificate(pair.Certificate[0]); lerr == nil {
				pair.Leaf = leaf
			}
		}
		ha.sniCerts[dom] = &pair
		ha.sniCertPEMs[dom] = item
	}
}

func (ha *HostAgent) loadPersistedEnvs(ctx context.Context) {
	raw, err := os.ReadFile(filepath.Join(ha.HostDir, "envs_runtime.json"))
	if err != nil {
		return
	}
	var loaded map[string]*envRuntimeState
	if json.Unmarshal(raw, &loaded) != nil {
		return
	}
	keys := make([]string, 0, len(loaded))
	for k := range loaded {
		if validateSafeAgentID(k, "env_id") == nil {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := loaded[k]
		ha.envs[k] = v
		if v.ActiveReleaseID == "" || validateSafeAgentID(v.ActiveReleaseID, "release_id") != nil {
			continue
		}
		// Check whether previous supervised or detached-handoff process survived; if so, adopt in-place with zero PID churn!
		alive := false
		if v.ActiveProcName != "" {
			if pst, serr := ha.Supervisor.Status(v.ActiveProcName); serr == nil && (pst.State == pm.StateRunning || pst.State == pm.StateReady) {
				alive = true
			}
		}
		if !alive && v.ActiveHTTPAddr != "" && probeLocalAddrAlive(v.ActiveHTTPAddr) {
			alive = true
		}
		if alive && v.ActiveHTTPAddr != "" {
			tcpEdge, udpEdge, _ := ha.switchEdgeTraffic(v.EnvID, v.Domain, v.ActiveReleaseID, candidateInstance{
				ProcName:  v.ActiveProcName,
				HTTPAddr:  v.ActiveHTTPAddr,
				TCPAddr:   v.ActiveTCPAddr,
				UDPAddr:   v.ActiveUDPAddr,
				Domain:    v.Domain,
				Protocols: v.ActiveProtocols,
			})
			v.TCPEdgeListenAddr = tcpEdge
			v.UDPEdgeListenAddr = udpEdge
			continue
		}
		if rl, lerr := deploy.OpenReleaseLayout(filepath.Join(ha.HostDir, "envs", v.EnvID)); lerr == nil {
			ha.layouts[v.EnvID] = rl
			st := rl.State()
			if rec, ok := st.Releases[v.ActiveReleaseID]; ok {
				spec := v.ReleaseSpecs[v.ActiveReleaseID]
				if cand, cerr := ha.startCandidateProcess(ctx, v.EnvID, v.ActiveReleaseID, rec.Profile, spec.EnvVars, spec.SecretKeys, v.Domain, spec.AllowRoot, spec.RuntimeUser); cerr == nil {
					v.ActiveProcName = cand.ProcName
					v.ActiveHTTPAddr = cand.HTTPAddr
					v.ActiveTCPAddr = cand.TCPAddr
					v.ActiveUDPAddr = cand.UDPAddr
					v.ActiveProtocols = slices.Clone(cand.Protocols)
					tcpEdge, udpEdge, _ := ha.switchEdgeTraffic(v.EnvID, v.Domain, v.ActiveReleaseID, cand)
					v.TCPEdgeListenAddr = tcpEdge
					v.UDPEdgeListenAddr = udpEdge
				}
			}
		}
	}
	ha.persistEnvsLocked()
}

// Shutdown cleanly stops listeners, edge proxy, RPC server, and managed processes.
func (ha *HostAgent) Shutdown(ctx context.Context) error {
	return ha.shutdownInternal(ctx, false)
}

// ShutdownPreservingWorkloads stops only HostAgent listeners/RPC/proxy while keeping active
// customer-owned workload processes running uninterrupted across zero-downtime agent self-upgrades.
func (ha *HostAgent) ShutdownPreservingWorkloads(ctx context.Context) error {
	return ha.shutdownInternal(ctx, true)
}

func (ha *HostAgent) shutdownInternal(ctx context.Context, preserveWorkloads bool) error {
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
		ha.mu.Lock()
		ha.persistEnvsLocked()
		for _, fwd := range ha.l4Forwarders {
			if fwd.tcpLn != nil {
				_ = fwd.tcpLn.Close()
			}
			if fwd.udpPC != nil {
				_ = fwd.udpPC.Close()
			}
		}
		ha.closeCustomL4Locked()
		ha.mu.Unlock()
		if ha.httpSrv != nil {
			_ = ha.httpSrv.Shutdown(ctx)
		}
		if ha.httpsSrv != nil {
			_ = ha.httpsSrv.Shutdown(ctx)
		}
		if ha.EdgeProxy != nil {
			_ = ha.EdgeProxy.Shutdown(ctx)
		}
		if ha.ShadowRegistry != nil {
			_ = ha.ShadowRegistry.Shutdown(ctx)
		}
		if ha.RPCServer != nil {
			_ = ha.RPCServer.Shutdown(ctx)
		}
		if !preserveWorkloads {
			if ha.Supervisor != nil {
				_ = ha.Supervisor.Shutdown(ctx)
			}
			ha.closeBackingServices()
		} else if ha.Supervisor != nil {
			_ = ha.Supervisor.Detach(ctx)
		}
		ha.bgWG.Wait()
	})
	return nil
}

func probeLocalAddrAlive(addr string) bool {
	clean := strings.TrimSpace(addr)
	if clean == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", clean, 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// DialAgentRPC creates an authenticated, TLS-pinned rpc.Client targeting an enrolled HostAgent.
func DialAgentRPC(addr, rawToken, hostID, certPEM, expectedFingerprintHex string) (*rpc.Client, error) {
	var pems []string
	if strings.TrimSpace(certPEM) != "" {
		pems = append(pems, certPEM)
	}
	var fps []string
	if strings.TrimSpace(expectedFingerprintHex) != "" {
		fps = append(fps, expectedFingerprintHex)
	}
	return DialAgentRPCWithPins(addr, rawToken, hostID, pems, fps)
}

// DialAgentRPCWithPins creates an authenticated rpc.Client verifying the server leaf certificate
// against one or more pinned X.509 PEMs and SHA-256 leaf fingerprints (supporting dual-pin overlap).
func DialAgentRPCWithPins(addr, rawToken, hostID string, certPEMs []string, allowedFingerprintsHex []string) (*rpc.Client, error) {
	pool := x509.NewCertPool()
	cleanPins := make([]string, 0, len(allowedFingerprintsHex))
	for _, fp := range allowedFingerprintsHex {
		if c := strings.ToLower(strings.TrimSpace(fp)); c != "" && !slices.Contains(cleanPins, c) {
			cleanPins = append(cleanPins, c)
		}
	}
	addedAny := false
	for _, rawPEM := range certPEMs {
		trimmed := strings.TrimSpace(rawPEM)
		if trimmed == "" {
			continue
		}
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, errors.New("agent: malformed server TLS certificate PEM")
		}
		if len(cleanPins) > 0 {
			sum := sha256.Sum256(block.Bytes)
			got := hex.EncodeToString(sum[:])
			if !slices.Contains(cleanPins, strings.ToLower(got)) {
				return nil, fmt.Errorf("agent: server TLS certificate SHA-256 fingerprint mismatch (got %s, allowed %v)", got, cleanPins)
			}
		}
		if !pool.AppendCertsFromPEM([]byte(trimmed)) {
			return nil, errors.New("agent: failed adding server TLS certificate to trust pool")
		}
		addedAny = true
	}
	if !addedAny && len(certPEMs) > 0 {
		return nil, errors.New("agent: empty server TLS certificate trust set")
	}
	tlsCfg := rpc.BuildClientTLSConfig(pool, nil, "localhost")
	if len(cleanPins) > 0 {
		tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("agent: peer presented zero TLS certificates")
			}
			sum := sha256.Sum256(rawCerts[0])
			gotHex := strings.ToLower(hex.EncodeToString(sum[:]))
			for _, wantHex := range cleanPins {
				if len(wantHex) == len(gotHex) && subtle.ConstantTimeCompare([]byte(wantHex), []byte(gotHex)) == 1 {
					return nil
				}
			}
			return fmt.Errorf("agent: peer TLS leaf pin %s rejected (allowed pins: %v)", gotHex, cleanPins)
		}
	}
	cliCfg := rpc.DefaultClientConfig(addr)
	cliCfg.TLSConfig = tlsCfg
	cliCfg.DefaultVersion = AgentContractV2
	cliCfg.DefaultTimeout = 90 * time.Second
	cliCfg.Limits.MaxRequestBytes = 64 << 20
	cliCfg.Limits.MaxResponseBytes = 64 << 20
	cliCfg.Limits.MaxDecompressedBytes = 64 << 20
	cliCfg.Limits.MaxQueuedWriteBytes = 128 << 20
	cliCfg.Limits.FrameReadTimeout = 45 * time.Second
	cliCfg.Limits.WriteTimeout = 45 * time.Second
	cliCfg.Interceptors = []rpc.UnaryClientInterceptor{
		func(ctx context.Context, call *rpc.OutboundCall, next rpc.UnaryClientInvoker) (*rpc.InboundResponse, error) {
			if call.Metadata == nil {
				call.Metadata = make(rpc.Metadata)
			}
			if _, ok := call.Metadata[MetadataAgentToken]; !ok {
				call.Metadata[MetadataAgentToken] = rawToken
			}
			if _, ok := call.Metadata[MetadataHostScope]; !ok && hostID != "" {
				call.Metadata[MetadataHostScope] = hostID
			}
			if _, ok := call.Metadata[MetadataContractVer]; !ok {
				call.Metadata[MetadataContractVer] = AgentContractV2
			}
			return next(ctx, call)
		},
	}
	return rpc.NewClient(cliCfg)
}

func markReleaseExecutables(relDir, entrypoint string) {
	if entrypoint != "" {
		_ = os.Chmod(filepath.Join(relDir, filepath.FromSlash(entrypoint)), 0o750)
	}
	_ = filepath.WalkDir(filepath.Join(relDir, "bin"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d != nil && !d.IsDir() {
			_ = os.Chmod(p, 0o750)
		}
		return nil
	})
	_ = filepath.WalkDir(relDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d != nil && !d.IsDir() && (strings.HasSuffix(p, ".sh") || strings.HasSuffix(p, ".py") || strings.HasSuffix(p, ".php")) {
			_ = os.Chmod(p, 0o750)
		}
		return nil
	})
}

func workerProcName(envID, workerID string) string {
	return "wk-" + sanitizeID(envID) + "-" + sanitizeID(workerID)
}

func findHostBin(candidates ...string) string {
	searchPrefixes := []string{
		"/usr/local/opt/php@8.4/bin/",
		"/usr/local/opt/php@8.4/sbin/",
		"/Library/Frameworks/Python.framework/Versions/3.12/bin/",
		"/usr/local/cargo/bin/",
		"/usr/local/bin/",
		"/usr/local/sbin/",
		"/usr/bin/",
		"/usr/sbin/",
		"/bin/",
		"/sbin/",
	}
	for _, c := range candidates {
		clean := strings.TrimSpace(c)
		if clean == "" {
			continue
		}
		if filepath.IsAbs(clean) {
			if st, err := os.Stat(clean); err == nil && !st.IsDir() {
				return clean
			}
			// Fallback to basename lookup when builder OS path differs from target host OS path
			clean = filepath.Base(clean)
		}
		for _, pfx := range searchPrefixes {
			if st, err := os.Stat(pfx + clean); err == nil && !st.IsDir() {
				return pfx + clean
			}
		}
		if p, err := exec.LookPath(clean); err == nil {
			return p
		}
	}
	if len(candidates) > 0 {
		return filepath.Base(strings.TrimSpace(candidates[0]))
	}
	return ""
}

func hasProto(protos []string, want string) bool {
	for _, p := range protos {
		if strings.EqualFold(strings.TrimSpace(p), want) {
			return true
		}
	}
	return false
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

func cloneMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func defaultIfEmpty(s, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return s
}
