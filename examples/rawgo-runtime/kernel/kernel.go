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

	"rawgo.local/primitives/bridge"
	"rawgo.local/primitives/discovery"
	"rawgo.local/primitives/pm"
	"rawgo.local/primitives/unified"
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
	HTTPRoutePrefix string
	StripHTTPPrefix bool
	TCPPrefix       []byte
	UDPPrefix       []byte
	NativeHTTP      http.Handler

	// Explicit static target when Worker is nil (external or pre-started local process):
	StaticTarget *bridge.TargetEndpoint

	// Supervised worker launch specification (validated against KernelConfig.TrustPolicy):
	Worker *WorkerLaunchSpec

	// Forwarded header policy (for ServiceModeHTTPWS, e.g. injecting X-Raw-Secret):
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
}

// KernelConfig configures the Application Runtime Kernel host.
type KernelConfig struct {
	ListenAddr       string
	UnifiedConfig    *unified.ServerConfig
	TrustPolicy      ExecutableTrustPolicy
	DestinationPol   *bridge.DestinationPolicy
	IPCDir           string // Must be short on macOS/BSD (< 60 chars); defaults to /tmp/rawgo-rt-<rand>.
	StateDir         string
	Namespace        string
	EnableRBG1Router bool // Exposes multiplexed rawgo.bridge/v1 ("RBG1") gateway on the unified TCP port.
	ShutdownTimeout  time.Duration
}

// ServiceRuntimeStatus reports the live operational state, active generation, PID, IPC endpoint,
// discovery readiness, and bridge telemetry of a hosted service.
type ServiceRuntimeStatus struct {
	Name              string                     `json:"name"`
	RuntimeFamily     string                     `json:"runtime_family"`
	Version           string                     `json:"version"`
	Mode              ServiceMode                `json:"mode"`
	Generation        uint64                     `json:"generation"`
	ProcessName       string                     `json:"process_name,omitempty"`
	ProcessState      pm.ProcessState            `json:"process_state,omitempty"`
	PID               int                        `json:"pid,omitempty"`
	Target            string                     `json:"target,omitempty"`
	UnixSocket        string                     `json:"unix_socket,omitempty"`
	Capabilities      []string                   `json:"capabilities,omitempty"`
	Stopped           bool                       `json:"stopped"`
	Ready             bool                       `json:"ready"`
	RedactedEnv       map[string]string          `json:"redacted_env,omitempty"`
	DiscoveryLeaseID  string                     `json:"discovery_lease_id,omitempty"`
	LastRecoveryDur   time.Duration              `json:"last_recovery_duration,omitempty"`
	BridgeMetrics     bridge.BridgeMetricsSnapshot `json:"bridge_metrics"`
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
	tcpRelay         *bridge.TCPRelay
	udpRelay         *bridge.UDPRelay
	bridgePool       *bridge.ClientPool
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
	cfg            KernelConfig
	ipcDir         string
	ownsIPCDir     bool
	namespace      string
	destPolicy     bridge.DestinationPolicy
	unifiedSrv     *unified.Server
	supervisor     *pm.Supervisor
	registry       *discovery.Registry
	rbg1Gateway    *bridge.Server
	pmSub          *pm.EventSubscription
	eventLoopStop  chan struct{}
	eventLoopWG    sync.WaitGroup

	mu             sync.RWMutex
	services       map[string]*serviceGeneration
	httpPrefixOrder []string // sorted longest-prefix-first
	genSeq         atomic.Uint64
	started        atomic.Bool
	closed         atomic.Bool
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

	gen.ready.Store(false)
	gen.stopped.Store(true)
	k.withdrawUnifiedTransportRoutes(ctx, gen)
	k.cleanupGeneration(ctx, gen, true)
	return nil
}

// CallBridge dispatches a unary rawgo.bridge/v1 request to a hosted ServiceModeBridgeV1 service,
// enforcing per-service concurrency budgets and preserving uncertain-outcome non-replay semantics.
func (k *Kernel) CallBridge(ctx context.Context, serviceName string, req bridge.CallRequest) (*bridge.CallResponse, error) {
	gen, release, err := k.acquireBridgeGeneration(serviceName)
	if err != nil {
		return nil, err
	}
	defer release()
	return gen.bridgePool.Call(ctx, req)
}

// CallBridgeStream dispatches a streaming rawgo.bridge/v1 request to a hosted ServiceModeBridgeV1
// service with ordered chunk callbacks and cooperative wire FrameCancel propagation on ctx cancel.
func (k *Kernel) CallBridgeStream(
	ctx context.Context,
	serviceName string,
	req bridge.CallRequest,
	onChunk func(bridge.StreamChunk) error,
) (*bridge.CallResponse, error) {
	gen, release, err := k.acquireBridgeGeneration(serviceName)
	if err != nil {
		return nil, err
	}
	defer release()
	return gen.bridgePool.CallStream(ctx, req, onChunk)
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
		if g.bridgePool != nil && !g.stopped.Load() {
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

	// 2. Drain and close all service relays and bridge pools.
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
	}

	// 3. Reap all supervised worker process groups via rawgo-pm.
	if err := k.supervisor.Shutdown(ctx); err != nil && firstErr == nil {
		firstErr = err
	}

	// 4. Close discovery registry.
	if err := k.registry.Shutdown(ctx); err != nil && firstErr == nil {
		firstErr = err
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

	switch spec.Mode {
	case ServiceModeNativeGo:
		if spec.NativeHTTP == nil && len(spec.TCPPrefix) == 0 && len(spec.UDPPrefix) == 0 {
			return ServiceSpec{}, fmt.Errorf("%w: native_go service %q requires NativeHTTP, TCPPrefix, or UDPPrefix", ErrInvalidServiceSpec, spec.Name)
		}
	case ServiceModeHTTPWS:
		if !strings.HasPrefix(spec.HTTPRoutePrefix, "/") {
			return ServiceSpec{}, fmt.Errorf("%w: http_ws_bridge service %q requires HTTPRoutePrefix starting with '/'", ErrInvalidServiceSpec, spec.Name)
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

	// 1. Resolve target endpoint and optionally validate + start supervised OS worker.
	if spec.Worker != nil {
		w := spec.Worker
		procName := fmt.Sprintf("%s-g%d", spec.Name, genNum)
		var unixSock string
		var allocPort int
		var tcpAddr, udpAddr string

		if w.UseUnixSocket {
			// Keep Unix socket filename concise so sun_path stays well below Darwin's 104-byte limit.
			shortName := spec.Name
			if len(shortName) > 18 {
				shortName = shortName[:18]
			}
			unixSock = filepath.Join(k.ipcDir, fmt.Sprintf("%s-g%d.sock", shortName, genNum))
			_ = os.Remove(unixSock)
		}
		if w.AllocatePort {
			var err error
			if spec.Mode == ServiceModeUDP {
				allocPort, err = reserveEphemeralUDPPort()
			} else {
				allocPort, err = reserveEphemeralTCPPort()
			}
			if err != nil {
				return nil, err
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

		// Enforce ExecutableTrustPolicy BEFORE registering or spawning any OS process!
		validated, err := trustPol.ValidateLaunch(w.Command, expandedArgs, w.WorkingDir, expandedEnv)
		if err != nil {
			return nil, err
		}

		if w.UseUnixSocket {
			staged.target = bridge.TargetEndpoint{Network: "unix", Address: unixSock}
		} else if w.AllocatePort {
			if spec.Mode == ServiceModeUDP {
				staged.target = bridge.TargetEndpoint{Network: "udp", Address: udpAddr}
			} else {
				staged.target = bridge.TargetEndpoint{Network: "tcp", Address: tcpAddr}
			}
		} else if spec.StaticTarget != nil {
			staged.target = *spec.StaticTarget
		} else {
			return nil, fmt.Errorf("%w: Worker for %q must set UseUnixSocket, AllocatePort, or StaticTarget", ErrInvalidServiceSpec, spec.Name)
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
			Name:           procName,
			Group:          spec.RuntimeFamily,
			Instances:      1,
			Command:        validated.CanonicalCommand,
			Args:           validated.Args,
			ShellMode:      false, // Unconditionally disabled for command-injection safety
			WorkingDir:     validated.CanonicalWorkDir,
			Env:            validated.RuntimeEnv,
			InheritEnv:     false,
			SecretEnvKeys:  append([]string(nil), trustPol.SecretEnvKeys...),
			Mode:           pm.ModeService,
			RestartPolicy:  restartPol,
			Backoff:        w.Backoff,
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

		if err := k.supervisor.Register(pmSpec); err != nil {
			return nil, err
		}
		staged.procName = procName
		staged.unixSocket = unixSock
		staged.redactedEnv = validated.RedactedEnv

		startCtx, cancel := context.WithTimeout(ctx, startupTimeout)
		err = k.supervisor.Start(startCtx, procName)
		cancel()
		if err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
	} else if spec.StaticTarget != nil {
		staged.target = *spec.StaticTarget
	}

	// 2. Construct protocol-specific bridge relays / pools and verify wire readiness & capabilities.
	switch spec.Mode {
	case ServiceModeNativeGo:
		// In-process Go handler; ready immediately.

	case ServiceModeHTTPWS:
		hCfg := bridge.DefaultHTTPRelayConfig(staged.target)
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
		relay, err := bridge.NewHTTPRelay(hCfg)
		if err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
		staged.httpRelay = relay
		if err := k.verifyTargetReadiness(ctx, spec, staged.target); err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}

	case ServiceModeBridgeV1:
		pool, err := k.newBridgePoolForSpec(spec, staged.target)
		if err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
		staged.bridgePool = pool
		if err := k.verifyTargetReadiness(ctx, spec, staged.target); err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
		if len(spec.TCPPrefix) > 0 {
			tCfg := bridge.DefaultTCPRelayConfig(staged.target)
			tCfg.Policy = k.destPolicy
			tCfg.DialTimeout = spec.DialTimeout
			tCfg.StallTimeout = spec.StallTimeout
			tCfg.MaxConcurrentStreams = spec.MaxConcurrent
			// Strip custom prefix if it isn't rawgo.bridge/v1's own "RBG1" magic.
			if string(spec.TCPPrefix) != string(bridge.WireMagicBytes[:]) {
				tCfg.StripInitialPrefix = spec.TCPPrefix
			}
			relay, err := bridge.NewTCPRelay(tCfg)
			if err != nil {
				k.cleanupGeneration(ctx, staged, false)
				return nil, err
			}
			staged.tcpRelay = relay
		}

	case ServiceModeRawTCP:
		tCfg := bridge.DefaultTCPRelayConfig(staged.target)
		tCfg.Policy = k.destPolicy
		tCfg.DialTimeout = spec.DialTimeout
		tCfg.StallTimeout = spec.StallTimeout
		tCfg.MaxConcurrentStreams = spec.MaxConcurrent
		relay, err := bridge.NewTCPRelay(tCfg)
		if err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
		staged.tcpRelay = relay
		if err := k.verifyTargetReadiness(ctx, spec, staged.target); err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}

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
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
		staged.udpRelay = relay
		if err := k.verifyTargetReadiness(ctx, spec, staged.target); err != nil {
			k.cleanupGeneration(ctx, staged, false)
			return nil, err
		}
	}

	return staged, nil
}

func (k *Kernel) newBridgePoolForSpec(spec ServiceSpec, target bridge.TargetEndpoint) (*bridge.ClientPool, error) {
	cCfg := bridge.DefaultClientConfig(target)
	cCfg.Policy = k.destPolicy
	cCfg.ServiceName = spec.Name
	cCfg.RequiredCapabilities = append([]string(nil), spec.RequiredCapabilities...)
	cCfg.DialTimeout = spec.DialTimeout
	cCfg.HandshakeTimeout = spec.ReadinessTimeout
	cCfg.MaxPoolSize = spec.MaxPoolSize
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

		case ServiceModeHTTPWS, ServiceModeRawTCP:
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
	case ServiceModeHTTPWS, ServiceModeNativeGo:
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
		if gen.spec.HTTPRoutePrefix != "" && (gen.spec.Mode == ServiceModeHTTPWS || gen.spec.NativeHTTP != nil) {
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
	if matched.spec.Mode == ServiceModeNativeGo && matched.spec.NativeHTTP != nil {
		select {
		case matched.sem <- struct{}{}:
			defer func() { <-matched.sem }()
			matched.spec.NativeHTTP.ServeHTTP(w, r)
		default:
			http.Error(w, `{"error":{"code":"SERVICE_OVERLOADED"}}`, http.StatusServiceUnavailable)
		}
		return
	}
	if matched.httpRelay != nil {
		matched.httpRelay.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

func (k *Kernel) acquireBridgeGeneration(serviceName string) (*serviceGeneration, func(), error) {
	clean := strings.TrimSpace(strings.ToLower(serviceName))
	k.mu.RLock()
	gen := k.services[clean]
	k.mu.RUnlock()
	if gen == nil {
		return nil, nil, fmt.Errorf("%w: %q", ErrServiceNotFound, clean)
	}
	if gen.stopped.Load() || !gen.ready.Load() || gen.bridgePool == nil {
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
	redacted := make(map[string]string, len(gen.redactedEnv))
	for ek, ev := range gen.redactedEnv {
		redacted[ek] = ev
	}
	return ServiceRuntimeStatus{
		Name:             gen.spec.Name,
		RuntimeFamily:    gen.spec.RuntimeFamily,
		Version:          gen.spec.Version,
		Mode:             gen.spec.Mode,
		Generation:       gen.gen,
		ProcessName:      gen.procName,
		ProcessState:     pState,
		PID:              pid,
		Target:           gen.target.String(),
		UnixSocket:       gen.unixSocket,
		Capabilities:     append([]string(nil), gen.spec.Capabilities...),
		Stopped:          gen.stopped.Load(),
		Ready:            gen.ready.Load() && !gen.stopped.Load(),
		RedactedEnv:      redacted,
		DiscoveryLeaseID: gen.discoveryLeaseID,
		LastRecoveryDur:  time.Duration(gen.lastRecoveryNs.Load()),
		BridgeMetrics:    gen.metricsSnapshot(),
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
