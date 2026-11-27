package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var discardStdLogger = log.New(io.Discard, "", 0)

type bufferPool32K struct {
	pool sync.Pool
}

func newBufferPool32K() *bufferPool32K {
	return &bufferPool32K{
		pool: sync.Pool{
			New: func() any {
				buf := make([]byte, 32*1024)
				return &buf
			},
		},
	}
}

func (bp *bufferPool32K) Get() []byte {
	ptr := bp.pool.Get().(*[]byte)
	return *ptr
}

func (bp *bufferPool32K) Put(b []byte) {
	if cap(b) >= 32*1024 {
		b = b[:32*1024]
		bp.pool.Put(&b)
	}
}

type proxyRuntimeState struct {
	revision          uint64
	cfg               Config
	routes            []*compiledRoute
	defaultRoute      *compiledRoute
	pools             map[string]*backendPool
	poolList          []*backendPool
	destPolicy        *compiledDestinationPolicy
	trustedProxies    *compiledTrustedProxyPolicy
	maxHeaderBytes    int
	maxRequestBody    int64
	requestPolicy     RequestPolicyFunc
	errorResponder    ErrorResponderFunc
	hooks             Hooks
	securityWarnings  []string
}

// Proxy is a standalone, concurrency-safe HTTP/1.1, HTTPS, and HTTP/2 reverse proxy
// with backend pools, load balancing, active/passive health checks, atomic configuration
// updates, connection draining, and operational visibility.
//
// Constructing a Proxy via New starts zero background goroutines and opens zero network sockets.
type Proxy struct {
	activeState    atomic.Pointer[proxyRuntimeState]
	state          atomic.Int32 // 0=Constructed, 1=Running, 2=Draining, 3=Stopped
	nextGeneration atomic.Uint64
	bufPool        *bufferPool32K

	// Global admission semaphore
	admissionMu      sync.Mutex
	maxActive        int64
	maxQueued        int64
	queueTimeout     time.Duration
	queueSem         chan struct{}

	// Lifecycle & update coordination
	lifecycleMu sync.Mutex
	updateMu    sync.Mutex
	probeCancel context.CancelFunc
	probeWg     sync.WaitGroup

	// Active gauges
	activeRequests   atomic.Int64
	activeStreams    atomic.Int64
	activeUpgrades   atomic.Int64
	queuedAdmissions atomic.Int64

	// Cumulative counters
	requestsTotal             atomic.Uint64
	admissionRejectedTotal    atomic.Uint64
	retriesTotal              atomic.Uint64
	retryBudgetExhaustedTotal atomic.Uint64
	bytesInTotal              atomic.Uint64
	bytesOutTotal             atomic.Uint64
	probesTotal               atomic.Uint64
	probeFailuresTotal        atomic.Uint64
	staleProbesIgnoredTotal   atomic.Uint64
	healthTransitionsTotal    atomic.Uint64
	configReloadsTotal        atomic.Uint64
	configReloadFailuresTotal atomic.Uint64

	// Outcome counters
	outcomeSuccess          atomic.Uint64
	outcomeUpstreamStatus   atomic.Uint64
	outcomeUpstreamFailure  atomic.Uint64
	outcomeTimeout          atomic.Uint64
	outcomeClientDisconnect atomic.Uint64
	outcomeNoBackend        atomic.Uint64
	outcomeLocalOverload    atomic.Uint64
	outcomePolicyRejected   atomic.Uint64
	outcomeRouteNotFound    atomic.Uint64
}

const (
	proxyStateConstructed int32 = 0
	proxyStateRunning     int32 = 1
	proxyStateDraining    int32 = 2
	proxyStateStopped     int32 = 3
)

// New validates cfg and constructs a new Proxy without starting background workers or opening sockets.
func New(cfg Config) (*Proxy, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}

	p := &Proxy{
		bufPool: newBufferPool32K(),
	}
	p.state.Store(proxyStateConstructed)

	rtState, err := p.buildRuntimeState(cfg, nil, 1)
	if err != nil {
		return nil, err
	}
	p.activeState.Store(rtState)
	p.configureAdmissionBounds(cfg.Admission)

	return p, nil
}

func (p *Proxy) configureAdmissionBounds(adm AdmissionConfig) {
	p.admissionMu.Lock()
	defer p.admissionMu.Unlock()

	maxAct := int64(adm.MaxActiveRequests)
	if maxAct == 0 {
		maxAct = 4096
	}
	p.maxActive = maxAct

	maxQ := int64(max(0, adm.MaxQueuedRequests))
	p.maxQueued = maxQ

	qTimeout := adm.QueueTimeout
	if qTimeout <= 0 {
		qTimeout = time.Second
	}
	p.queueTimeout = qTimeout

	if maxAct > 0 {
		p.queueSem = make(chan struct{}, maxAct)
	} else {
		p.queueSem = nil
	}
}

func (p *Proxy) buildRuntimeState(cfg Config, prev *proxyRuntimeState, revision uint64) (*proxyRuntimeState, error) {
	if cfg.Timeouts == (TimeoutPolicy{}) {
		cfg.Timeouts = DefaultTimeoutPolicy()
	} else {
		def := DefaultTimeoutPolicy()
		cfg.Timeouts = mergeTimeoutPolicies(def, &cfg.Timeouts)
	}

	destPol, err := compileDestinationPolicy(cfg.DestinationPolicy)
	if err != nil {
		return nil, err
	}
	tpPol, err := compileTrustedProxyPolicy(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}

	var warnings []string
	if cfg.TrustedProxies.TrustLoopback {
		warnings = append(warnings, "trusted_proxies.trust_loopback is enabled")
	}

	pools := make(map[string]*backendPool, len(cfg.Pools))
	poolList := make([]*backendPool, 0, len(cfg.Pools))
	for _, poolCfg := range cfg.Pools {
		pName := strings.TrimSpace(poolCfg.Name)
		var prevPool *backendPool
		if prev != nil {
			prevPool = prev.pools[pName]
		}
		if poolCfg.TLS.InsecureSkipVerify {
			warnings = append(warnings, fmt.Sprintf("pool %q has tls.insecure_skip_verify enabled", pName))
		}
		bp, err := newBackendPool(p, poolCfg, cfg.Timeouts, destPol, prevPool)
		if err != nil {
			return nil, err
		}
		pools[pName] = bp
		poolList = append(poolList, bp)
	}

	// If any entire pool was removed during a reload, drain all of its backends
	if prev != nil {
		for prevName, prevPool := range prev.pools {
			if _, stillExists := pools[prevName]; !stillExists {
				prevPool.mu.RLock()
				oldBackends := append([]*backend(nil), prevPool.backends...)
				prevPool.mu.RUnlock()
				for _, b := range oldBackends {
					b.startDraining(prevPool.timeouts.DrainTimeout, true, "pool_removed")
				}
			}
		}
	}

	compiledRoutes := compileRoutes(cfg.Routes)
	// Preserve per-route counters when route ID is unchanged across reloads
	if prev != nil {
		prevRoutesByID := make(map[string]*compiledRoute, len(prev.routes))
		for _, r := range prev.routes {
			prevRoutesByID[r.id] = r
		}
		for _, r := range compiledRoutes {
			if oldR, ok := prevRoutesByID[r.id]; ok {
				r.matchedTotal.Store(oldR.matchedTotal.Load())
				r.activeTotal.Store(oldR.activeTotal.Load())
				r.errorsTotal.Store(oldR.errorsTotal.Load())
				r.bytesInTotal.Store(oldR.bytesInTotal.Load())
				r.bytesOutTotal.Store(oldR.bytesOutTotal.Load())
			}
		}
	}

	var defRoute *compiledRoute
	if defPool := strings.TrimSpace(cfg.DefaultPool); defPool != "" {
		defRoute = &compiledRoute{
			id:          "_default",
			pathPattern: "/",
			poolName:    defPool,
		}
	}

	maxHdr := cfg.MaxRequestHeaderValueBytes
	if maxHdr <= 0 {
		maxHdr = 8192
	}

	return &proxyRuntimeState{
		revision:         revision,
		cfg:              cfg,
		routes:           compiledRoutes,
		defaultRoute:     defRoute,
		pools:            pools,
		poolList:         poolList,
		destPolicy:       destPol,
		trustedProxies:   tpPol,
		maxHeaderBytes:   maxHdr,
		maxRequestBody:   cfg.Admission.MaxRequestBodyBytes,
		requestPolicy:    cfg.RequestPolicy,
		errorResponder:   cfg.ErrorResponder,
		hooks:            cfg.Hooks,
		securityWarnings: warnings,
	}, nil
}

// State returns the current lifecycle state of the Proxy.
func (p *Proxy) State() ProxyState {
	switch p.state.Load() {
	case proxyStateConstructed:
		return StateConstructed
	case proxyStateRunning:
		return StateRunning
	case proxyStateDraining:
		return StateDraining
	case proxyStateStopped:
		return StateStopped
	default:
		return StateStopped
	}
}

// Start transitions the Proxy to StateRunning and starts background active health-check workers
// for any pool with HealthCheck.Enabled == true. Start is idempotent and safe under concurrent calls.
func (p *Proxy) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	cur := p.state.Load()
	if cur == proxyStateDraining || cur == proxyStateStopped {
		return newError(CodeProxyClosed, ErrProxyClosed, "cannot start a draining or stopped proxy")
	}
	if cur == proxyStateRunning {
		return nil
	}

	pCtx, cancel := context.WithCancel(ctx)
	p.probeCancel = cancel
	p.state.Store(proxyStateRunning)

	p.probeWg.Add(1)
	go p.runHealthProbeSupervisor(pCtx)
	return nil
}

func (p *Proxy) runHealthProbeSupervisor(ctx context.Context) {
	defer p.probeWg.Done()

	lastTickByPool := make(map[string]time.Time)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			snap := p.activeState.Load()
			if snap == nil {
				continue
			}
			for _, bp := range snap.poolList {
				hc := bp.cfg.HealthCheck
				if hc == nil || !hc.Enabled {
					continue
				}
				interval := hc.Interval
				if interval <= 0 {
					interval = 5 * time.Second
				}
				last, ok := lastTickByPool[bp.name]
				if !ok || now.Sub(last) >= interval {
					lastTickByPool[bp.name] = now
					bp.probePoolOnce(ctx, snap.destPolicy)
				}
			}
		}
	}
}

// Shutdown gracefully drains active requests, long-lived streams, and upgraded connections,
// stops background health check workers, and closes owned idle transport connections.
// Shutdown is idempotent and safe under concurrent or repeated calls.
func (p *Proxy) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	p.lifecycleMu.Lock()
	cur := p.state.Load()
	if cur == proxyStateStopped {
		p.lifecycleMu.Unlock()
		return nil
	}
	if cur == proxyStateDraining {
		p.lifecycleMu.Unlock()
		// Wait for ongoing shutdown or context expiry
		for p.state.Load() != proxyStateStopped {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
		return nil
	}
	p.state.Store(proxyStateDraining)
	cancelProbes := p.probeCancel
	p.probeCancel = nil
	p.lifecycleMu.Unlock()

	start := time.Now()
	if cancelProbes != nil {
		cancelProbes()
	}
	p.probeWg.Wait()

	snap := p.activeState.Load()
	var allBackends []*backend
	defaultDrainTimeout := 10 * time.Second
	if snap != nil {
		if snap.cfg.Timeouts.DrainTimeout > 0 {
			defaultDrainTimeout = snap.cfg.Timeouts.DrainTimeout
		}
		for _, bp := range snap.poolList {
			bp.mu.RLock()
			allBackends = append(allBackends, bp.backends...)
			bp.mu.RUnlock()
		}
	}

	// Mark all backends as draining immediately so no in-flight retry can select them
	for _, b := range allBackends {
		b.workMu.Lock()
		if b.state.Load() != stateRemoved {
			b.state.Store(stateDraining)
		}
		b.workMu.Unlock()
		b.closeOwnedTransportIdleConnections()
	}

	// Determine effective drain deadline
	waitCtx := ctx
	var waitCancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		waitCtx, waitCancel = context.WithTimeout(ctx, defaultDrainTimeout)
		defer waitCancel()
	}

	// Wait until all active requests, streams, and upgrades finish or waitCtx expires
	forced := 0
	var shutdownErr error
	for {
		totalActive := p.activeRequests.Load() + p.activeStreams.Load() + p.activeUpgrades.Load()
		if totalActive <= 0 {
			break
		}
		select {
		case <-waitCtx.Done():
			shutdownErr = waitCtx.Err()
			for _, b := range allBackends {
				b.workMu.Lock()
				forced += len(b.activeWork)
				b.workMu.Unlock()
				b.forceTerminateActiveWork(ErrProxyDraining)
			}
			// Give force-terminated goroutines a brief moment to unwind their defers
			deadline := time.Now().Add(100 * time.Millisecond)
			for time.Now().Before(deadline) {
				if p.activeRequests.Load()+p.activeStreams.Load()+p.activeUpgrades.Load() <= 0 {
					break
				}
				time.Sleep(2 * time.Millisecond)
			}
			goto doneWaiting
		case <-time.After(5 * time.Millisecond):
		}
	}

doneWaiting:
	for _, b := range allBackends {
		b.closeOwnedTransportIdleConnections()
	}

	p.state.Store(proxyStateStopped)
	errStr := ""
	if shutdownErr != nil {
		errStr = shutdownErr.Error()
	}
	p.emitShutdownEvent(ShutdownEvent{
		ForcedTerminations: forced,
		Duration:           time.Since(start),
		Error:              errStr,
		Timestamp:          time.Now().UTC(),
	})
	return shutdownErr
}

// Close immediately initiates shutdown with a bounded 5-second drain context.
func (p *Proxy) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.Shutdown(ctx)
}

// ============================================================================
// Atomic Configuration, Pool, Backend, and Route Updates
// ============================================================================

// UpdateConfig validates nextCfg and atomically activates it without dropping active traffic.
// If validation fails, the existing configuration remains active and untouched.
func (p *Proxy) UpdateConfig(nextCfg Config) error {
	p.updateMu.Lock()
	defer p.updateMu.Unlock()

	curState := p.state.Load()
	if curState == proxyStateDraining || curState == proxyStateStopped {
		return newError(CodeProxyClosed, ErrProxyClosed, "cannot update configuration while proxy is draining or stopped")
	}

	prev := p.activeState.Load()
	nextRev := uint64(1)
	if prev != nil {
		nextRev = prev.revision + 1
	}

	// Preserve existing hooks/policy/error responder when nextCfg leaves them nil
	if prev != nil {
		if nextCfg.RequestPolicy == nil {
			nextCfg.RequestPolicy = prev.requestPolicy
		}
		if nextCfg.ErrorResponder == nil {
			nextCfg.ErrorResponder = prev.errorResponder
		}
		if nextCfg.Hooks.isZero() {
			nextCfg.Hooks = prev.hooks
		}
		if nextCfg.ShadowMirror == nil {
			nextCfg.ShadowMirror = prev.cfg.ShadowMirror
		}
	}

	if err := ValidateConfig(nextCfg); err != nil {
		p.configReloadFailuresTotal.Add(1)
		p.emitConfigReloadEvent(ConfigReloadEvent{
			Revision:  prev.revision,
			Applied:   false,
			Error:     err.Error(),
			Timestamp: time.Now().UTC(),
		})
		return err
	}

	nextRT, err := p.buildRuntimeState(nextCfg, prev, nextRev)
	if err != nil {
		p.configReloadFailuresTotal.Add(1)
		p.emitConfigReloadEvent(ConfigReloadEvent{
			Revision:  prev.revision,
			Applied:   false,
			Error:     err.Error(),
			Timestamp: time.Now().UTC(),
		})
		return err
	}

	p.activeState.Store(nextRT)
	p.configReloadsTotal.Add(1)
	p.emitConfigReloadEvent(ConfigReloadEvent{
		Revision:  nextRev,
		Applied:   true,
		Pools:     len(nextCfg.Pools),
		Routes:    len(nextCfg.Routes),
		Timestamp: time.Now().UTC(),
	})
	return nil
}

// UpsertPool adds or replaces a backend pool atomically after validation.
func (p *Proxy) UpsertPool(pool PoolConfig) error {
	p.updateMu.Lock()
	snap := p.activeState.Load()
	cfg := cloneConfig(snap.cfg)
	p.updateMu.Unlock()

	pName := strings.TrimSpace(pool.Name)
	found := false
	for i := range cfg.Pools {
		if strings.TrimSpace(cfg.Pools[i].Name) == pName {
			cfg.Pools[i] = pool
			found = true
			break
		}
	}
	if !found {
		cfg.Pools = append(cfg.Pools, pool)
	}
	return p.UpdateConfig(cfg)
}

// UpdatePoolBackends atomically updates the backend list of poolName, draining any removed backends.
func (p *Proxy) UpdatePoolBackends(poolName string, backends []BackendConfig) error {
	p.updateMu.Lock()
	snap := p.activeState.Load()
	cfg := cloneConfig(snap.cfg)
	p.updateMu.Unlock()

	pName := strings.TrimSpace(poolName)
	found := false
	for i := range cfg.Pools {
		if strings.TrimSpace(cfg.Pools[i].Name) == pName {
			cfg.Pools[i].Backends = append([]BackendConfig(nil), backends...)
			found = true
			break
		}
	}
	if !found {
		return newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("pool %q not found", poolName))
	}
	return p.UpdateConfig(cfg)
}

// DrainBackend transitions backendID in poolName into BackendDraining state immediately so no new requests
// or retries are routed to it, while allowing in-flight requests, response bodies, and upgraded connections
// to finish within DrainTimeout.
func (p *Proxy) DrainBackend(poolName, backendID string) error {
	snap := p.activeState.Load()
	if snap == nil {
		return newError(CodeProxyClosed, ErrProxyClosed, "proxy not initialized")
	}
	bp, ok := snap.pools[strings.TrimSpace(poolName)]
	if !ok {
		return newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("pool %q not found", poolName))
	}
	bp.mu.RLock()
	b, ok := bp.byID[strings.TrimSpace(backendID)]
	bp.mu.RUnlock()
	if !ok || b.state.Load() == stateRemoved {
		return newError(CodeBackendNotFound, ErrBackendNotFound, fmt.Sprintf("backend %q not found in pool %q", backendID, poolName))
	}
	b.startDraining(bp.timeouts.DrainTimeout, false, "explicit_drain")
	return nil
}

// UndrainBackend returns a draining backend to BackendHealthy state so it can resume accepting traffic.
func (p *Proxy) UndrainBackend(poolName, backendID string) error {
	snap := p.activeState.Load()
	if snap == nil {
		return newError(CodeProxyClosed, ErrProxyClosed, "proxy not initialized")
	}
	bp, ok := snap.pools[strings.TrimSpace(poolName)]
	if !ok {
		return newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("pool %q not found", poolName))
	}
	bp.mu.RLock()
	b, ok := bp.byID[strings.TrimSpace(backendID)]
	bp.mu.RUnlock()
	if !ok || b.state.Load() == stateRemoved {
		return newError(CodeBackendNotFound, ErrBackendNotFound, fmt.Sprintf("backend %q not found in pool %q", backendID, poolName))
	}

	b.healthMu.Lock()
	b.workMu.Lock()
	prev := backendStateFromInt32(b.state.Load())
	b.state.Store(stateHealthy)
	b.lastTransitionReason = "explicit_undrain"
	b.workMu.Unlock()
	b.healthMu.Unlock()

	if prev != BackendHealthy {
		p.healthTransitionsTotal.Add(1)
		p.emitHealthEvent(HealthTransitionEvent{
			Pool:       bp.name,
			BackendID:  b.id,
			Previous:   prev,
			Current:    BackendHealthy,
			Source:     "admin",
			Reason:     "explicit_undrain",
			Generation: b.generation,
			Timestamp:  time.Now().UTC(),
		})
	}
	return nil
}

// SetBackendHealth explicitly marks a backend as healthy or unhealthy (unless it is currently draining or removed).
func (p *Proxy) SetBackendHealth(poolName, backendID string, healthy bool, reason string) error {
	snap := p.activeState.Load()
	if snap == nil {
		return newError(CodeProxyClosed, ErrProxyClosed, "proxy not initialized")
	}
	bp, ok := snap.pools[strings.TrimSpace(poolName)]
	if !ok {
		return newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("pool %q not found", poolName))
	}
	bp.mu.RLock()
	b, ok := bp.byID[strings.TrimSpace(backendID)]
	bp.mu.RUnlock()
	if !ok {
		return newError(CodeBackendNotFound, ErrBackendNotFound, fmt.Sprintf("backend %q not found in pool %q", backendID, poolName))
	}

	var transition *HealthTransitionEvent
	now := time.Now().UTC()
	if reason == "" {
		reason = "admin_override"
	}

	b.healthMu.Lock()
	b.workMu.Lock()
	cur := b.state.Load()
	if cur == stateDraining || cur == stateRemoved {
		b.workMu.Unlock()
		b.healthMu.Unlock()
		return newError(CodeInvalidConfig, ErrInvalidConfig, fmt.Sprintf("cannot change health of draining or removed backend %q", backendID))
	}
	targetState := stateUnhealthy
	targetEnum := BackendUnhealthy
	if healthy {
		targetState = stateHealthy
		targetEnum = BackendHealthy
	}
	if cur != targetState {
		prevEnum := backendStateFromInt32(cur)
		b.state.Store(targetState)
		b.consecutiveFailures = 0
		b.consecutiveSuccesses = 0
		b.passiveFailures = 0
		if !healthy {
			b.unhealthySince = now
		} else {
			b.unhealthySince = time.Time{}
		}
		b.lastTransitionReason = reason
		transition = &HealthTransitionEvent{
			Pool:       bp.name,
			BackendID:  b.id,
			Previous:   prevEnum,
			Current:    targetEnum,
			Source:     "admin",
			Reason:     reason,
			Generation: b.generation,
			Timestamp:  now,
		}
	}
	b.workMu.Unlock()
	b.healthMu.Unlock()

	if transition != nil {
		p.healthTransitionsTotal.Add(1)
		p.emitHealthEvent(*transition)
	}
	return nil
}

// RemoveBackend removes backendID from poolName (so long as at least one backend remains in the pool)
// and drains its active connections prior to retirement.
func (p *Proxy) RemoveBackend(poolName, backendID string) error {
	p.updateMu.Lock()
	snap := p.activeState.Load()
	cfg := cloneConfig(snap.cfg)
	p.updateMu.Unlock()

	pName := strings.TrimSpace(poolName)
	bID := strings.TrimSpace(backendID)
	foundPool := false
	foundBackend := false

	for i := range cfg.Pools {
		if strings.TrimSpace(cfg.Pools[i].Name) == pName {
			foundPool = true
			kept := make([]BackendConfig, 0, len(cfg.Pools[i].Backends))
			for _, b := range cfg.Pools[i].Backends {
				if strings.TrimSpace(b.ID) == bID {
					foundBackend = true
					continue
				}
				kept = append(kept, b)
			}
			cfg.Pools[i].Backends = kept
			break
		}
	}
	if !foundPool {
		return newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("pool %q not found", poolName))
	}
	if !foundBackend {
		return newError(CodeBackendNotFound, ErrBackendNotFound, fmt.Sprintf("backend %q not found in pool %q", backendID, poolName))
	}
	return p.UpdateConfig(cfg)
}

// UpsertRoute adds or updates a RouteConfig atomically after validation.
func (p *Proxy) UpsertRoute(route RouteConfig) error {
	p.updateMu.Lock()
	snap := p.activeState.Load()
	cfg := cloneConfig(snap.cfg)
	p.updateMu.Unlock()

	rID := strings.TrimSpace(route.ID)
	found := false
	for i := range cfg.Routes {
		if strings.TrimSpace(cfg.Routes[i].ID) == rID {
			cfg.Routes[i] = route
			found = true
			break
		}
	}
	if !found {
		cfg.Routes = append(cfg.Routes, route)
	}
	return p.UpdateConfig(cfg)
}

// RemoveRoute removes a route by ID atomically after validation.
func (p *Proxy) RemoveRoute(routeID string) error {
	p.updateMu.Lock()
	snap := p.activeState.Load()
	cfg := cloneConfig(snap.cfg)
	p.updateMu.Unlock()

	rID := strings.TrimSpace(routeID)
	kept := make([]RouteConfig, 0, len(cfg.Routes))
	found := false
	for _, rt := range cfg.Routes {
		if strings.TrimSpace(rt.ID) == rID {
			found = true
			continue
		}
		kept = append(kept, rt)
	}
	if !found {
		return newError(CodeRouteNotFound, ErrRouteNotFound, fmt.Sprintf("route %q not found", routeID))
	}
	cfg.Routes = kept
	return p.UpdateConfig(cfg)
}

func cloneConfig(c Config) Config {
	out := c
	out.Pools = make([]PoolConfig, len(c.Pools))
	for i, p := range c.Pools {
		cp := p
		cp.Backends = make([]BackendConfig, len(p.Backends))
		for j, b := range p.Backends {
			cb := b
			cb.Metadata = cloneStringMap(b.Metadata)
			cp.Backends[j] = cb
		}
		if p.HealthCheck != nil {
			hc := *p.HealthCheck
			hc.Headers = cloneStringMap(p.HealthCheck.Headers)
			hc.ExpectedStatuses = append([]int(nil), p.HealthCheck.ExpectedStatuses...)
			cp.HealthCheck = &hc
		}
		if p.PassiveHealth != nil {
			ph := *p.PassiveHealth
			ph.TripStatusCodes = append([]int(nil), p.PassiveHealth.TripStatusCodes...)
			cp.PassiveHealth = &ph
		}
		if p.Timeouts != nil {
			tm := *p.Timeouts
			cp.Timeouts = &tm
		}
		if p.OutlierDetection != nil {
			od := *p.OutlierDetection
			cp.OutlierDetection = &od
		}
		out.Pools[i] = cp
	}
	out.Routes = make([]RouteConfig, len(c.Routes))
	for i, r := range c.Routes {
		cr := r
		cr.Hosts = append([]string(nil), r.Hosts...)
		cr.Methods = append([]string(nil), r.Methods...)
		cr.Headers = append([]HeaderMatch(nil), r.Headers...)
		out.Routes[i] = cr
	}
	return out
}

// ============================================================================
// HTTP Reverse Proxy Request Execution (http.Handler)
// ============================================================================

// ServeHTTP implements http.Handler.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()
	p.requestsTotal.Add(1)

	snap := p.activeState.Load()
	clientIP := extractRemoteIP(r.RemoteAddr)
	redactedQ := ""
	reqPath := "/"
	if r != nil && r.URL != nil {
		if r.URL.Path != "" {
			reqPath = r.URL.Path
		}
		redactedQ = RedactQuery(r.URL.RawQuery)
	}

	// 1. Reject traffic if proxy is draining or stopped
	st := p.state.Load()
	if st == proxyStateDraining || st == proxyStateStopped || snap == nil {
		p.admissionRejectedTotal.Add(1)
		p.recordOutcomeCounter(OutcomeLocalOverload)
		p.writeErrorResponse(w, r, snap, http.StatusServiceUnavailable, OutcomeLocalOverload, ErrProxyDraining)
		p.emitRequestEvent(RequestEvent{
			Method:        safeMethod(r),
			Host:          safeHost(r),
			Path:          reqPath,
			RedactedQuery: redactedQ,
			ClientIP:      clientIP,
			StatusCode:    http.StatusServiceUnavailable,
			Outcome:       OutcomeLocalOverload,
			Duration:      time.Since(startTime),
			Error:         ErrProxyDraining.Error(),
			Timestamp:     time.Now().UTC(),
		})
		return
	}

	// 2. Validate inbound HTTP framing, Host, URL, and path security boundaries
	if err := validateInboundRequest(r); err != nil {
		status := http.StatusBadRequest
		if r != nil && r.Method == http.MethodConnect {
			status = http.StatusMethodNotAllowed
		}
		p.recordOutcomeCounter(OutcomePolicyRejected)
		p.writeErrorResponse(w, r, snap, status, OutcomePolicyRejected, err)
		p.emitRequestEvent(RequestEvent{
			Method:        safeMethod(r),
			Host:          safeHost(r),
			Path:          reqPath,
			RedactedQuery: redactedQ,
			ClientIP:      clientIP,
			StatusCode:    status,
			Outcome:       OutcomePolicyRejected,
			Duration:      time.Since(startTime),
			Error:         err.Error(),
			Timestamp:     time.Now().UTC(),
		})
		return
	}

	// 3. Global proxy admission & queue bound
	releaseGlobal, err := p.acquireGlobalAdmission(r.Context())
	if err != nil {
		outcome := OutcomeLocalOverload
		status := http.StatusServiceUnavailable
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if r.Context().Err() != nil {
				outcome = OutcomeClientDisconnect
				status = 499
			}
		}
		p.admissionRejectedTotal.Add(1)
		p.recordOutcomeCounter(outcome)
		p.writeErrorResponse(w, r, snap, status, outcome, err)
		p.emitRequestEvent(RequestEvent{
			Method:        r.Method,
			Host:          r.Host,
			Path:          reqPath,
			RedactedQuery: redactedQ,
			ClientIP:      clientIP,
			StatusCode:    status,
			Outcome:       outcome,
			Duration:      time.Since(startTime),
			Error:         err.Error(),
			Timestamp:     time.Now().UTC(),
		})
		return
	}
	defer releaseGlobal()

	// 4. Deterministic route matching
	reqHost, reqPort := splitRequestHostPort(r.Host)
	var matchedRoute *compiledRoute
	for _, rt := range snap.routes {
		if rt.matches(r, reqHost, reqPort) {
			matchedRoute = rt
			break
		}
	}
	if matchedRoute == nil {
		matchedRoute = snap.defaultRoute
	}
	if matchedRoute == nil {
		err := newError(CodeRouteNotFound, ErrRouteNotFound, "no route matched request")
		p.recordOutcomeCounter(OutcomeRouteNotFound)
		p.writeErrorResponse(w, r, snap, http.StatusNotFound, OutcomeRouteNotFound, err)
		p.emitRequestEvent(RequestEvent{
			Method:        r.Method,
			Host:          r.Host,
			Path:          reqPath,
			RedactedQuery: redactedQ,
			ClientIP:      clientIP,
			StatusCode:    http.StatusNotFound,
			Outcome:       OutcomeRouteNotFound,
			Duration:      time.Since(startTime),
			Error:         err.Error(),
			Timestamp:     time.Now().UTC(),
		})
		return
	}

	matchedRoute.matchedTotal.Add(1)
	matchedRoute.activeTotal.Add(1)
	defer matchedRoute.activeTotal.Add(-1)

	pool, ok := snap.pools[matchedRoute.poolName]
	if !ok {
		err := newError(CodePoolNotFound, ErrPoolNotFound, fmt.Sprintf("pool %q not found", matchedRoute.poolName))
		matchedRoute.errorsTotal.Add(1)
		p.recordOutcomeCounter(OutcomeNoEligibleBackend)
		p.writeErrorResponse(w, r, snap, http.StatusServiceUnavailable, OutcomeNoEligibleBackend, err)
		p.emitRequestEvent(RequestEvent{
			RouteID:       matchedRoute.id,
			Pool:          matchedRoute.poolName,
			Method:        r.Method,
			Host:          r.Host,
			Path:          reqPath,
			RedactedQuery: redactedQ,
			ClientIP:      clientIP,
			StatusCode:    http.StatusServiceUnavailable,
			Outcome:       OutcomeNoEligibleBackend,
			Duration:      time.Since(startTime),
			Error:         err.Error(),
			Timestamp:     time.Now().UTC(),
		})
		return
	}

	// 5. Optional application request policy hook
	if snap.requestPolicy != nil {
		if err := snap.requestPolicy(r.Context(), r, matchedRoute.id, pool.name); err != nil {
			matchedRoute.errorsTotal.Add(1)
			p.recordOutcomeCounter(OutcomePolicyRejected)
			p.writeErrorResponse(w, r, snap, http.StatusForbidden, OutcomePolicyRejected, err)
			p.emitRequestEvent(RequestEvent{
				RouteID:       matchedRoute.id,
				Pool:          pool.name,
				Method:        r.Method,
				Host:          r.Host,
				Path:          reqPath,
				RedactedQuery: redactedQ,
				ClientIP:      clientIP,
				StatusCode:    http.StatusForbidden,
				Outcome:       OutcomePolicyRejected,
				Duration:      time.Since(startTime),
				Error:         err.Error(),
				Timestamp:     time.Now().UTC(),
			})
			return
		}
	}

	// 6. Determine WebSocket upgrade eligibility
	allowWS := pool.cfg.AllowWebSocketUpgrade
	if matchedRoute.allowWebSocketUpgrade != nil {
		allowWS = *matchedRoute.allowWebSocketUpgrade
	}
	isWSRequest := allowWS && isValidWebSocketUpgradeRequest(r)

	// 7. Enforce request body size cap if configured
	maxBody := snap.maxRequestBody
	if matchedRoute.maxRequestBodyBytes != 0 {
		maxBody = matchedRoute.maxRequestBodyBytes
	}
	if maxBody > 0 && r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	}

	// 7b. Optional bounded non-blocking shadow traffic mirror (route-level overrides proxy-level)
	if !isWSRequest {
		mirror := matchedRoute.cfg.ShadowMirror
		if mirror == nil {
			mirror = snap.cfg.ShadowMirror
		}
		if mirror != nil {
			mirror.MirrorRequest(r)
		}
	}

	// 8. Determine retry eligibility & replayable request body
	maxAttempts := pool.retryMaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	canRetryRequest := false
	var replayBuf []byte
	var replayBufUsed bool

	if maxAttempts > 1 && !isWSRequest {
		_, methodAllowed := pool.retryMethods[r.Method]
		if methodAllowed {
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
				// Non-idempotent methods require either explicit inclusion in RetryableMethods
				// AND (if AllowIdempotencyKeyRetries is set) an Idempotency-Key header.
				if pool.retryAllowIdempKey {
					idempKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
					if idempKey == "" {
						idempKey = strings.TrimSpace(r.Header.Get("X-Idempotency-Key"))
					}
					if idempKey == "" {
						methodAllowed = false
					}
				}
			}
		}
		if methodAllowed {
			if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 || r.GetBody != nil {
				canRetryRequest = true
			} else if pool.retryMaxReplayBytes > 0 && (r.ContentLength < 0 || r.ContentLength <= pool.retryMaxReplayBytes) {
				// Pre-read up to MaxReplayBodyBytes + 1 to see if body fits in replay buffer
				limited := io.LimitReader(r.Body, pool.retryMaxReplayBytes+1)
				buf, readErr := io.ReadAll(limited)
				if readErr == nil && int64(len(buf)) <= pool.retryMaxReplayBytes {
					_ = r.Body.Close()
					replayBuf = buf
					replayBufUsed = true
					canRetryRequest = true
				} else {
					// Body exceeds MaxReplayBodyBytes or failed during read: stitch read bytes back with remaining r.Body and disable retry
					r.Body = &prefixedReadCloser{
						Reader: io.MultiReader(bytes.NewReader(buf), r.Body),
						Closer: r.Body,
					}
					canRetryRequest = false
				}
			}
		}
	}
	if !canRetryRequest {
		maxAttempts = 1
	}

	// 9. Execute proxy attempt(s)
	excludedBackends := make(map[string]struct{})
	var (
		finalBackendID   string
		finalStatusCode  int
		finalOutcome     Outcome
		finalErr         error
		finalFailOpen    bool
		finalIsStream    bool
		finalIsUpgrade   bool
		uncertainOutcome bool
		totalBytesIn     int64
		totalBytesOut    int64
		attemptsMade     int
	)

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			// Check proxy state and remaining client context before retrying
			if p.state.Load() == proxyStateDraining || p.state.Load() == proxyStateStopped {
				break
			}
			if r.Context().Err() != nil {
				finalOutcome = OutcomeClientDisconnect
				finalErr = r.Context().Err()
				break
			}
			if !pool.consumeRetryToken() {
				p.retryBudgetExhaustedTotal.Add(1)
				break
			}

			// Compute exponential backoff
			backoff := pool.retryBackoff * time.Duration(1<<(attempt-2))
			if backoff > pool.retryMaxBackoff {
				backoff = pool.retryMaxBackoff
			}
			if dl, hasDL := r.Context().Deadline(); hasDL && time.Until(dl) <= backoff {
				break
			}

			p.retriesTotal.Add(1)
			reasonStr := ""
			if finalErr != nil {
				reasonStr = finalErr.Error()
			} else if finalStatusCode > 0 {
				reasonStr = fmt.Sprintf("status_%d", finalStatusCode)
			}
			p.emitRetryEvent(RetryEvent{
				RouteID:         matchedRoute.id,
				Pool:            pool.name,
				Attempt:         attempt,
				MaxAttempts:     maxAttempts,
				FailedBackendID: finalBackendID,
				Reason:          reasonStr,
				Backoff:         backoff,
				Timestamp:       time.Now().UTC(),
			})

			timer := time.NewTimer(backoff)
			select {
			case <-r.Context().Done():
				timer.Stop()
				finalOutcome = OutcomeClientDisconnect
				finalErr = r.Context().Err()
				goto finalizeRequest
			case <-timer.C:
			}
		}

		attemptsMade = attempt
		attemptRes := p.executeSingleAttempt(
			w, r, snap, matchedRoute, pool, clientIP, isWSRequest,
			replayBuf, replayBufUsed, attempt, maxAttempts, excludedBackends,
		)

		totalBytesIn += attemptRes.bytesIn
		totalBytesOut += attemptRes.bytesOut
		finalBackendID = attemptRes.backendID
		finalStatusCode = attemptRes.statusCode
		finalOutcome = attemptRes.outcome
		finalErr = attemptRes.err
		finalFailOpen = attemptRes.failOpenUsed
		finalIsStream = attemptRes.isStream
		finalIsUpgrade = attemptRes.isUpgrade
		if attemptRes.uncertain {
			uncertainOutcome = true
		}

		if !attemptRes.shouldRetry || attempt == maxAttempts {
			if attemptRes.wroteToClient {
				goto finalizeAfterWrite
			}
			break
		}
		if attemptRes.backendID != "" {
			excludedBackends[attemptRes.backendID] = struct{}{}
		}
	}

finalizeRequest:
	// If we reached here, no downstream response headers were committed yet (an error occurred or buffered retryable status finished).
	if finalStatusCode == 0 {
		switch finalOutcome {
		case OutcomeNoEligibleBackend:
			finalStatusCode = http.StatusServiceUnavailable
		case OutcomePolicyRejected:
			finalStatusCode = http.StatusForbidden
		case OutcomeTimeout:
			finalStatusCode = http.StatusGatewayTimeout
		case OutcomeClientDisconnect:
			finalStatusCode = 499
		default:
			finalStatusCode = http.StatusBadGateway
		}
	}
	if finalOutcome != OutcomeClientDisconnect {
		p.writeErrorResponse(w, r, snap, finalStatusCode, finalOutcome, finalErr)
	}

finalizeAfterWrite:
	p.bytesInTotal.Add(uint64(totalBytesIn))
	p.bytesOutTotal.Add(uint64(totalBytesOut))
	matchedRoute.bytesInTotal.Add(uint64(totalBytesIn))
	matchedRoute.bytesOutTotal.Add(uint64(totalBytesOut))
	if finalOutcome != OutcomeSuccess && finalOutcome != OutcomeUpstreamHTTPStatus {
		matchedRoute.errorsTotal.Add(1)
	}
	p.recordOutcomeCounter(finalOutcome)

	errMsg := ""
	if finalErr != nil {
		errMsg = finalErr.Error()
	}
	p.emitRequestEvent(RequestEvent{
		RouteID:          matchedRoute.id,
		Pool:             pool.name,
		BackendID:        finalBackendID,
		Method:           r.Method,
		Host:             r.Host,
		Path:             reqPath,
		RedactedQuery:    redactedQ,
		ClientIP:         clientIP,
		StatusCode:       finalStatusCode,
		Outcome:          finalOutcome,
		Attempts:         attemptsMade,
		FailOpenUsed:     finalFailOpen,
		IsStream:         finalIsStream,
		IsUpgrade:        finalIsUpgrade,
		UncertainOutcome: uncertainOutcome,
		BytesIn:          totalBytesIn,
		BytesOut:         totalBytesOut,
		Duration:         time.Since(startTime),
		Error:            errMsg,
		Timestamp:        time.Now().UTC(),
	})
}

type attemptResult struct {
	backendID     string
	statusCode    int
	outcome       Outcome
	err           error
	failOpenUsed  bool
	isStream      bool
	isUpgrade     bool
	uncertain     bool
	bytesIn       int64
	bytesOut      int64
	wroteToClient bool
	shouldRetry   bool
}

var errRetryableUpstreamStatus = errors.New("proxy: retryable upstream HTTP status")

func (p *Proxy) executeSingleAttempt(
	w http.ResponseWriter,
	r *http.Request,
	snap *proxyRuntimeState,
	route *compiledRoute,
	pool *backendPool,
	clientIP string,
	isWSRequest bool,
	replayBuf []byte,
	replayBufUsed bool,
	attempt int,
	maxAttempts int,
	excludedBackends map[string]struct{},
) (res attemptResult) {
	attemptCtx, attemptCancel := context.WithCancelCause(r.Context())
	defer attemptCancel(nil)

	lease, selErr := pool.selectAndAdmit(attemptCtx, r, route.id, clientIP, attemptCancel, excludedBackends)
	if selErr != nil {
		var pErr *Error
		if errors.As(selErr, &pErr) && pErr.Code == CodePolicyRejected {
			res.outcome = OutcomePolicyRejected
			res.statusCode = http.StatusForbidden
		} else {
			res.outcome = OutcomeNoEligibleBackend
			res.statusCode = http.StatusServiceUnavailable
		}
		res.err = selErr
		return res
	}
	defer lease.release()

	b := lease.backend
	b.requestsTotal.Add(1)
	res.backendID = b.id
	res.failOpenUsed = lease.failOpenUsed

	// Prepare request Timeout timer (automatically disarmed if upgraded or promoted to SSE stream)
	reqTimeout := pool.timeouts.RequestTimeout
	if route.requestTimeout != 0 {
		reqTimeout = route.requestTimeout
	}
	var reqTimer *time.Timer
	var streamTimer *time.Timer
	if reqTimeout > 0 && !isWSRequest {
		reqTimer = time.AfterFunc(reqTimeout, func() {
			attemptCancel(ErrUpstreamTimeout)
		})
		defer reqTimer.Stop()
	}
	defer func() {
		if streamTimer != nil {
			streamTimer.Stop()
		}
	}()

	// Prepare request body reader for this attempt
	var bodyReader io.ReadCloser
	if replayBufUsed {
		bodyReader = io.NopCloser(bytes.NewReader(replayBuf))
	} else if attempt > 1 && r.GetBody != nil {
		var gbErr error
		bodyReader, gbErr = r.GetBody()
		if gbErr != nil {
			res.outcome = OutcomeUpstreamFailure
			res.err = gbErr
			return res
		}
	} else {
		bodyReader = r.Body
	}

	var bytesInCounter atomic.Int64
	var requestBodyReadStarted atomic.Bool
	inForProxy := r.Clone(attemptCtx)
	if !isWSRequest {
		// Ensure unauthorized Upgrade headers on the inbound request are stripped BEFORE ReverseProxy inspects them
		stripHopByHopHeaders(inForProxy.Header, false)
	} else {
		stripHopByHopHeaders(inForProxy.Header, true)
	}

	if bodyReader != nil && bodyReader != http.NoBody {
		inForProxy.Body = &countingReadCloser{
			rc:      bodyReader,
			counter: &bytesInCounter,
			started: &requestBodyReadStarted,
		}
		if replayBufUsed {
			inForProxy.ContentLength = int64(len(replayBuf))
		}
	}

	prw := &proxyResponseWriter{
		inner:             w,
		lease:             lease,
		streamIdleTimeout: pool.timeouts.StreamIdleTimeout,
		bytesInCounter:    &bytesInCounter,
	}

	flushInterval := pool.cfg.FlushInterval
	if route.flushInterval != 0 {
		flushInterval = route.flushInterval
	}

	var rewriteErr error
	var proxyErr error
	var upstreamStatus int
	var retryRequested bool

	rp := &httputil.ReverseProxy{
		BufferPool:    p.bufPool,
		FlushInterval: flushInterval,
		Transport:     b.transport,
		ErrorLog:      discardStdLogger,
		Rewrite: func(pr *httputil.ProxyRequest) {
			// Sanitize hop-by-hop headers and Connection-nominated fields
			stripHopByHopHeaders(pr.Out.Header, isWSRequest)
			// Apply trusted proxy policy for X-Forwarded-* / Forwarded
			snap.trustedProxies.applyForwardingHeaders(r, pr.Out)
			// Apply explicit route URL path, query, host, and request header rewrites
			if err := applyRouteRewrite(r, pr.Out, route.cfg.Rewrite, b.targetURL, snap.maxHeaderBytes); err != nil {
				rewriteErr = err
				attemptCancel(err)
				return
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			upstreamStatus = resp.StatusCode

			// Strip hop-by-hop headers on non-101 responses and apply response header rewrites
			if resp.StatusCode != http.StatusSwitchingProtocols {
				stripHopByHopHeaders(resp.Header, false)
			}
			applyResponseHeaderRewrite(resp.Header, route.cfg.Rewrite)

			// Check if this status code should trigger a retry (only if attempt < maxAttempts and not committed)
			if attempt < maxAttempts && !prw.committed.Load() {
				if _, shouldRetryStatus := pool.retryStatusCodes[resp.StatusCode]; shouldRetryStatus {
					retryRequested = true
					return errRetryableUpstreamStatus
				}
			}

			// Detect 101 Switching Protocols or SSE stream to disarm RequestTimeout and promote lease
			if resp.StatusCode == http.StatusSwitchingProtocols {
				if !isWSRequest {
					return newError(CodePolicyRejected, ErrPolicyRejected, "unexpected 101 switching protocols from upstream")
				}
				res.isUpgrade = true
				if reqTimer != nil {
					reqTimer.Stop()
				}
				if pool.timeouts.StreamTimeout > 0 {
					streamTimer = time.AfterFunc(pool.timeouts.StreamTimeout, func() {
						attemptCancel(ErrUpstreamTimeout)
					})
				}
				return nil
			}

			ct := resp.Header.Get("Content-Type")
			if baseCT, _, _ := mime.ParseMediaType(ct); baseCT == "text/event-stream" {
				res.isStream = true
				lease.promoteToStream()
				if reqTimer != nil {
					reqTimer.Stop()
				}
				if pool.timeouts.StreamTimeout > 0 {
					streamTimer = time.AfterFunc(pool.timeouts.StreamTimeout, func() {
						attemptCancel(ErrUpstreamTimeout)
					})
				}
				if pool.timeouts.StreamIdleTimeout > 0 && resp.Body != nil {
					resp.Body = &idleTimeoutReadCloser{
						rc:      resp.Body,
						timeout: pool.timeouts.StreamIdleTimeout,
						cancel:  attemptCancel,
					}
				}
			}

			return nil
		},
		ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err error) {
			proxyErr = err
		},
	}

	var streamAborted bool
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					streamAborted = true
					return
				}
				panic(rec)
			}
		}()
		rp.ServeHTTP(prw, inForProxy)
	}()

	res.bytesIn = bytesInCounter.Load()
	res.bytesOut = prw.bytesOut.Load()
	res.wroteToClient = prw.committed.Load() || prw.hijacked.Load()
	if prw.hijacked.Load() {
		res.isUpgrade = true
	}

	b.bytesInTotal.Add(uint64(res.bytesIn))
	b.bytesOutTotal.Add(uint64(res.bytesOut))

	if rewriteErr != nil {
		res.outcome = OutcomePolicyRejected
		res.statusCode = http.StatusBadRequest
		res.err = rewriteErr
		return res
	}

	if retryRequested && errors.Is(proxyErr, errRetryableUpstreamStatus) {
		res.statusCode = upstreamStatus
		res.outcome = OutcomeUpstreamHTTPStatus
		res.shouldRetry = true
		pool.recordPassiveOutcome(b, OutcomeUpstreamHTTPStatus, upstreamStatus, fmt.Sprintf("status_%d", upstreamStatus))
		return res
	}

	if proxyErr != nil || streamAborted {
		cause := context.Cause(attemptCtx)
		if proxyErr == nil && cause != nil {
			proxyErr = cause
		}
		if proxyErr == nil && streamAborted {
			proxyErr = errors.New("stream copy aborted")
		}

		// Determine if outcome is uncertain (request body bytes were read/written or non-idempotent request reached wire)
		if requestBodyReadStarted.Load() || r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			res.uncertain = true
		}

		outcome, status := classifyProxyError(r, attemptCtx, proxyErr, upstreamStatus)
		res.outcome = outcome
		res.statusCode = status
		res.err = proxyErr

		if outcome != OutcomeClientDisconnect && outcome != OutcomePolicyRejected {
			b.errorsTotal.Add(1)
		}
		pool.recordPassiveOutcome(b, outcome, status, proxyErr.Error())

		if !res.wroteToClient && attempt < maxAttempts && (outcome == OutcomeUpstreamFailure || outcome == OutcomeTimeout) {
			res.shouldRetry = true
		}
		return res
	}

	// Completed without proxyErr
	if res.isUpgrade {
		res.statusCode = http.StatusSwitchingProtocols
		res.outcome = OutcomeSuccess
		pool.recordPassiveOutcome(b, OutcomeSuccess, http.StatusSwitchingProtocols, "")
		return res
	}

	status := prw.statusCode
	if status == 0 {
		status = upstreamStatus
	}
	if status == 0 {
		status = http.StatusOK
	}
	res.statusCode = status

	if status >= 400 {
		res.outcome = OutcomeUpstreamHTTPStatus
		if status >= 500 {
			b.errorsTotal.Add(1)
		}
	} else {
		res.outcome = OutcomeSuccess
	}
	pool.recordPassiveOutcome(b, res.outcome, status, fmt.Sprintf("status_%d", status))
	return res
}

func classifyProxyError(r *http.Request, attemptCtx context.Context, err error, upstreamStatus int) (Outcome, int) {
	if r != nil && r.Context().Err() != nil {
		// Downstream client disconnected or canceled its context
		return OutcomeClientDisconnect, 499
	}
	cause := context.Cause(attemptCtx)
	if errors.Is(cause, ErrUpstreamTimeout) || errors.Is(err, ErrUpstreamTimeout) || errors.Is(err, context.DeadlineExceeded) {
		return OutcomeTimeout, http.StatusGatewayTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return OutcomeTimeout, http.StatusGatewayTimeout
	}
	var pErr *Error
	if errors.As(err, &pErr) {
		if pErr.Code == CodeDestinationBlocked || pErr.Code == CodePolicyRejected {
			return OutcomePolicyRejected, http.StatusBadGateway
		}
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return OutcomePolicyRejected, http.StatusRequestEntityTooLarge
	}
	if upstreamStatus > 0 {
		return OutcomeUpstreamFailure, upstreamStatus
	}
	return OutcomeUpstreamFailure, http.StatusBadGateway
}

func (p *Proxy) acquireGlobalAdmission(ctx context.Context) (func(), error) {
	p.admissionMu.Lock()
	sem := p.queueSem
	maxQ := p.maxQueued
	qTimeout := p.queueTimeout
	p.admissionMu.Unlock()

	if sem == nil {
		return func() {}, nil
	}

	// Fast non-blocking acquire
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	default:
	}

	// Pool saturated: check if queuing is enabled and under MaxQueuedRequests
	if maxQ <= 0 {
		return nil, newError(CodeLocalOverload, ErrLocalOverload, "proxy active request limit reached")
	}
	for {
		curQ := p.queuedAdmissions.Load()
		if curQ >= maxQ {
			return nil, newError(CodeLocalOverload, ErrLocalOverload, "proxy admission queue limit reached")
		}
		if p.queuedAdmissions.CompareAndSwap(curQ, curQ+1) {
			break
		}
	}
	defer p.queuedAdmissions.Add(-1)

	timer := time.NewTimer(qTimeout)
	defer timer.Stop()

	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, newError(CodeLocalOverload, ErrLocalOverload, "proxy admission queue wait timed out")
	}
}

func (p *Proxy) recordOutcomeCounter(o Outcome) {
	switch o {
	case OutcomeSuccess:
		p.outcomeSuccess.Add(1)
	case OutcomeUpstreamHTTPStatus:
		p.outcomeUpstreamStatus.Add(1)
	case OutcomeUpstreamFailure:
		p.outcomeUpstreamFailure.Add(1)
	case OutcomeTimeout:
		p.outcomeTimeout.Add(1)
	case OutcomeClientDisconnect:
		p.outcomeClientDisconnect.Add(1)
	case OutcomeNoEligibleBackend:
		p.outcomeNoBackend.Add(1)
	case OutcomeLocalOverload:
		p.outcomeLocalOverload.Add(1)
	case OutcomePolicyRejected:
		p.outcomePolicyRejected.Add(1)
	case OutcomeRouteNotFound:
		p.outcomeRouteNotFound.Add(1)
	}
}

func (p *Proxy) writeErrorResponse(w http.ResponseWriter, r *http.Request, snap *proxyRuntimeState, status int, outcome Outcome, err error) {
	if snap != nil && snap.errorResponder != nil {
		snap.errorResponder(w, r, status, outcome, err)
		return
	}
	// Safe default JSON error response that never leaks internal upstream IPs, stack traces, or credentials.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(status)
	if r != nil && r.Method == http.MethodHead {
		return
	}
	msg := publicErrorMessage(status, outcome)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":   string(outcome),
		"status":  status,
		"message": msg,
	})
}

func publicErrorMessage(status int, outcome Outcome) string {
	switch outcome {
	case OutcomeRouteNotFound:
		return "The requested route was not found."
	case OutcomeNoEligibleBackend:
		return "No healthy upstream backend is currently available."
	case OutcomeLocalOverload:
		return "The proxy is currently at capacity or draining."
	case OutcomeTimeout:
		return "The upstream service timed out."
	case OutcomePolicyRejected:
		if status == http.StatusRequestEntityTooLarge {
			return "The request payload exceeds the maximum allowed size."
		}
		if status == http.StatusMethodNotAllowed {
			return "The requested HTTP method is not allowed."
		}
		return "The request was rejected by proxy security policy."
	default:
		return "The upstream service failed to fulfill the request."
	}
}

// ============================================================================
// ResponseWriter, Streaming & Hijacked Connection Wrappers
// ============================================================================

type proxyResponseWriter struct {
	inner             http.ResponseWriter
	lease             *admissionLease
	streamIdleTimeout time.Duration
	bytesInCounter    *atomic.Int64
	statusCode        int
	committed         atomic.Bool
	hijacked          atomic.Bool
	bytesOut          atomic.Int64
}

func (w *proxyResponseWriter) Header() http.Header {
	return w.inner.Header()
}

func (w *proxyResponseWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		// 1xx informational response (e.g. 100 Continue, 103 Early Hints)
		w.inner.WriteHeader(code)
		return
	}
	if w.committed.CompareAndSwap(false, true) {
		_ = http.NewResponseController(w.inner).EnableFullDuplex()
		w.statusCode = code
		w.inner.WriteHeader(code)
	}
}

func (w *proxyResponseWriter) Write(b []byte) (int, error) {
	if w.committed.CompareAndSwap(false, true) {
		_ = http.NewResponseController(w.inner).EnableFullDuplex()
		w.statusCode = http.StatusOK
		w.inner.WriteHeader(http.StatusOK)
	}
	n, err := w.inner.Write(b)
	if n > 0 {
		w.bytesOut.Add(int64(n))
	}
	return n, err
}

func (w *proxyResponseWriter) Flush() {
	if f, ok := w.inner.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *proxyResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	rc := http.NewResponseController(w.inner)
	conn, brw, err := rc.Hijack()
	if err != nil {
		return nil, nil, err
	}
	w.hijacked.Store(true)
	w.statusCode = http.StatusSwitchingProtocols

	var preRead []byte
	if brw != nil && brw.Reader != nil && brw.Reader.Buffered() > 0 {
		n := brw.Reader.Buffered()
		preRead = make([]byte, n)
		_, _ = io.ReadFull(brw.Reader, preRead)
	}

	tracked := &trackedUpgradeConn{
		Conn:        conn,
		preRead:     preRead,
		idleTimeout: w.streamIdleTimeout,
		bytesIn:     w.bytesInCounter,
		bytesOut:    &w.bytesOut,
	}
	w.lease.promoteToUpgrade(tracked)

	wrappedBRW := bufio.NewReadWriter(bufio.NewReader(tracked), bufio.NewWriter(tracked))
	return tracked, wrappedBRW, nil
}

func (w *proxyResponseWriter) Unwrap() http.ResponseWriter {
	return w.inner
}

type trackedUpgradeConn struct {
	net.Conn
	preRead     []byte
	idleTimeout time.Duration
	bytesIn     *atomic.Int64
	bytesOut    *atomic.Int64
}

func (c *trackedUpgradeConn) Read(p []byte) (int, error) {
	if len(c.preRead) > 0 {
		n := copy(p, c.preRead)
		c.preRead = c.preRead[n:]
		if c.bytesIn != nil && n > 0 {
			c.bytesIn.Add(int64(n))
		}
		return n, nil
	}
	if c.idleTimeout > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.idleTimeout))
	}
	n, err := c.Conn.Read(p)
	if n > 0 && c.bytesIn != nil {
		c.bytesIn.Add(int64(n))
	}
	return n, err
}

func (c *trackedUpgradeConn) Write(p []byte) (int, error) {
	if c.idleTimeout > 0 {
		_ = c.Conn.SetWriteDeadline(time.Now().Add(c.idleTimeout))
	}
	n, err := c.Conn.Write(p)
	if n > 0 && c.bytesOut != nil {
		c.bytesOut.Add(int64(n))
	}
	return n, err
}

func (c *trackedUpgradeConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

type countingReadCloser struct {
	rc      io.ReadCloser
	counter *atomic.Int64
	started *atomic.Bool
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	c.started.Store(true)
	n, err := c.rc.Read(p)
	if n > 0 {
		c.counter.Add(int64(n))
	}
	return n, err
}

func (c *countingReadCloser) Close() error {
	return c.rc.Close()
}

type prefixedReadCloser struct {
	io.Reader
	io.Closer
}

type idleTimeoutReadCloser struct {
	rc      io.ReadCloser
	timeout time.Duration
	cancel  context.CancelCauseFunc
}

func (r *idleTimeoutReadCloser) Read(p []byte) (int, error) {
	timer := time.AfterFunc(r.timeout, func() {
		r.cancel(ErrUpstreamTimeout)
	})
	defer timer.Stop()
	return r.rc.Read(p)
}

func (r *idleTimeoutReadCloser) Close() error {
	return r.rc.Close()
}

func safeMethod(r *http.Request) string {
	if r == nil {
		return ""
	}
	return r.Method
}

func safeHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	return r.Host
}
