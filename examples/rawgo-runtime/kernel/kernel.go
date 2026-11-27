package kernel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/bridge"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// Sentinel errors returned by the Application Runtime Kernel.
var (
	ErrKernelClosed         = errors.New("kernel: runtime kernel is closed")
	ErrServiceNotFound      = errors.New("kernel: service not found")
	ErrInvalidServiceSpec   = errors.New("kernel: invalid service specification")
	ErrServiceUnavailable   = errors.New("kernel: service is stopped or draining")
	ErrServiceOverloaded    = errors.New("kernel: service concurrency budget exhausted")
	ErrIncompatibleContract = errors.New("kernel: worker failed wire contract or capability negotiation")
	ErrSelectorConflict     = errors.New("kernel: route or protocol selector conflicts with an active service")
)

// ServiceMode defines how a service attaches to the runtime host and unified listener.
type ServiceMode string

const (
	// ServiceModeNativeGo runs in-process Go handlers directly on the unified server.
	ServiceModeNativeGo ServiceMode = "native_go"
	// ServiceModeHTTPWS bridges HTTP/1.1, SSE, and RFC 6455 WebSocket upgrades under HTTPRoutePrefix.
	ServiceModeHTTPWS ServiceMode = "http_ws_bridge"
	// ServiceModeFastCGI bridges HTTP requests over pooled FastCGI v1 (e.g., php-fpm / RawPress / RawPHP).
	ServiceModeFastCGI ServiceMode = "fastcgi_bridge"
	// ServiceModeBridgeV1 supervises or connects to a cross-language rawgo.bridge/v1 ("RBG1") worker.
	ServiceModeBridgeV1 ServiceMode = "bridge_v1"
	// ServiceModeRawTCP bridges a custom byte-prefixed TCP service via bridge.TCPRelay.
	ServiceModeRawTCP ServiceMode = "raw_tcp_bridge"
	// ServiceModeUDP bridges a custom byte-prefixed UDP datagram service via bridge.UDPRelay.
	ServiceModeUDP ServiceMode = "udp_bridge"
)

// WorkerLaunchSpec describes an optional OS subprocess supervised by rawgo-pm for a service.
// Placeholder tokens "{UNIX_SOCKET}", "{IPC_DIR}", "{TCP_ADDR}", "{UDP_ADDR}", and "{PORT}"
// in Args or Env values are expanded per generation so staged blue/green updates never collide.
type WorkerLaunchSpec struct {
	Command        string
	Args           []string
	WorkingDir     string
	Env            map[string]string
	RestartPolicy  pm.RestartPolicy
	Backoff        pm.BackoffPolicy
	GracePeriod    time.Duration
	StartupTimeout time.Duration
	Resources      pm.ResourceLimits
	UseUnixSocket  bool // When true, Kernel provisions a 0700-confined {UNIX_SOCKET} per generation.
	AllocatePort   bool // When true, Kernel reserves an available 127.0.0.1 ephemeral port for {TCP_ADDR}/{UDP_ADDR}/{PORT}.
}

// ServiceSpec defines a workload hosted by the Application Runtime Kernel.
// Target frameworks (RawPress, RawPHP, RawPy, Go services) retain full ownership of their native
// entry points, application semantics, and dependencies; ServiceSpec configures only listener
// attachment, forwarding/wire adaptation, process supervision, discovery, and resource budgets.
type ServiceSpec struct {
	Name                 string
	RuntimeFamily        string // e.g., "go", "rawpress", "rawphp", "rawpy", "python-ref", "php-ref"
	Version              string
	Mode                 ServiceMode
	Capabilities         []string
	RequiredCapabilities []string
	Metadata             map[string]string

	// Unified ingress attachment selectors (optional depending on Mode):
	HTTPRoutePrefix       string
	StripHTTPPrefix       bool
	TCPPrefix             []byte
	UDPPrefix             []byte
	NativeHTTP            http.Handler `json:"-"`
	FastCGIDocumentRoot   string
	FastCGIScriptFilename string

	// Explicit static target when Worker is nil (external or pre-started local process):
	StaticTarget *bridge.TargetEndpoint

	// Supervised worker launch specification (validated against KernelConfig.TrustPolicy):
	Worker *WorkerLaunchSpec

	// Worker pool scaling & automatic recycling:
	Replicas             int
	MaxRequestsPerWorker uint64

	// Forwarded header policy (for ServiceModeHTTPWS / ServiceModeFastCGI, e.g. injecting X-Raw-Secret):
	HeaderPolicy *bridge.ForwardedHeaderPolicy

	// Per-service concurrency, timeout, and pool budgets:
	MaxConcurrent       int
	MaxPoolSize         int
	DialTimeout         time.Duration
	ReadinessTimeout    time.Duration
	StallTimeout        time.Duration
	ResponseHeaderLimit time.Duration
	UDPMaxDatagramBytes int
	UDPMaxSessions      int
	UDPMaxAmplification int
	UDPProbePayload     []byte // Optional readiness datagram probe for ServiceModeUDP

	// Polyglot Event Mesh topic subscriptions and HTTP/FastCGI webhook route (v3):
	EventSubscriptions []string `json:"event_subscriptions,omitempty"`
	EventWebhookPath   string   `json:"event_webhook_path,omitempty"`
}

// KernelConfig configures the Application Runtime Kernel host.
type KernelConfig struct {
	ListenAddr        string
	UnifiedConfig     *unified.ServerConfig
	TrustPolicy       ExecutableTrustPolicy
	DestinationPol    *bridge.DestinationPolicy
	IPCDir            string // Must be short on macOS/BSD (< 60 chars); defaults to /tmp/rawgo-rt-<rand>.
	StateDir          string
	Namespace         string
	EnableRBG1Router  bool // Exposes multiplexed rawgo.bridge/v1 ("RBG1") gateway on the unified TCP port.
	EnableWAF         bool
	WAFOptions        *waf.ShieldOptions
	ACMEManager       *acme.Manager
	EnableQUIC        bool
	QUICSecretKey     []byte
	QUICStreamHandler func(ctx context.Context, conn net.PacketConn, remote net.Addr, pkt quic.Packet, streams map[uint64][]byte) error
	EnableAdminAPI    bool
	ProxyProtocol     *unified.ProxyProtocolConfig
	ShutdownTimeout   time.Duration
}

// ServiceRuntimeStatus reports the live operational state, active generation, PID, IPC endpoint,
// discovery readiness, and bridge telemetry of a hosted service.
type ServiceRuntimeStatus struct {
	Name                string                       `json:"name"`
	RuntimeFamily       string                       `json:"runtime_family"`
	Version             string                       `json:"version"`
	Mode                ServiceMode                  `json:"mode"`
	Generation          uint64                       `json:"generation"`
	Replicas            int                          `json:"replicas,omitempty"`
	ActiveReplicaPIDs   []int                        `json:"active_replica_pids,omitempty"`
	ProcessName         string                       `json:"process_name,omitempty"`
	ProcessState        pm.ProcessState              `json:"process_state,omitempty"`
	PID                 int                          `json:"pid,omitempty"`
	Target              string                       `json:"target,omitempty"`
	UnixSocket          string                       `json:"unix_socket,omitempty"`
	Capabilities        []string                     `json:"capabilities,omitempty"`
	Stopped             bool                         `json:"stopped"`
	Ready               bool                         `json:"ready"`
	RedactedEnv         map[string]string            `json:"redacted_env,omitempty"`
	DiscoveryLeaseID    string                       `json:"discovery_lease_id,omitempty"`
	LastRecoveryDur     time.Duration                `json:"last_recovery_duration,omitempty"`
	CanaryActive        bool                         `json:"canary_active,omitempty"`
	CanaryGeneration    uint64                       `json:"canary_generation,omitempty"`
	CanaryVersion       string                       `json:"canary_version,omitempty"`
	CanaryWeightBps     int                          `json:"canary_weight_bps,omitempty"`
	CanaryAutoRollbacks uint64                       `json:"canary_auto_rollbacks,omitempty"`
	BridgeMetrics       bridge.BridgeMetricsSnapshot `json:"bridge_metrics"`
}

// ResourceSnapshot captures kernel-wide process, socket, session, connection, and goroutine ownership
// to verify deterministic cleanup across restarts and shutdown.
type ResourceSnapshot struct {
	UnifiedBoundAddr      string   `json:"unified_bound_addr"`
	UnifiedBoundPort      int      `json:"unified_bound_port"`
	RegisteredServices    int      `json:"registered_services"`
	ReadyServices         int      `json:"ready_services"`
	ActiveChildPIDs       []int    `json:"active_child_pids"`
	UnixSocketFiles       []string `json:"unix_socket_files"`
	ActiveBridgePools     int      `json:"active_bridge_pools"`
	ActiveUDPSessions     int64    `json:"active_udp_sessions"`
	UnifiedActiveTCPConns int64    `json:"unified_active_tcp_conns"`
}

type serviceGeneration struct {
	gen              uint64
	spec             ServiceSpec
	procName         string
	unixSocket       string
	target           bridge.TargetEndpoint
	redactedEnv      map[string]string
	sem              chan struct{}
	httpRelay        *bridge.HTTPRelay
	fcgiRelay        *bridge.FastCGIRelay
	tcpRelay         *bridge.TCPRelay
	udpRelay         *bridge.UDPRelay
	bridgePool       *bridge.ClientPool
	replicas         []*workerReplica
	rrSeq            atomic.Uint64
	reqCount         atomic.Uint64
	tcpServiceName   string
	udpServiceName   string
	discoveryLeaseID string
	stopped          atomic.Bool
	ready            atomic.Bool
	lastRecoveryNs   atomic.Int64
}

func (g *serviceGeneration) metricsSnapshot() bridge.BridgeMetricsSnapshot {
	if g == nil {
		return bridge.BridgeMetricsSnapshot{}
	}
	if len(g.replicas) > 0 {
		var sum bridge.BridgeMetricsSnapshot
		for _, r := range g.replicas {
			var sub bridge.BridgeMetricsSnapshot
			if p := r.pool.Load(); p != nil {
				sub = p.Metrics().Snapshot()
			} else if r.httpRelay != nil {
				sub = r.httpRelay.Metrics().Snapshot()
			}
			sum.RequestsStarted += sub.RequestsStarted
			sum.RequestsCompleted += sub.RequestsCompleted
			sum.ActiveInFlight += sub.ActiveInFlight
			sum.OverloadRejections += sub.OverloadRejections
			sum.PolicyRejections += sub.PolicyRejections
			sum.IncompatibleRejects += sub.IncompatibleRejects
			sum.Timeouts += sub.Timeouts
			sum.DownstreamCancels += sub.DownstreamCancels
			sum.UncertainOutcomes += sub.UncertainOutcomes
			sum.HostCallbacksHandled += sub.HostCallbacksHandled
			sum.FastCGIRequests += sub.FastCGIRequests
			sum.EventsSent += sub.EventsSent
			sum.EventsReceived += sub.EventsReceived
			sum.EventsDropped += sub.EventsDropped
			sum.BytesDownstreamToUp += sub.BytesDownstreamToUp
			sum.BytesUpstreamToDown += sub.BytesUpstreamToDown
		}
		return sum
	}
	if g.fcgiRelay != nil {
		return g.fcgiRelay.Metrics().Snapshot()
	}
	if g.httpRelay != nil {
		return g.httpRelay.Metrics().Snapshot()
	}
	if g.bridgePool != nil {
		return g.bridgePool.Metrics().Snapshot()
	}
	if g.tcpRelay != nil {
		return g.tcpRelay.Metrics().Snapshot()
	}
	if g.udpRelay != nil {
		return g.udpRelay.Metrics().Snapshot()
	}
	return bridge.BridgeMetricsSnapshot{}
}

// Kernel is RawGo's cross-language application runtime host. It composes rawgo-unified,
// rawgo-bridge, rawgo-pm, and rawgo-discovery strictly through their public APIs.
type Kernel struct {
	cfg           KernelConfig
	ipcDir        string
	ownsIPCDir    bool
	namespace     string
	destPolicy    bridge.DestinationPolicy
	unifiedSrv    *unified.Server
	supervisor    *pm.Supervisor
	registry      *discovery.Registry
	rbg1Gateway   *bridge.Server
	enterprise    *enterpriseRuntime
	mesh          *polyglotMesh
	pmSub         *pm.EventSubscription
	eventLoopStop chan struct{}
	eventLoopWG   sync.WaitGroup

	mu              sync.RWMutex
	services        map[string]*serviceGeneration
	httpPrefixOrder []string // sorted longest-prefix-first
	genSeq          atomic.Uint64
	started         atomic.Bool
	closed          atomic.Bool
}

// New constructs and validates a Kernel without starting network listeners or worker processes.
func New(cfg KernelConfig) (*Kernel, error) {
	ns := strings.TrimSpace(cfg.Namespace)
	if ns == "" {
		ns = "rawgo-runtime"
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 5 * time.Second
	}

	ipcDir := strings.TrimSpace(cfg.IPCDir)
	ownsIPC := false
	if ipcDir == "" {
		ipcDir = filepath.Join("/tmp", "rawgo-rt-"+shortRandHex(4))
		ownsIPC = true
	}
	if err := os.MkdirAll(ipcDir, 0o700); err != nil {
		return nil, fmt.Errorf("kernel: failed creating 0700 IPC directory %q: %w", ipcDir, err)
	}
	if err := os.Chmod(ipcDir, 0o700); err != nil {
		return nil, fmt.Errorf("kernel: failed enforcing 0700 permissions on IPC directory %q: %w", ipcDir, err)
	}
	if canonIPC, err := filepath.EvalSymlinks(ipcDir); err == nil {
		ipcDir = canonIPC
	}

	var destPol bridge.DestinationPolicy
	if cfg.DestinationPol != nil {
		destPol = *cfg.DestinationPol
	} else {
		destPol = bridge.DefaultLocalWorkerPolicy()
	}
	destPol.AllowedUnixSocketPrefixes = append(destPol.AllowedUnixSocketPrefixes, ipcDir)

	var uCfg unified.ServerConfig
	if cfg.UnifiedConfig != nil {
		uCfg = *cfg.UnifiedConfig
	} else {
		uCfg = unified.DefaultServerConfig()
		uCfg.EnableHTTP = true
		uCfg.EnableWS = true
		uCfg.EnableTCP = true
		uCfg.EnableUDP = true
	}
	if strings.TrimSpace(cfg.ListenAddr) != "" {
		uCfg.Addr = strings.TrimSpace(cfg.ListenAddr)
	}
	if strings.TrimSpace(uCfg.Addr) == "" {
		uCfg.Addr = "127.0.0.1:0"
	}
	prepareUnifiedConfigWithACMEAndProxy(&uCfg, cfg)

	uSrv, err := unified.NewServer(uCfg)
	if err != nil {
		if ownsIPC {
			_ = os.RemoveAll(ipcDir)
		}
		return nil, fmt.Errorf("kernel: unified server init failed: %w", err)
	}

	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir:            cfg.StateDir,
		MaxConcurrentStarts: 8,
	})
	if err != nil {
		if ownsIPC {
			_ = os.RemoveAll(ipcDir)
		}
		return nil, fmt.Errorf("kernel: process supervisor init failed: %w", err)
	}

	reg, err := discovery.NewRegistry(discovery.RegistryConfig{
		Limits: discovery.DefaultLimits(),
	})
	if err != nil {
		_ = sup.Shutdown(context.Background())
		if ownsIPC {
			_ = os.RemoveAll(ipcDir)
		}
		return nil, fmt.Errorf("kernel: discovery registry init failed: %w", err)
	}

	k := &Kernel{
		cfg:           cfg,
		ipcDir:        ipcDir,
		ownsIPCDir:    ownsIPC,
		namespace:     ns,
		destPolicy:    destPol,
		unifiedSrv:    uSrv,
		supervisor:    sup,
		registry:      reg,
		services:      make(map[string]*serviceGeneration),
		eventLoopStop: make(chan struct{}),
	}

	// Mount Kernel health/discovery summary and dynamic HTTP/WS prefix dispatcher on unified HTTP router.
	uSrv.HTTP().Get("/_runtime/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"ok":true,"addr":%q,"port":%d}`, k.Addr(), k.Port())
	})
	uSrv.HTTP().SetNotFoundHandler(http.HandlerFunc(k.dispatchDynamicHTTP))

	if err := k.initEnterprise(cfg); err != nil {
		_ = reg.Shutdown(context.Background())
		_ = sup.Shutdown(context.Background())
		if ownsIPC {
			_ = os.RemoveAll(ipcDir)
		}
		return nil, err
	}
	if err := k.initPolyglotMesh(cfg); err != nil {
		if k.enterprise != nil && k.enterprise.db != nil {
			_ = k.enterprise.db.Close()
		}
		_ = reg.Shutdown(context.Background())
		_ = sup.Shutdown(context.Background())
		if ownsIPC {
			_ = os.RemoveAll(ipcDir)
		}
		return nil, err
	}

	// Optionally expose multiplexed rawgo.bridge/v1 ("RBG1") gateway on the shared unified TCP port
	// so external CLI tools, agents, and peer services can call any hosted bridge_v1 service over the
	// single unified port with full streaming and cooperative wire FrameCancel propagation.
	if cfg.EnableRBG1Router {
		gw := k.buildRBG1UnifiedGateway()
		if err := uSrv.RegisterTCPService(unified.TCPService{
			Name:        "kernel-rbg1-gateway",
			Prefix:      bridge.WireMagicBytes[:],
			ConnHandler: gw.HandleConn,
		}); err != nil {
			if k.enterprise != nil && k.enterprise.db != nil {
				_ = k.enterprise.db.Close()
			}
			_ = reg.Shutdown(context.Background())
			_ = sup.Shutdown(context.Background())
			if ownsIPC {
				_ = os.RemoveAll(ipcDir)
			}
			return nil, fmt.Errorf("kernel: failed registering RBG1 gateway: %w", err)
		}
		k.rbg1Gateway = gw
	}

	k.pmSub = sup.SubscribeEvents(128)
	k.eventLoopWG.Add(1)
	go k.watchSupervisorEvents()

	return k, nil
}

// Start binds the unified TCP+UDP listeners on a single IP and numeric port and awaits readiness.
func (k *Kernel) Start(ctx context.Context) error {
	if k.closed.Load() {
		return ErrKernelClosed
	}
	if !k.started.CompareAndSwap(false, true) {
		return nil
	}
	if err := k.unifiedSrv.Start(ctx); err != nil {
		k.started.Store(false)
		return err
	}
	k.startPolyglotMesh()
	return nil
}

// UnifiedServer returns the underlying *unified.Server so callers can register native Go HTTP,
// WebSocket (/ws), RawGo TCP Envelope v1, and RawGo UDP Envelope v1 handlers directly.
func (k *Kernel) UnifiedServer() *unified.Server { return k.unifiedSrv }

// Supervisor returns the underlying *pm.Supervisor.
func (k *Kernel) Supervisor() *pm.Supervisor { return k.supervisor }

// Registry returns the underlying *discovery.Registry.
func (k *Kernel) Registry() *discovery.Registry { return k.registry }

// IPCDir returns the canonical 0700 local IPC socket directory owned by this Kernel.
func (k *Kernel) IPCDir() string { return k.ipcDir }

// Addr returns the unified bound host:port once started.
func (k *Kernel) Addr() string { return k.unifiedSrv.Addr() }

// Port returns the unified bound numeric port shared by TCP and UDP once started.
func (k *Kernel) Port() int { return k.unifiedSrv.Port() }

// TrustPolicy returns a copy of the Kernel's ExecutableTrustPolicy.
func (k *Kernel) TrustPolicy() ExecutableTrustPolicy {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.cfg.TrustPolicy
}

// SetTrustPolicy updates the Kernel's ExecutableTrustPolicy for subsequent service registrations/updates.
func (k *Kernel) SetTrustPolicy(pol ExecutableTrustPolicy) {
	k.mu.Lock()
	k.cfg.TrustPolicy = pol
	k.mu.Unlock()
}

// RegisterOrUpdateService validates spec, enforces ExecutableTrustPolicy, stages any supervised
// worker in its own isolated generation, verifies readiness and wire contract compatibility
// BEFORE touching any active route, and then atomically activates the new generation and drains
// the previous generation (if any). Invalid or incompatible updates never disturb active traffic.
func (k *Kernel) RegisterOrUpdateService(ctx context.Context, spec ServiceSpec) (ServiceRuntimeStatus, error) {
	if k.closed.Load() {
		return ServiceRuntimeStatus{}, ErrKernelClosed
	}
	normSpec, err := normalizeAndValidateServiceSpec(spec)
	if err != nil {
		return ServiceRuntimeStatus{}, err
	}

	k.mu.RLock()
	trustPol := k.cfg.TrustPolicy
	prevGen := k.services[normSpec.Name]
	if conflictErr := k.checkSelectorConflictsLocked(normSpec); conflictErr != nil {
		k.mu.RUnlock()
		return ServiceRuntimeStatus{}, conflictErr
	}
	k.mu.RUnlock()

	genNum := k.genSeq.Add(1)
	staged, err := k.stageGeneration(ctx, normSpec, genNum, trustPol)
	if err != nil {
		return ServiceRuntimeStatus{}, err
	}

	// Attach custom TCP or UDP listener routes if configured.
	// Note: If updating an existing service with the SAME custom TCP/UDP selector, swap cleanly.
	if err := k.activateUnifiedTransportRoutes(ctx, staged, prevGen); err != nil {
		k.cleanupGeneration(ctx, staged, false)
		return ServiceRuntimeStatus{}, err
	}

	// Publish instance + capability metadata into rawgo-discovery.
	leaseID, discErr := k.registerInDiscovery(ctx, staged)
	if discErr != nil {
		k.withdrawUnifiedTransportRoutes(ctx, staged)
		k.cleanupGeneration(ctx, staged, false)
		return ServiceRuntimeStatus{}, discErr
	}
	staged.discoveryLeaseID = leaseID
	staged.ready.Store(true)

	// Atomically swap the active generation in Kernel routing tables.
	k.mu.Lock()
	if k.closed.Load() {
		k.mu.Unlock()
		k.withdrawUnifiedTransportRoutes(ctx, staged)
		k.cleanupGeneration(ctx, staged, true)
		return ServiceRuntimeStatus{}, ErrKernelClosed
	}
	old := k.services[normSpec.Name]
	k.services[normSpec.Name] = staged
	k.rebuildHTTPPrefixOrderLocked()
	k.mu.Unlock()

	k.syncServiceMeshSubscriptions(ctx, staged)
	k.persistDesiredService(ctx, staged)

	// Gracefully drain and tear down replaced generation (if any) outside Kernel lock.
	if old != nil && old != staged {
		old.ready.Store(false)
		old.stopped.Store(true)
		// Withdraw old custom TCP/UDP route only if its name differed from staged's.
		if old.tcpServiceName != "" && old.tcpServiceName != staged.tcpServiceName {
			_ = k.unifiedSrv.UnregisterTCPService(ctx, old.tcpServiceName)
		}
		if old.udpServiceName != "" && old.udpServiceName != staged.udpServiceName {
			_ = k.unifiedSrv.UnregisterUDPService(ctx, old.udpServiceName)
		}
		k.cleanupGeneration(ctx, old, false)
	}

	return k.snapshotService(staged), nil
}

// StopService marks a hosted service draining/unready in discovery, stops its supervised worker
// process group (if any), and rejects new calls with ErrServiceUnavailable while sibling services
// continue serving unaffected.
func (k *Kernel) StopService(ctx context.Context, name string) error {
	clean := strings.TrimSpace(name)
	k.mu.RLock()
	gen := k.services[clean]
	k.mu.RUnlock()
	if gen == nil {
		return fmt.Errorf("%w: %q", ErrServiceNotFound, clean)
	}

	gen.ready.Store(false)
	gen.stopped.Store(true)

	draining := discovery.LifecycleDraining
	unready := discovery.ReadinessUnready
	_, _ = k.registry.Update(ctx, discovery.UpdateRequest{
		Namespace:  k.namespace,
		Service:    clean,
		InstanceID: clean,
		Lifecycle:  &draining,
		Readiness:  &unready,
	})

	if gen.bridgePool != nil {
		_ = gen.bridgePool.Close()
	}
	if gen.procName != "" {
		if err := k.supervisor.Stop(ctx, gen.procName); err != nil {
			return err
		}
	}
	if gen.unixSocket != "" {
		_ = os.Remove(gen.unixSocket)
	}
	return nil
}

// RestartService restarts a stopped or faulted service, cleans any stale Unix socket, re-verifies
// readiness and wire contract negotiation, restores active discovery eligibility, and returns the
// measured end-to-end recovery duration.
func (k *Kernel) RestartService(ctx context.Context, name string) (time.Duration, error) {
	start := time.Now()
	clean := strings.TrimSpace(name)

	k.mu.RLock()
	gen := k.services[clean]
	k.mu.RUnlock()
	if gen == nil {
		return 0, fmt.Errorf("%w: %q", ErrServiceNotFound, clean)
	}

	gen.ready.Store(false)
	draining := discovery.LifecycleDraining
	unready := discovery.ReadinessUnready
	_, _ = k.registry.Update(ctx, discovery.UpdateRequest{
		Namespace:  k.namespace,
		Service:    clean,
		InstanceID: clean,
		Lifecycle:  &draining,
		Readiness:  &unready,
	})

	if gen.bridgePool != nil {
		_ = gen.bridgePool.Close()
	}

	// Ensure stale Unix socket file is removed before restarting worker process.
	if gen.procName != "" {
		_ = k.supervisor.Stop(ctx, gen.procName)
		if gen.unixSocket != "" {
			_ = os.Remove(gen.unixSocket)
		}
		if err := k.supervisor.Start(ctx, gen.procName); err != nil {
			return time.Since(start), err
		}
	}

	// Recreate fresh ClientPool if Mode == ServiceModeBridgeV1 and verify HELLO/HELLO_ACK readiness.
	if gen.spec.Mode == ServiceModeBridgeV1 {
		pool, err := k.newBridgePoolForSpec(gen.spec, gen.target)
		if err != nil {
			return time.Since(start), err
		}
		gen.bridgePool = pool
	}

	if err := k.verifyTargetReadiness(ctx, gen.spec, gen.target); err != nil {
		return time.Since(start), err
	}

	gen.stopped.Store(false)
	gen.ready.Store(true)

	active := discovery.LifecycleActive
	ready := discovery.ReadinessReady
	healthy := discovery.LivenessHealthy
	_, _ = k.registry.Update(ctx, discovery.UpdateRequest{
		Namespace:  k.namespace,
		Service:    clean,
		InstanceID: clean,
		Lifecycle:  &active,
		Readiness:  &ready,
		Liveness:   &healthy,
	})

	dur := time.Since(start)
	gen.lastRecoveryNs.Store(dur.Nanoseconds())
	return dur, nil
}

// RemoveService withdraws a service from discovery, unregisters its unified routes, drains relays
// and connection pools, stops its supervised process group, and unlinks its IPC socket.
func (k *Kernel) RemoveService(ctx context.Context, name string) error {
	clean := strings.TrimSpace(name)
	k.mu.Lock()
	gen := k.services[clean]
	if gen == nil {
		k.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrServiceNotFound, clean)
	}
	delete(k.services, clean)
	k.rebuildHTTPPrefixOrderLocked()
	k.mu.Unlock()

	k.deletePersistedService(ctx, clean)
	gen.ready.Store(false)
	gen.stopped.Store(true)
	k.withdrawUnifiedTransportRoutes(ctx, gen)
	k.cleanupGeneration(ctx, gen, true)
	return nil
}

// CallBridge dispatches a unary rawgo.bridge/v1 request to a hosted ServiceModeBridgeV1 service,
// enforcing per-service concurrency budgets, W3C distributed trace propagation, worker pool
// round-robin scaling, canary traffic splitting, and uncertain-outcome non-replay semantics.
func (k *Kernel) CallBridge(ctx context.Context, serviceName string, req bridge.CallRequest) (*bridge.CallResponse, error) {
	stableGen, release, err := k.acquireBridgeGeneration(serviceName)
	if err != nil {
		return nil, err
	}
	defer release()

	canaryOverride := ""
	if req.Headers != nil {
		canaryOverride = req.Headers["x-rawgo-canary"]
		if canaryOverride == "" {
			canaryOverride = req.Headers["X-RawGo-Canary"]
		}
	}
	targetGen, cSlot := k.selectGenerationForTraffic(stableGen, canaryOverride)

	// Propagate cross-language W3C traceparent into outbound CallRequest!
	if k.enterprise != nil && k.enterprise.tracer != nil {
		if req.Headers != nil {
			ctx, _ = telemetry.Extract(ctx, telemetry.MapCarrier(req.Headers))
		}
		var span *telemetry.Span
		ctx, span = k.enterprise.tracer.Start(
			ctx,
			"bridge."+targetGen.spec.Name+"."+req.Operation,
			telemetry.WithServiceName("rawgo-runtime-kernel"),
			telemetry.WithSpanKind("CLIENT"),
			telemetry.WithTransport("rbg1"),
			telemetry.WithOperation(req.Operation),
			telemetry.WithAttributes(map[string]any{
				"bridge.service":    targetGen.spec.Name,
				"bridge.generation": targetGen.gen,
				"bridge.canary":     cSlot != nil,
			}),
		)
		defer span.End()
		if req.Headers == nil {
			req.Headers = make(map[string]string, 2)
		}
		telemetry.Inject(ctx, telemetry.MapCarrier(req.Headers))
		if req.TraceID == "" {
			req.TraceID = span.SpanContext().TraceID
		}
		resp, callErr := k.executeGenerationBridgeCall(ctx, targetGen, req)
		if callErr != nil {
			span.RecordError(callErr)
			span.SetStatus("ERROR", callErr.Error())
		} else {
			span.SetStatus("OK", "")
		}
		if cSlot != nil {
			k.recordCanaryOutcome(cSlot, callErr != nil, bridge.IsUncertainOutcome(callErr))
		}
		return resp, callErr
	}

	resp, callErr := k.executeGenerationBridgeCall(ctx, targetGen, req)
	if cSlot != nil {
		k.recordCanaryOutcome(cSlot, callErr != nil, bridge.IsUncertainOutcome(callErr))
	}
	return resp, callErr
}

func isBeforeWriteUnavailable(err error) bool {
	if err == nil || bridge.IsUncertainOutcome(err) {
		return false
	}
	var bErr *bridge.BridgeError
	if errors.As(err, &bErr) {
		return bErr.Stage == bridge.StageBeforeWrite && bErr.Category == bridge.CategoryUpstreamUnavailable
	}
	return false
}

func (k *Kernel) executeGenerationBridgeCall(ctx context.Context, gen *serviceGeneration, req bridge.CallRequest) (*bridge.CallResponse, error) {
	if len(gen.replicas) > 0 {
		n := len(gen.replicas)
		startIdx := int((gen.rrSeq.Add(1) - 1) % uint64(n))
		var lastBeforeWriteErr error
		for offset := 0; offset < n; offset++ {
			rep := gen.replicas[(startIdx+offset)%n]
			if rep == nil || rep.stopped.Load() || rep.recycling.Load() {
				continue
			}
			p := rep.pool.Load()
			if p == nil {
				continue
			}
			cnt := rep.reqCount.Add(1)
			resp, err := p.Call(ctx, req)
			if gen.spec.MaxRequestsPerWorker > 0 && cnt%gen.spec.MaxRequestsPerWorker == 0 {
				k.recycleWorkerReplica(gen, rep)
			}
			if err != nil && isBeforeWriteUnavailable(err) {
				lastBeforeWriteErr = err
				continue
			}
			return resp, err
		}
		if lastBeforeWriteErr != nil {
			return nil, lastBeforeWriteErr
		}
		// Fallback if all replicas are transiently recycling: wait briefly for a recycled replica to become ready.
		for wait := 0; wait < 80; wait++ {
			for offset := 0; offset < n; offset++ {
				rep := gen.replicas[(startIdx+offset)%n]
				if rep != nil && !rep.stopped.Load() && !rep.recycling.Load() {
					if p := rep.pool.Load(); p != nil {
						cnt := rep.reqCount.Add(1)
						resp, err := p.Call(ctx, req)
						if gen.spec.MaxRequestsPerWorker > 0 && cnt%gen.spec.MaxRequestsPerWorker == 0 {
							k.recycleWorkerReplica(gen, rep)
						}
						return resp, err
					}
				}
			}
			select {
			case <-time.After(25 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, fmt.Errorf("%w: %q", ErrServiceUnavailable, gen.spec.Name)
	}
	if gen.bridgePool == nil {
		return nil, fmt.Errorf("%w: %q", ErrServiceUnavailable, gen.spec.Name)
	}
	cnt := gen.reqCount.Add(1)
	resp, err := gen.bridgePool.Call(ctx, req)
	if gen.spec.MaxRequestsPerWorker > 0 && cnt%gen.spec.MaxRequestsPerWorker == 0 && gen.procName != "" {
		go func(svcName string) {
			rCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = k.RestartService(rCtx, svcName)
		}(gen.spec.Name)
	}
	return resp, err
}

// CallBridgeStream dispatches a streaming rawgo.bridge/v1 request to a hosted ServiceModeBridgeV1
// service with ordered chunk callbacks and cooperative wire FrameCancel propagation on ctx cancel.
func (k *Kernel) CallBridgeStream(
	ctx context.Context,
	serviceName string,
	req bridge.CallRequest,
	onChunk func(bridge.StreamChunk) error,
) (*bridge.CallResponse, error) {
	stableGen, release, err := k.acquireBridgeGeneration(serviceName)
	if err != nil {
		return nil, err
	}
	defer release()

	targetGen, cSlot := k.selectGenerationForTraffic(stableGen, "")
	if k.enterprise != nil && k.enterprise.tracer != nil {
		if req.Headers == nil {
			req.Headers = make(map[string]string, 2)
		}
		telemetry.Inject(ctx, telemetry.MapCarrier(req.Headers))
	}
	var pool *bridge.ClientPool
	if len(targetGen.replicas) > 0 {
		idx := int((targetGen.rrSeq.Add(1) - 1) % uint64(len(targetGen.replicas)))
		pool = targetGen.replicas[idx].pool.Load()
	} else {
		pool = targetGen.bridgePool
	}
	if pool == nil {
		return nil, fmt.Errorf("%w: %q", ErrServiceUnavailable, serviceName)
	}
	resp, callErr := pool.CallStream(ctx, req, onChunk)
	if cSlot != nil {
		k.recordCanaryOutcome(cSlot, callErr != nil, bridge.IsUncertainOutcome(callErr))
	}
	return resp, callErr
}

// ServiceStatus returns a redacted runtime status snapshot for name.
func (k *Kernel) ServiceStatus(name string) (ServiceRuntimeStatus, error) {
	clean := strings.TrimSpace(name)
	k.mu.RLock()
	gen := k.services[clean]
	k.mu.RUnlock()
	if gen == nil {
		return ServiceRuntimeStatus{}, fmt.Errorf("%w: %q", ErrServiceNotFound, clean)
	}
	return k.snapshotService(gen), nil
}

// ListServices returns sorted runtime status snapshots for all hosted services.
func (k *Kernel) ListServices() []ServiceRuntimeStatus {
	k.mu.RLock()
	gens := make([]*serviceGeneration, 0, len(k.services))
	for _, g := range k.services {
		gens = append(gens, g)
	}
	k.mu.RUnlock()

	out := make([]ServiceRuntimeStatus, len(gens))
	for i, g := range gens {
		out[i] = k.snapshotService(g)
	}
	slices.SortFunc(out, func(a, b ServiceRuntimeStatus) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// ResourceSnapshot inspects live child PIDs, IPC socket files, bridge pools, UDP sessions,
// and active unified TCP connections.
func (k *Kernel) ResourceSnapshot() ResourceSnapshot {
	k.mu.RLock()
	gens := make([]*serviceGeneration, 0, len(k.services))
	for _, g := range k.services {
		gens = append(gens, g)
	}
	k.mu.RUnlock()

	var readyCount, activePools int
	var udpSessions int64
	for _, g := range gens {
		if g.ready.Load() && !g.stopped.Load() {
			readyCount++
		}
		if len(g.replicas) > 0 && !g.stopped.Load() {
			for _, r := range g.replicas {
				if r.pool.Load() != nil {
					activePools++
				}
			}
		} else if g.bridgePool != nil && !g.stopped.Load() {
			activePools++
		}
		if g.udpRelay != nil {
			udpSessions += g.udpRelay.Metrics().UDPActiveSessions.Load()
		}
	}

	var livePIDs []int
	for _, ps := range k.supervisor.List() {
		if ps.PID > 0 && isPIDAlive(ps.PID) {
			livePIDs = append(livePIDs, ps.PID)
		}
	}
	slices.Sort(livePIDs)

	var sockFiles []string
	if entries, err := os.ReadDir(k.ipcDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".sock") {
				sockFiles = append(sockFiles, filepath.Join(k.ipcDir, e.Name()))
			}
		}
	}
	slices.Sort(sockFiles)

	uSnap := k.unifiedSrv.MetricsSnapshot()
	return ResourceSnapshot{
		UnifiedBoundAddr:      uSnap.BoundAddr,
		UnifiedBoundPort:      uSnap.BoundPort,
		RegisteredServices:    len(gens),
		ReadyServices:         readyCount,
		ActiveChildPIDs:       livePIDs,
		UnixSocketFiles:       sockFiles,
		ActiveBridgePools:     activePools,
		ActiveUDPSessions:     udpSessions,
		UnifiedActiveTCPConns: uSnap.ActiveTCPConns,
	}
}

// Shutdown coordinates deterministic teardown across unified ingress, bridge relays & pools,
// supervised OS worker process groups, discovery catalog, and IPC socket files.
func (k *Kernel) Shutdown(ctx context.Context) error {
	if !k.closed.CompareAndSwap(false, true) {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), k.cfg.ShutdownTimeout)
		defer cancel()
	}

	close(k.eventLoopStop)
	if k.pmSub != nil {
		k.pmSub.Close()
	}
	k.eventLoopWG.Wait()

	// 1. Drain unified ingress first so no new external connections arrive.
	var firstErr error
	if k.started.Load() {
		if err := k.unifiedSrv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// 2. Drain and close all active canary slots, service relays, and bridge pools.
	if k.enterprise != nil {
		k.enterprise.canaryMu.Lock()
		for kName, cSlot := range k.enterprise.canaries {
			delete(k.enterprise.canaries, kName)
			if cSlot != nil && cSlot.gen != nil {
				cSlot.gen.ready.Store(false)
				cSlot.gen.stopped.Store(true)
				k.cleanupGeneration(ctx, cSlot.gen, false)
			}
		}
		k.enterprise.canaryMu.Unlock()
	}

	k.mu.Lock()
	gens := make([]*serviceGeneration, 0, len(k.services))
	for _, g := range k.services {
		gens = append(gens, g)
	}
	k.services = make(map[string]*serviceGeneration)
	k.httpPrefixOrder = nil
	k.mu.Unlock()

	for _, g := range gens {
		g.ready.Store(false)
		g.stopped.Store(true)
		k.closeRelaysAndPool(ctx, g)
		if g.unixSocket != "" {
			_ = os.Remove(g.unixSocket)
		}
		for _, rep := range g.replicas {
			if rep.unixSocket != "" {
				_ = os.Remove(rep.unixSocket)
			}
		}
	}

	// 3. Reap all supervised worker process groups via rawgo-pm.
	if err := k.supervisor.Shutdown(ctx); err != nil && firstErr == nil {
		firstErr = err
	}

	// 4. Close polyglot mesh, discovery registry, and durable state store (if any).
	k.shutdownPolyglotMesh(ctx)
	if err := k.registry.Shutdown(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if k.enterprise != nil && k.enterprise.db != nil {
		if err := k.enterprise.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// 5. Clean up remaining .sock files and owned IPC directory.
	if entries, err := os.ReadDir(k.ipcDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".sock") {
				_ = os.Remove(filepath.Join(k.ipcDir, e.Name()))
			}
		}
	}
	if k.ownsIPCDir {
		_ = os.RemoveAll(k.ipcDir)
	}
	return firstErr
}

// =============================================================================
// Internal Staging, Readiness Verification, Routing & Cleanup Helpers
// =============================================================================

func normalizeAndValidateServiceSpec(spec ServiceSpec) (ServiceSpec, error) {
	spec.Name = strings.ToLower(strings.TrimSpace(spec.Name))
	if spec.Name == "" || strings.ContainsAny(spec.Name, " \t\r\n/\\:#") {
		return ServiceSpec{}, fmt.Errorf("%w: invalid service Name %q", ErrInvalidServiceSpec, spec.Name)
	}
	if strings.TrimSpace(spec.RuntimeFamily) == "" {
		spec.RuntimeFamily = "custom"
	}
	if strings.TrimSpace(spec.Version) == "" {
		spec.Version = "0.1.0"
	}
	if spec.MaxConcurrent <= 0 {
		spec.MaxConcurrent = 256
	}
	if spec.MaxPoolSize <= 0 {
		spec.MaxPoolSize = 4
	}
	if spec.DialTimeout <= 0 {
		spec.DialTimeout = 3 * time.Second
	}
	if spec.ReadinessTimeout <= 0 {
		spec.ReadinessTimeout = 5 * time.Second
	}
	if spec.StallTimeout <= 0 {
		spec.StallTimeout = 15 * time.Second
	}
	if spec.ResponseHeaderLimit <= 0 {
		spec.ResponseHeaderLimit = 10 * time.Second
	}

	if spec.Replicas <= 0 {
		spec.Replicas = 1
	}

	switch spec.Mode {
	case ServiceModeNativeGo:
		if spec.NativeHTTP == nil && len(spec.TCPPrefix) == 0 && len(spec.UDPPrefix) == 0 {
			return ServiceSpec{}, fmt.Errorf("%w: native_go service %q requires NativeHTTP, TCPPrefix, or UDPPrefix", ErrInvalidServiceSpec, spec.Name)
		}
	case ServiceModeHTTPWS, ServiceModeFastCGI:
		if !strings.HasPrefix(spec.HTTPRoutePrefix, "/") {
			return ServiceSpec{}, fmt.Errorf("%w: %s service %q requires HTTPRoutePrefix starting with '/'", ErrInvalidServiceSpec, spec.Mode, spec.Name)
		}
		if spec.Worker == nil && spec.StaticTarget == nil {
			return ServiceSpec{}, fmt.Errorf("%w: service %q requires Worker or StaticTarget", ErrInvalidServiceSpec, spec.Name)
		}
	case ServiceModeBridgeV1:
		if spec.Worker == nil && spec.StaticTarget == nil {
			return ServiceSpec{}, fmt.Errorf("%w: bridge_v1 service %q requires Worker or StaticTarget", ErrInvalidServiceSpec, spec.Name)
		}
	case ServiceModeRawTCP:
		if len(spec.TCPPrefix) == 0 {
			return ServiceSpec{}, fmt.Errorf("%w: raw_tcp_bridge service %q requires non-empty TCPPrefix", ErrInvalidServiceSpec, spec.Name)
		}
		if spec.Worker == nil && spec.StaticTarget == nil {
			return ServiceSpec{}, fmt.Errorf("%w: raw_tcp_bridge service %q requires Worker or StaticTarget", ErrInvalidServiceSpec, spec.Name)
		}
	case ServiceModeUDP:
		if len(spec.UDPPrefix) == 0 {
			return ServiceSpec{}, fmt.Errorf("%w: udp_bridge service %q requires non-empty UDPPrefix", ErrInvalidServiceSpec, spec.Name)
		}
		if spec.Worker == nil && spec.StaticTarget == nil {
			return ServiceSpec{}, fmt.Errorf("%w: udp_bridge service %q requires Worker or StaticTarget", ErrInvalidServiceSpec, spec.Name)
		}
	default:
		return ServiceSpec{}, fmt.Errorf("%w: unsupported ServiceMode %q", ErrInvalidServiceSpec, spec.Mode)
	}
	return spec, nil
}

func (k *Kernel) checkSelectorConflictsLocked(spec ServiceSpec) error {
	for otherName, otherGen := range k.services {
		if otherName == spec.Name {
			continue
		}
		if spec.HTTPRoutePrefix != "" && otherGen.spec.HTTPRoutePrefix == spec.HTTPRoutePrefix {
			return fmt.Errorf("%w: HTTPRoutePrefix %q already owned by %q", ErrSelectorConflict, spec.HTTPRoutePrefix, otherName)
		}
		if len(spec.TCPPrefix) > 0 && len(otherGen.spec.TCPPrefix) > 0 && prefixesOverlap(spec.TCPPrefix, otherGen.spec.TCPPrefix) {
			return fmt.Errorf("%w: TCPPrefix %q overlaps with active service %q", ErrSelectorConflict, string(spec.TCPPrefix), otherName)
		}
		if len(spec.UDPPrefix) > 0 && len(otherGen.spec.UDPPrefix) > 0 && prefixesOverlap(spec.UDPPrefix, otherGen.spec.UDPPrefix) {
			return fmt.Errorf("%w: UDPPrefix %q overlaps with active service %q", ErrSelectorConflict, string(spec.UDPPrefix), otherName)
		}
	}
	return nil
}

func prefixesOverlap(a, b []byte) bool {
	if len(a) <= len(b) {
		return string(b[:len(a)]) == string(a)
	}
	return string(a[:len(b)]) == string(b)
}

func (k *Kernel) spawnSupervisedWorkerInstance(
	ctx context.Context,
	spec ServiceSpec,
	procName string,
	sockSuffix string,
	trustPol ExecutableTrustPolicy,
) (target bridge.TargetEndpoint, unixSock string, redactedEnv map[string]string, err error) {
	w := spec.Worker
	var allocPort int
	var tcpAddr, udpAddr string

	if w.UseUnixSocket {
		shortName := spec.Name
		if len(shortName) > 14 {
			shortName = shortName[:14]
		}
		unixSock = filepath.Join(k.ipcDir, fmt.Sprintf("%s-%s.sock", shortName, sockSuffix))
		_ = os.Remove(unixSock)
	}
	if w.AllocatePort {
		if spec.Mode == ServiceModeUDP {
			allocPort, err = reserveEphemeralUDPPort()
		} else {
			allocPort, err = reserveEphemeralTCPPort()
		}
		if err != nil {
			return bridge.TargetEndpoint{}, "", nil, err
		}
		tcpAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(allocPort))
		udpAddr = tcpAddr
	}

	expand := func(s string) string {
		out := strings.ReplaceAll(s, "{UNIX_SOCKET}", unixSock)
		out = strings.ReplaceAll(out, "{IPC_DIR}", k.ipcDir)
		out = strings.ReplaceAll(out, "{TCP_ADDR}", tcpAddr)
		out = strings.ReplaceAll(out, "{UDP_ADDR}", udpAddr)
		if allocPort > 0 {
			out = strings.ReplaceAll(out, "{PORT}", strconv.Itoa(allocPort))
		}
		return out
	}

	expandedArgs := make([]string, len(w.Args))
	for i, a := range w.Args {
		expandedArgs[i] = expand(a)
	}
	expandedEnv := make(map[string]string, len(w.Env))
	for ek, ev := range w.Env {
		expandedEnv[ek] = expand(ev)
	}

	validated, vErr := trustPol.ValidateLaunch(w.Command, expandedArgs, w.WorkingDir, expandedEnv)
	if vErr != nil {
		return bridge.TargetEndpoint{}, "", nil, vErr
	}

	if w.UseUnixSocket {
		target = bridge.TargetEndpoint{Network: "unix", Address: unixSock}
	} else if w.AllocatePort {
		if spec.Mode == ServiceModeUDP {
			target = bridge.TargetEndpoint{Network: "udp", Address: udpAddr}
		} else {
			target = bridge.TargetEndpoint{Network: "tcp", Address: tcpAddr}
		}
	} else if spec.StaticTarget != nil {
		target = *spec.StaticTarget
	} else {
		return bridge.TargetEndpoint{}, "", nil, fmt.Errorf("%w: Worker for %q must set UseUnixSocket, AllocatePort, or StaticTarget", ErrInvalidServiceSpec, spec.Name)
	}

	restartPol := w.RestartPolicy
	if restartPol == "" {
		restartPol = pm.RestartOnFailure
	}
	grace := w.GracePeriod
	if grace <= 0 {
		grace = 2 * time.Second
	}
	startupTimeout := w.StartupTimeout
	if startupTimeout <= 0 {
		startupTimeout = spec.ReadinessTimeout
	}

	var readinessProbe *pm.ProbeSpec
	if w.UseUnixSocket {
		readinessProbe = &pm.ProbeSpec{
			Type:     pm.ProbeFile,
			Target:   unixSock,
			Interval: 20 * time.Millisecond,
			Timeout:  250 * time.Millisecond,
		}
	} else if w.AllocatePort && spec.Mode != ServiceModeUDP {
		readinessProbe = &pm.ProbeSpec{
			Type:     pm.ProbeTCP,
			Target:   tcpAddr,
			Interval: 20 * time.Millisecond,
			Timeout:  250 * time.Millisecond,
		}
	}

	pmSpec := pm.ProcessSpec{
		Name:          procName,
		Group:         spec.RuntimeFamily,
		Instances:     1,
		Command:       validated.CanonicalCommand,
		Args:          validated.Args,
		ShellMode:     false,
		WorkingDir:    validated.CanonicalWorkDir,
		Env:           validated.RuntimeEnv,
		InheritEnv:    false,
		SecretEnvKeys: append([]string(nil), trustPol.SecretEnvKeys...),
		Mode:          pm.ModeService,
		RestartPolicy: restartPol,
		Backoff:       w.Backoff,
		Signals: pm.SignalPolicy{
			StopSignal:        "SIGTERM",
			ReloadSignal:      "SIGHUP",
			GracePeriod:       grace,
			KillProcessGroup:  true,
			PipeDrainDeadline: 200 * time.Millisecond,
		},
		Resources:      w.Resources,
		StartupTimeout: startupTimeout,
		ReadinessProbe: readinessProbe,
	}

	if rErr := k.supervisor.Register(pmSpec); rErr != nil {
		return bridge.TargetEndpoint{}, "", nil, rErr
	}
	startCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	sErr := k.supervisor.Start(startCtx, procName)
	cancel()
	if sErr != nil {
		_ = k.supervisor.Stop(context.Background(), procName)
		if unixSock != "" {
			_ = os.Remove(unixSock)
		}
		return bridge.TargetEndpoint{}, "", nil, sErr
	}
	return target, unixSock, validated.RedactedEnv, nil
}

func (k *Kernel) stageGeneration(
	ctx context.Context,
	spec ServiceSpec,
	genNum uint64,
	trustPol ExecutableTrustPolicy,
) (*serviceGeneration, error) {
	staged := &serviceGeneration{
		gen:  genNum,
		spec: spec,
		sem:  make(chan struct{}, spec.MaxConcurrent),
	}

	// Multi-worker pool scaling (Replicas > 1) for supervised BridgeV1 / HTTPWS services:
	if spec.Worker != nil && spec.Replicas > 1 && (spec.Mode == ServiceModeBridgeV1 || spec.Mode == ServiceModeHTTPWS) {
		staged.replicas = make([]*workerReplica, 0, spec.Replicas)
		for i := 0; i < spec.Replicas; i++ {
			procName := fmt.Sprintf("%s-g%d-r%d", spec.Name, genNum, i)
			sockSuffix := fmt.Sprintf("g%dr%d", genNum, i)
			tgt, uSock, redEnv, sErr := k.spawnSupervisedWorkerInstance(ctx, spec, procName, sockSuffix, trustPol)
			if sErr != nil {
				k.cleanupGeneration(ctx, staged, false)
				return nil, sErr
			}
			if i == 0 {
				staged.procName = procName
				staged.unixSocket = uSock
				staged.target = tgt
				staged.redactedEnv = redEnv
			}
			rep := &workerReplica{
				index:      i,
				procName:   procName,
				unixSocket: uSock,
				target:     tgt,
			}
			if spec.Mode == ServiceModeBridgeV1 {
				pool, pErr := k.newBridgePoolForSpec(spec, tgt)
				if pErr != nil {
					_ = k.supervisor.Stop(ctx, procName)
					k.cleanupGeneration(ctx, staged, false)
					return nil, pErr
				}
				rep.pool.Store(pool)
			} else if spec.Mode == ServiceModeHTTPWS {
				hRelay, hErr := k.buildHTTPRelayForSpec(spec, tgt)
				if hErr != nil {
					_ = k.supervisor.Stop(ctx, procName)
					k.cleanupGeneration(ctx, staged, false)
					return nil, hErr
				}
				rep.httpRelay = hRelay
			}
			if rErr := k.verifyTargetReadiness(ctx, spec, tgt); rErr != nil {
				_ = k.supervisor.Stop(ctx, procName)
				k.cleanupGeneration(ctx, staged, false)
				return nil, rErr
			}
			staged.replicas = append(staged.replicas, rep)
		}
		return staged, nil
	}

	// Single-worker or StaticTarget path:
	if spec.Worker != nil {
		procName := fmt.Sprintf("%s-g%d", spec.Name, genNum)
		sockSuffix := fmt.Sprintf("g%d", genNum)
		tgt, uSock, redEnv, sErr := k.spawnSupervisedWorkerInstance(ctx, spec, procName, sockSuffix, trustPol)
		if sErr != nil {
			return nil, sErr
		}
		staged.procName = procName
		staged.unixSocket = uSock
		staged.target = tgt
		staged.redactedEnv = redEnv
	} else if spec.StaticTarget != nil {
		staged.target = *spec.StaticTarget
	}

	if err := k.wireRelaysForGeneration(ctx, staged); err != nil {
		k.cleanupGeneration(ctx, staged, false)
		return nil, err
	}
	return staged, nil
}

func (k *Kernel) buildHTTPRelayForSpec(spec ServiceSpec, target bridge.TargetEndpoint) (*bridge.HTTPRelay, error) {
	hCfg := bridge.DefaultHTTPRelayConfig(target)
	hCfg.Policy = k.destPolicy
	if spec.HeaderPolicy != nil {
		hCfg.HeaderPolicy = *spec.HeaderPolicy
	}
	if spec.StripHTTPPrefix {
		hCfg.StripPathPrefix = spec.HTTPRoutePrefix
	}
	hCfg.DialTimeout = spec.DialTimeout
	hCfg.StallTimeout = spec.StallTimeout
	hCfg.ResponseHeaderLimit = spec.ResponseHeaderLimit
	hCfg.MaxConcurrent = spec.MaxConcurrent
	return bridge.NewHTTPRelay(hCfg)
}

func (k *Kernel) wireRelaysForGeneration(ctx context.Context, staged *serviceGeneration) error {
	spec := staged.spec
	switch spec.Mode {
	case ServiceModeNativeGo:
		return nil

	case ServiceModeHTTPWS:
		relay, err := k.buildHTTPRelayForSpec(spec, staged.target)
		if err != nil {
			return err
		}
		staged.httpRelay = relay
		return k.verifyTargetReadiness(ctx, spec, staged.target)

	case ServiceModeFastCGI:
		docRoot := spec.FastCGIDocumentRoot
		if strings.TrimSpace(docRoot) == "" && spec.FastCGIScriptFilename != "" {
			docRoot = filepath.Dir(spec.FastCGIScriptFilename)
		}
		fCfg := bridge.DefaultFastCGIConfig(staged.target, docRoot, spec.FastCGIScriptFilename)
		fCfg.Policy = k.destPolicy
		if spec.HeaderPolicy != nil {
			fCfg.HeaderPolicy = *spec.HeaderPolicy
		}
		if spec.StripHTTPPrefix {
			fCfg.StripPathPrefix = spec.HTTPRoutePrefix
		}
		fCfg.MaxPoolSize = spec.MaxPoolSize
		fCfg.MaxConcurrent = spec.MaxConcurrent
		fCfg.DialTimeout = spec.DialTimeout
		relay, err := bridge.NewFastCGIRelay(fCfg)
		if err != nil {
			return err
		}
		staged.fcgiRelay = relay
		return k.verifyTargetReadiness(ctx, spec, staged.target)

	case ServiceModeBridgeV1:
		pool, err := k.newBridgePoolForSpec(spec, staged.target)
		if err != nil {
			return err
		}
		staged.bridgePool = pool
		if err := k.verifyTargetReadiness(ctx, spec, staged.target); err != nil {
			return err
		}
		if len(spec.TCPPrefix) > 0 {
			tCfg := bridge.DefaultTCPRelayConfig(staged.target)
			tCfg.Policy = k.destPolicy
			tCfg.DialTimeout = spec.DialTimeout
			tCfg.StallTimeout = spec.StallTimeout
			tCfg.MaxConcurrentStreams = spec.MaxConcurrent
			if string(spec.TCPPrefix) != string(bridge.WireMagicBytes[:]) {
				tCfg.StripInitialPrefix = spec.TCPPrefix
			}
			relay, err := bridge.NewTCPRelay(tCfg)
			if err != nil {
				return err
			}
			staged.tcpRelay = relay
		}
		return nil

	case ServiceModeRawTCP:
		tCfg := bridge.DefaultTCPRelayConfig(staged.target)
		tCfg.Policy = k.destPolicy
		tCfg.DialTimeout = spec.DialTimeout
		tCfg.StallTimeout = spec.StallTimeout
		tCfg.MaxConcurrentStreams = spec.MaxConcurrent
		relay, err := bridge.NewTCPRelay(tCfg)
		if err != nil {
			return err
		}
		staged.tcpRelay = relay
		return k.verifyTargetReadiness(ctx, spec, staged.target)

	case ServiceModeUDP:
		uCfg := bridge.DefaultUDPRelayConfig(staged.target)
		uCfg.Policy = k.destPolicy
		if spec.UDPMaxDatagramBytes > 0 {
			uCfg.MaxDatagramBytes = spec.UDPMaxDatagramBytes
		}
		if spec.UDPMaxSessions > 0 {
			uCfg.MaxSessions = spec.UDPMaxSessions
		}
		if spec.UDPMaxAmplification > 0 {
			uCfg.MaxAmplificationFactor = spec.UDPMaxAmplification
		}
		relay, err := bridge.NewUDPRelay(uCfg)
		if err != nil {
			return err
		}
		staged.udpRelay = relay
		return k.verifyTargetReadiness(ctx, spec, staged.target)
	}
	return nil
}

func (k *Kernel) newBridgePoolForSpec(spec ServiceSpec, target bridge.TargetEndpoint) (*bridge.ClientPool, error) {
	cCfg := bridge.DefaultClientConfig(target)
	cCfg.Policy = k.destPolicy
	cCfg.ServiceName = spec.Name
	cCfg.RequiredCapabilities = append([]string(nil), spec.RequiredCapabilities...)
	cCfg.DialTimeout = spec.DialTimeout
	cCfg.HandshakeTimeout = spec.ReadinessTimeout
	cCfg.MaxPoolSize = spec.MaxPoolSize
	cCfg.HostHandler = func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		if call != nil {
			if call.Headers == nil {
				call.Headers = make(map[string]string, 1)
			}
			call.Headers["x-rawgo-caller-service"] = spec.Name
		}
		return k.dispatchHostCallback(ctx, call)
	}
	cCfg.EventHandler = k.makeBridgeWorkerEventHandler(spec.Name)
	return bridge.NewClientPool(cCfg)
}

func (k *Kernel) verifyTargetReadiness(ctx context.Context, spec ServiceSpec, target bridge.TargetEndpoint) error {
	deadline := time.Now().Add(spec.ReadinessTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}

	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		switch spec.Mode {
		case ServiceModeBridgeV1:
			cCfg := bridge.DefaultClientConfig(target)
			cCfg.Policy = k.destPolicy
			cCfg.ServiceName = spec.Name
			cCfg.RequiredCapabilities = spec.RequiredCapabilities
			cCfg.DialTimeout = 500 * time.Millisecond
			cCfg.HandshakeTimeout = 750 * time.Millisecond
			cCfg.HostHandler = k.dispatchHostCallback
			cli, err := bridge.DialClient(attemptCtx, cCfg)
			cancel()
			if err == nil {
				_ = cli.Close()
				return nil
			}
			lastErr = err
			// Fail immediately (no retry loop needed) on deterministic contract/version/capability rejection!
			if bridge.CategoryOf(err) == bridge.CategoryIncompatibleContract ||
				bridge.CategoryOf(err) == bridge.CategoryPolicyRejected {
				return fmt.Errorf("%w: %v", ErrIncompatibleContract, err)
			}

		case ServiceModeHTTPWS, ServiceModeFastCGI, ServiceModeRawTCP:
			conn, err := bridge.DialValidatedStream(attemptCtx, target, k.destPolicy, 400*time.Millisecond)
			cancel()
			if err == nil {
				_ = conn.Close()
				return nil
			}
			lastErr = err
			if bridge.CategoryOf(err) == bridge.CategoryPolicyRejected {
				return err
			}

		case ServiceModeUDP:
			cancel()
			if len(spec.UDPProbePayload) == 0 {
				return nil
			}
			uAddr, rErr := net.ResolveUDPAddr("udp", target.Address)
			if rErr != nil {
				return rErr
			}
			uConn, dErr := net.DialUDP("udp", nil, uAddr)
			if dErr == nil {
				_ = uConn.SetDeadline(time.Now().Add(250 * time.Millisecond))
				_, wErr := uConn.Write(spec.UDPProbePayload)
				if wErr == nil {
					var buf [512]byte
					if n, rdErr := uConn.Read(buf[:]); rdErr == nil && n > 0 {
						_ = uConn.Close()
						return nil
					} else if rdErr != nil {
						lastErr = rdErr
					}
				} else {
					lastErr = wErr
				}
				_ = uConn.Close()
			} else {
				lastErr = dErr
			}

		default:
			cancel()
			return nil
		}

		// If the supervised process already exited/crashed during startup, fail fast.
		if spec.Worker != nil {
			// Check supervisor if process crashed permanently.
			select {
			case <-time.After(25 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		} else {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if lastErr == nil {
		lastErr = errors.New("readiness deadline exceeded")
	}
	return fmt.Errorf("kernel: service %q readiness check failed: %w", spec.Name, lastErr)
}

func (k *Kernel) activateUnifiedTransportRoutes(ctx context.Context, staged *serviceGeneration, prev *serviceGeneration) error {
	spec := staged.spec

	// Custom TCP prefix registration on unified.Server
	if len(spec.TCPPrefix) > 0 && staged.tcpRelay != nil {
		svcName := fmt.Sprintf("svc-tcp-%s", spec.Name)
		if prev != nil && prev.tcpServiceName == svcName {
			_ = k.unifiedSrv.UnregisterTCPService(ctx, svcName)
		}
		if err := k.unifiedSrv.RegisterTCPService(unified.TCPService{
			Name:               svcName,
			Prefix:             spec.TCPPrefix,
			MaxConcurrentConns: spec.MaxConcurrent,
			ConnHandler: func(connCtx context.Context, conn net.Conn) error {
				k.mu.RLock()
				cur := k.services[spec.Name]
				k.mu.RUnlock()
				if cur == nil {
					cur = staged
				}
				if cur.stopped.Load() || !cur.ready.Load() || cur.tcpRelay == nil {
					_ = conn.Close()
					return ErrServiceUnavailable
				}
				return cur.tcpRelay.HandleConn(connCtx, conn)
			},
		}); err != nil {
			return err
		}
		staged.tcpServiceName = svcName
	}

	// Custom UDP prefix registration on unified.Server
	if len(spec.UDPPrefix) > 0 && staged.udpRelay != nil {
		svcName := fmt.Sprintf("svc-udp-%s", spec.Name)
		if prev != nil && prev.udpServiceName == svcName {
			_ = k.unifiedSrv.UnregisterUDPService(ctx, svcName)
		}
		if err := k.unifiedSrv.RegisterUDPService(unified.UDPService{
			Name:                   svcName,
			Prefix:                 spec.UDPPrefix,
			MaxPacketBytes:         spec.UDPMaxDatagramBytes,
			MaxInFlight:            spec.MaxConcurrent,
			MaxAmplificationFactor: spec.UDPMaxAmplification,
			Handler: func(pktCtx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
				k.mu.RLock()
				cur := k.services[spec.Name]
				k.mu.RUnlock()
				if cur == nil {
					cur = staged
				}
				if cur.stopped.Load() || !cur.ready.Load() || cur.udpRelay == nil {
					return ErrServiceUnavailable
				}
				return cur.udpRelay.HandlePacket(pktCtx, pc, remoteAddr, packet)
			},
		}); err != nil {
			if staged.tcpServiceName != "" {
				_ = k.unifiedSrv.UnregisterTCPService(ctx, staged.tcpServiceName)
				staged.tcpServiceName = ""
			}
			return err
		}
		staged.udpServiceName = svcName
	}

	return nil
}

func (k *Kernel) withdrawUnifiedTransportRoutes(ctx context.Context, gen *serviceGeneration) {
	if gen == nil {
		return
	}
	if gen.tcpServiceName != "" {
		_ = k.unifiedSrv.UnregisterTCPService(ctx, gen.tcpServiceName)
	}
	if gen.udpServiceName != "" {
		_ = k.unifiedSrv.UnregisterUDPService(ctx, gen.udpServiceName)
	}
}

func (k *Kernel) registerInDiscovery(ctx context.Context, gen *serviceGeneration) (string, error) {
	spec := gen.spec
	meta := make(map[string]string, len(spec.Metadata)+6)
	for mk, mv := range spec.Metadata {
		if !discovery.IsSensitiveMetadataKey(mk) {
			meta[mk] = mv
		}
	}
	meta["runtime_family"] = spec.RuntimeFamily
	meta["mode"] = string(spec.Mode)
	if len(spec.Capabilities) > 0 {
		meta["capabilities"] = strings.Join(spec.Capabilities, ",")
	}
	if gen.unixSocket != "" {
		meta["ipc_socket"] = gen.unixSocket
	}

	host := "127.0.0.1"
	port := k.Port()
	if port <= 0 {
		port = 1
	}
	if uAddr := k.Addr(); uAddr != "" {
		if h, pStr, err := net.SplitHostPort(uAddr); err == nil {
			if ip := net.ParseIP(h); ip == nil || !ip.IsUnspecified() {
				host = h
			}
			if p, pErr := strconv.Atoi(pStr); pErr == nil && p > 0 {
				port = p
			}
		}
	}

	proto := "tcp"
	pathPart := ""
	switch spec.Mode {
	case ServiceModeHTTPWS, ServiceModeFastCGI, ServiceModeNativeGo:
		proto = "http"
		pathPart = spec.HTTPRoutePrefix
	case ServiceModeUDP:
		proto = "udp"
	}
	addrStr := proto + "://" + net.JoinHostPort(host, strconv.Itoa(port)) + strings.TrimRight(pathPart, "/")
	if proto == "tcp" || proto == "udp" {
		addrStr = net.JoinHostPort(host, strconv.Itoa(port))
	}

	res, err := k.registry.Register(ctx, discovery.RegisterRequest{
		OwnerID:        "rawgo-runtime-kernel",
		Generation:     gen.gen,
		ConflictPolicy: discovery.ConflictForceReplace,
		TTL:            1 * time.Hour,
		Instance: discovery.Instance{
			Namespace:  k.namespace,
			Service:    spec.Name,
			InstanceID: spec.Name,
			Version:    spec.Version,
			Lifecycle:  discovery.LifecycleActive,
			Readiness:  discovery.ReadinessReady,
			Liveness:   discovery.LivenessHealthy,
			Metadata:   meta,
			Endpoints: []discovery.Endpoint{
				{
					Name:     "unified",
					Protocol: proto,
					Address:  addrStr,
				},
			},
		},
	})
	if err != nil {
		return "", err
	}
	return res.LeaseID, nil
}

func (k *Kernel) rebuildHTTPPrefixOrderLocked() {
	var names []string
	for name, gen := range k.services {
		if gen.spec.HTTPRoutePrefix != "" && (gen.spec.Mode == ServiceModeHTTPWS || gen.spec.Mode == ServiceModeFastCGI || gen.spec.NativeHTTP != nil) {
			names = append(names, name)
		}
	}
	// Longest prefix first so "/rawpress/api" matches before "/rawpress".
	slices.SortFunc(names, func(a, b string) int {
		pa := k.services[a].spec.HTTPRoutePrefix
		pb := k.services[b].spec.HTTPRoutePrefix
		if len(pa) != len(pb) {
			return len(pb) - len(pa)
		}
		return strings.Compare(a, b)
	})
	k.httpPrefixOrder = names
}

func (k *Kernel) dispatchDynamicHTTP(w http.ResponseWriter, r *http.Request) {
	if k.enterprise != nil && k.enterprise.wafShield != nil {
		k.enterprise.wafShield.Middleware(http.HandlerFunc(k.dispatchDynamicHTTPAfterWAF)).ServeHTTP(w, r)
		return
	}
	k.dispatchDynamicHTTPAfterWAF(w, r)
}

func (k *Kernel) dispatchDynamicHTTPAfterWAF(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Path
	k.mu.RLock()
	var matched *serviceGeneration
	for _, svcName := range k.httpPrefixOrder {
		gen := k.services[svcName]
		if gen == nil {
			continue
		}
		pfx := gen.spec.HTTPRoutePrefix
		if pfx == "/" || reqPath == pfx || strings.HasPrefix(reqPath, strings.TrimRight(pfx, "/")+"/") {
			matched = gen
			break
		}
	}
	k.mu.RUnlock()

	if matched == nil {
		http.NotFound(w, r)
		return
	}
	if matched.stopped.Load() || !matched.ready.Load() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"SERVICE_UNAVAILABLE","service":%q}}`, matched.spec.Name)
		return
	}

	targetGen, cSlot := k.selectGenerationForTraffic(matched, r.Header.Get("X-RawGo-Canary"))

	// Start cross-language W3C HTTP ingress span and inject updated traceparent into r.Header!
	var span *telemetry.Span
	ctx := r.Context()
	if k.enterprise != nil && k.enterprise.tracer != nil {
		ctx, _ = telemetry.Extract(ctx, telemetry.HTTPCarrier(r.Header))
		ctx, span = k.enterprise.tracer.Start(
			ctx,
			"http."+targetGen.spec.Name,
			telemetry.WithServiceName("rawgo-unified-ingress"),
			telemetry.WithSpanKind("SERVER"),
			telemetry.WithTransport("http"),
			telemetry.WithOperation(r.Method+" "+r.URL.Path),
			telemetry.WithAttributes(map[string]any{
				"http.method":     r.Method,
				"http.path":       r.URL.Path,
				"runtime.service": targetGen.spec.Name,
				"runtime.mode":    string(targetGen.spec.Mode),
				"runtime.canary":  cSlot != nil,
			}),
		)
		r = r.Clone(ctx)
		telemetry.Inject(ctx, telemetry.HTTPCarrier(r.Header))
		w.Header().Set("X-Trace-ID", span.SpanContext().TraceID)
	}

	tw := &traceStatusResponseWriter{
		ResponseWriter: w,
		kernel:         k,
		status:         http.StatusOK,
	}
	defer func() {
		if span != nil {
			span.SetAttribute("http.status_code", tw.status)
			if tw.status >= 500 || tw.uncertain {
				span.SetStatus("ERROR", fmt.Sprintf("HTTP %d", tw.status))
			} else {
				span.SetStatus("OK", "")
			}
			span.End()
		}
		if cSlot != nil {
			k.recordCanaryOutcome(cSlot, tw.status >= 500, tw.uncertain)
		}
	}()

	if targetGen.spec.Mode == ServiceModeNativeGo && targetGen.spec.NativeHTTP != nil {
		select {
		case targetGen.sem <- struct{}{}:
			defer func() { <-targetGen.sem }()
			targetGen.spec.NativeHTTP.ServeHTTP(tw, r)
		default:
			http.Error(tw, `{"error":{"code":"SERVICE_OVERLOADED"}}`, http.StatusServiceUnavailable)
		}
		return
	}
	if targetGen.fcgiRelay != nil {
		targetGen.fcgiRelay.ServeHTTP(tw, r)
		return
	}
	if len(targetGen.replicas) > 0 {
		idx := int((targetGen.rrSeq.Add(1) - 1) % uint64(len(targetGen.replicas)))
		if rep := targetGen.replicas[idx]; rep != nil && rep.httpRelay != nil {
			rep.httpRelay.ServeHTTP(tw, r)
			return
		}
	}
	if targetGen.httpRelay != nil {
		targetGen.httpRelay.ServeHTTP(tw, r)
		return
	}
	http.NotFound(tw, r)
}

func (k *Kernel) acquireBridgeGeneration(serviceName string) (*serviceGeneration, func(), error) {
	clean := strings.TrimSpace(strings.ToLower(serviceName))
	k.mu.RLock()
	gen := k.services[clean]
	k.mu.RUnlock()
	if gen == nil {
		return nil, nil, fmt.Errorf("%w: %q", ErrServiceNotFound, clean)
	}
	if gen.stopped.Load() || !gen.ready.Load() || (gen.bridgePool == nil && len(gen.replicas) == 0) {
		return nil, nil, fmt.Errorf("%w: %q", ErrServiceUnavailable, clean)
	}
	select {
	case gen.sem <- struct{}{}:
		return gen, func() { <-gen.sem }, nil
	default:
		return nil, nil, fmt.Errorf("%w: %q", ErrServiceOverloaded, clean)
	}
}

func (k *Kernel) buildRBG1UnifiedGateway() *bridge.Server {
	cfg := bridge.DefaultServerConfig("rawgo-runtime-kernel")
	cfg.EventHandler = k.makeBridgeWorkerEventHandler("rbg1-gateway-peer")
	srv := bridge.NewServer(cfg)

	resolveTargetCall := func(call *bridge.CallContext) (string, bridge.CallRequest, error) {
		svcName := ""
		op := call.Operation
		if call.Headers != nil {
			svcName = strings.TrimSpace(call.Headers["x-rawgo-service"])
		}
		if idx := strings.IndexByte(op, ':'); idx > 0 {
			if svcName == "" {
				svcName = op[:idx]
			}
			op = op[idx+1:]
		} else if idx := strings.IndexByte(op, '/'); idx > 0 && svcName == "" {
			svcName = op[:idx]
			op = op[idx+1:]
		}
		if svcName == "" {
			return "", bridge.CallRequest{}, &bridge.BridgeError{
				Category: bridge.CategorySelectionRejected,
				Code:     "MISSING_TARGET_SERVICE",
				Stage:    bridge.StageBeforeWrite,
				Message:  "specify operation as '<service>:<operation>' or header 'x-rawgo-service'",
			}
		}
		return svcName, bridge.CallRequest{
			Operation:   op,
			Payload:     call.Payload,
			ContentType: call.ContentType,
			TraceID:     call.TraceID,
			Headers:     call.Headers,
			Idempotent:  call.Idempotent,
		}, nil
	}

	srv.SetFallbackUnaryHandler(func(ctx context.Context, call *bridge.CallContext) (*bridge.CallResponse, error) {
		if call.Operation == "kernel.ping" {
			return &bridge.CallResponse{
				Status:      200,
				ContentType: "application/json",
				Payload:     []byte(fmt.Sprintf(`{"ok":true,"service":"rawgo-runtime-kernel","pid":%d,"addr":%q,"trace_id":%q}`, os.Getpid(), k.Addr(), call.TraceID)),
			}, nil
		}
		svcName, fwdReq, err := resolveTargetCall(call)
		if err != nil {
			return nil, err
		}
		resp, callErr := k.CallBridge(ctx, svcName, fwdReq)
		if callErr != nil {
			if errors.Is(callErr, ErrServiceUnavailable) || errors.Is(callErr, ErrServiceNotFound) {
				return nil, &bridge.BridgeError{
					Category: bridge.CategoryUpstreamUnavailable,
					Code:     "SERVICE_UNAVAILABLE",
					Stage:    bridge.StageBeforeWrite,
					Message:  callErr.Error(),
				}
			}
			if errors.Is(callErr, ErrServiceOverloaded) {
				return nil, &bridge.BridgeError{
					Category: bridge.CategoryLocalOverload,
					Code:     "SERVICE_OVERLOADED",
					Stage:    bridge.StageBeforeWrite,
					Message:  callErr.Error(),
				}
			}
			return nil, callErr
		}
		return resp, nil
	})

	srv.SetFallbackStreamHandler(func(ctx context.Context, call *bridge.CallContext, sw *bridge.StreamWriter) (*bridge.CallResponse, error) {
		svcName, fwdReq, err := resolveTargetCall(call)
		if err != nil {
			return nil, err
		}
		return k.CallBridgeStream(ctx, svcName, fwdReq, func(ch bridge.StreamChunk) error {
			return sw.Send(ch.ContentType, ch.Payload)
		})
	})

	return srv
}

func (k *Kernel) watchSupervisorEvents() {
	defer k.eventLoopWG.Done()
	if k.pmSub == nil {
		return
	}
	for {
		select {
		case <-k.eventLoopStop:
			return
		case ev, ok := <-k.pmSub.Ch:
			if !ok {
				return
			}
			k.reconcileSupervisorEvent(ev)
		}
	}
}

func (k *Kernel) reconcileSupervisorEvent(ev pm.LifecycleEvent) {
	k.mu.RLock()
	var matched *serviceGeneration
	for _, g := range k.services {
		if g.procName != "" && g.procName == ev.ProcessName {
			matched = g
			break
		}
	}
	k.mu.RUnlock()
	if matched == nil || matched.stopped.Load() {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	switch ev.NewState {
	case pm.StateReady, pm.StateRunning:
		matched.ready.Store(true)
		active := discovery.LifecycleActive
		ready := discovery.ReadinessReady
		healthy := discovery.LivenessHealthy
		_, _ = k.registry.Update(ctx, discovery.UpdateRequest{
			Namespace:  k.namespace,
			Service:    matched.spec.Name,
			InstanceID: matched.spec.Name,
			Lifecycle:  &active,
			Readiness:  &ready,
			Liveness:   &healthy,
		})
	case pm.StateFailed, pm.StateExited, pm.StateBackoff, pm.StateCrashLoop:
		if ev.NewState == pm.StateCrashLoop {
			matched.ready.Store(false)
		}
		unready := discovery.ReadinessUnready
		unhealthy := discovery.LivenessUnhealthy
		_, _ = k.registry.Update(ctx, discovery.UpdateRequest{
			Namespace:  k.namespace,
			Service:    matched.spec.Name,
			InstanceID: matched.spec.Name,
			Readiness:  &unready,
			Liveness:   &unhealthy,
		})
	}
}

func (k *Kernel) closeRelaysAndPool(ctx context.Context, gen *serviceGeneration) {
	if gen == nil {
		return
	}
	for _, rep := range gen.replicas {
		rep.stopped.Store(true)
		if rep.httpRelay != nil {
			_ = rep.httpRelay.Shutdown(ctx)
		}
		if oldPool := rep.pool.Swap(nil); oldPool != nil {
			_ = oldPool.Close()
		}
	}
	if gen.fcgiRelay != nil {
		_ = gen.fcgiRelay.Close()
	}
	if gen.httpRelay != nil {
		_ = gen.httpRelay.Shutdown(ctx)
	}
	if gen.tcpRelay != nil {
		_ = gen.tcpRelay.Shutdown(ctx)
	}
	if gen.udpRelay != nil {
		_ = gen.udpRelay.Shutdown(ctx)
	}
	if gen.bridgePool != nil {
		_ = gen.bridgePool.Close()
	}
}

func (k *Kernel) cleanupGeneration(ctx context.Context, gen *serviceGeneration, deregisterDiscovery bool) {
	if gen == nil {
		return
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
	}
	k.closeRelaysAndPool(ctx, gen)
	for _, rep := range gen.replicas {
		if rep.procName != "" {
			_ = k.supervisor.Stop(ctx, rep.procName)
		}
		if rep.unixSocket != "" {
			_ = os.Remove(rep.unixSocket)
		}
	}
	if gen.procName != "" {
		_ = k.supervisor.Stop(ctx, gen.procName)
	}
	if gen.unixSocket != "" {
		_ = os.Remove(gen.unixSocket)
	}
	if deregisterDiscovery && gen.discoveryLeaseID != "" {
		_, _ = k.registry.Deregister(ctx, discovery.DeregisterRequest{
			Namespace:  k.namespace,
			Service:    gen.spec.Name,
			InstanceID: gen.spec.Name,
		})
	}
}

func (k *Kernel) snapshotService(gen *serviceGeneration) ServiceRuntimeStatus {
	var pState pm.ProcessState
	var pid int
	if gen.procName != "" {
		if st, err := k.supervisor.Status(gen.procName); err == nil {
			pState = st.State
			pid = st.PID
		}
	}
	var replicaPIDs []int
	for _, rep := range gen.replicas {
		if rep.procName != "" {
			if st, err := k.supervisor.Status(rep.procName); err == nil && st.PID > 0 {
				replicaPIDs = append(replicaPIDs, st.PID)
			}
		}
	}
	redacted := make(map[string]string, len(gen.redactedEnv))
	for ek, ev := range gen.redactedEnv {
		redacted[ek] = ev
	}

	var canaryActive bool
	var canaryGen uint64
	var canaryVer string
	var canaryWeight int
	var autoRollbacks uint64
	if k.enterprise != nil {
		k.enterprise.canaryMu.RLock()
		if slot := k.enterprise.canaries[gen.spec.Name]; slot != nil && !slot.rolledBack.Load() && slot.gen != nil {
			canaryActive = true
			canaryGen = slot.gen.gen
			canaryVer = slot.gen.spec.Version
			canaryWeight = int(slot.weightBps.Load())
		}
		if cnt := k.enterprise.autoRollbacks[gen.spec.Name]; cnt != nil {
			autoRollbacks = cnt.Load()
		}
		k.enterprise.canaryMu.RUnlock()
	}

	replicasCount := gen.spec.Replicas
	if replicasCount <= 0 {
		replicasCount = 1
	}

	return ServiceRuntimeStatus{
		Name:                gen.spec.Name,
		RuntimeFamily:       gen.spec.RuntimeFamily,
		Version:             gen.spec.Version,
		Mode:                gen.spec.Mode,
		Generation:          gen.gen,
		Replicas:            replicasCount,
		ActiveReplicaPIDs:   cloneSortedPIDs(replicaPIDs),
		ProcessName:         gen.procName,
		ProcessState:        pState,
		PID:                 pid,
		Target:              gen.target.String(),
		UnixSocket:          gen.unixSocket,
		Capabilities:        append([]string(nil), gen.spec.Capabilities...),
		Stopped:             gen.stopped.Load(),
		Ready:               gen.ready.Load() && !gen.stopped.Load(),
		RedactedEnv:         redacted,
		DiscoveryLeaseID:    gen.discoveryLeaseID,
		LastRecoveryDur:     time.Duration(gen.lastRecoveryNs.Load()),
		CanaryActive:        canaryActive,
		CanaryGeneration:    canaryGen,
		CanaryVersion:       canaryVer,
		CanaryWeightBps:     canaryWeight,
		CanaryAutoRollbacks: autoRollbacks,
		BridgeMetrics:       gen.metricsSnapshot(),
	}
}

func reserveEphemeralTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func reserveEphemeralUDPPort() (int, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port, nil
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func shortRandHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()&0xffffff, 16)
	}
	return hex.EncodeToString(b)
}
