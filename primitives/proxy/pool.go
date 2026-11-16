package proxy

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	stateHealthy   int32 = 0
	stateUnhealthy int32 = 1
	stateDraining  int32 = 2
	stateRemoved   int32 = 3
)

func backendStateFromInt32(v int32) BackendState {
	switch v {
	case stateHealthy:
		return BackendHealthy
	case stateUnhealthy:
		return BackendUnhealthy
	case stateDraining:
		return BackendDraining
	case stateRemoved:
		return BackendRemoved
	default:
		return BackendUnhealthy
	}
}

type workKind int32

const (
	workOrdinaryRequest workKind = 0
	workStream          workKind = 1
	workUpgrade         workKind = 2
)

type trackedOperation struct {
	id          uint64
	kind        atomic.Int32
	cancel      context.CancelCauseFunc
	mu          sync.Mutex
	upgradeConn io.Closer
}

func (op *trackedOperation) setUpgradeConn(c io.Closer) {
	op.mu.Lock()
	op.upgradeConn = c
	op.mu.Unlock()
}

func (op *trackedOperation) forceTerminate(cause error) {
	if op.cancel != nil {
		op.cancel(cause)
	}
	op.mu.Lock()
	c := op.upgradeConn
	op.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

type admissionLease struct {
	backend      *backend
	op           *trackedOperation
	failOpenUsed bool
	released     atomic.Bool
}

// promoteToStream transitions an admitted request's classification from ordinary request to long-lived stream (e.g. SSE).
func (l *admissionLease) promoteToStream() {
	if l == nil || l.op == nil {
		return
	}
	if l.op.kind.CompareAndSwap(int32(workOrdinaryRequest), int32(workStream)) {
		l.backend.inFlightRequests.Add(-1)
		l.backend.inFlightStreams.Add(1)
		l.backend.proxy.activeRequests.Add(-1)
		l.backend.proxy.activeStreams.Add(1)
	}
}

// promoteToUpgrade transitions an admitted request's classification from ordinary request to hijacked protocol upgrade.
func (l *admissionLease) promoteToUpgrade(conn io.Closer) {
	if l == nil || l.op == nil {
		return
	}
	l.op.setUpgradeConn(conn)
	prev := workKind(l.op.kind.Swap(int32(workUpgrade)))
	switch prev {
	case workOrdinaryRequest:
		l.backend.inFlightRequests.Add(-1)
		l.backend.inFlightUpgrades.Add(1)
		l.backend.proxy.activeRequests.Add(-1)
		l.backend.proxy.activeUpgrades.Add(1)
	case workStream:
		l.backend.inFlightStreams.Add(-1)
		l.backend.inFlightUpgrades.Add(1)
		l.backend.proxy.activeStreams.Add(-1)
		l.backend.proxy.activeUpgrades.Add(1)
	}
}

// release completes the admitted work, decrements in-flight counters, and signals any drain waiters when inFlight reaches 0.
func (l *admissionLease) release() {
	if l == nil || !l.released.CompareAndSwap(false, true) {
		return
	}
	b := l.backend
	kind := workKind(l.op.kind.Load())
	switch kind {
	case workOrdinaryRequest:
		b.inFlightRequests.Add(-1)
		b.proxy.activeRequests.Add(-1)
	case workStream:
		b.inFlightStreams.Add(-1)
		b.proxy.activeStreams.Add(-1)
	case workUpgrade:
		b.inFlightUpgrades.Add(-1)
		b.proxy.activeUpgrades.Add(-1)
	}

	b.workMu.Lock()
	delete(b.activeWork, l.op.id)
	remaining := b.inFlightTotal.Add(-1)
	if remaining <= 0 && b.drainWaitCh != nil {
		close(b.drainWaitCh)
		b.drainWaitCh = nil
	}
	b.workMu.Unlock()
}

type backend struct {
	proxy              *Proxy
	poolName           string
	id                 string
	generation         uint64
	targetURL          *url.URL
	targetHost         string
	targetPort         int
	healthCheckPath    string
	serverName         string
	metadata           map[string]string
	transport          http.RoundTripper
	ownedHTTPTransport *http.Transport

	weight      atomic.Int64
	maxInFlight atomic.Int64
	state       atomic.Int32

	inFlightTotal    atomic.Int64
	inFlightRequests atomic.Int64
	inFlightStreams  atomic.Int64
	inFlightUpgrades atomic.Int64

	// Telemetry counters
	requestsTotal         atomic.Uint64
	errorsTotal           atomic.Uint64
	rejectedOverloadTotal atomic.Uint64
	bytesInTotal          atomic.Uint64
	bytesOutTotal         atomic.Uint64

	// Health & passive state protected by healthMu
	healthMu             sync.Mutex
	consecutiveSuccesses int
	consecutiveFailures  int
	passiveFailures      int
	unhealthySince       time.Time
	lastProbeAt          time.Time
	lastProbeLatency     time.Duration
	lastProbeError       string
	lastTransitionReason string

	// Active operations & drain synchronization protected by workMu
	workMu      sync.Mutex
	nextOpID    uint64
	activeWork  map[uint64]*trackedOperation
	drainWaitCh chan struct{}
	drainOnce   sync.Once
}

func newBackend(
	p *Proxy,
	poolCfg PoolConfig,
	bCfg BackendConfig,
	gen uint64,
	timeouts TimeoutPolicy,
	dest *compiledDestinationPolicy,
) (*backend, error) {
	u, err := parseAndValidateBackendURL(bCfg.URL, dest)
	if err != nil {
		return nil, err
	}

	host, portStr, splitErr := net.SplitHostPort(u.Host)
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if splitErr == nil {
		host = strings.Trim(host, "[]")
		if pNum, pErr := strconv.Atoi(portStr); pErr == nil {
			port = pNum
		}
	} else {
		host = strings.Trim(u.Hostname(), "[]")
	}

	weight := bCfg.Weight
	if weight <= 0 {
		weight = 1
	}

	var rt http.RoundTripper
	var ownedTr *http.Transport
	if bCfg.Transport != nil {
		rt = bCfg.Transport
	} else {
		sName := strings.TrimSpace(bCfg.ServerName)
		if sName == "" {
			sName = strings.TrimSpace(poolCfg.TLS.ServerName)
		}
		if sName == "" {
			sName = host
		}
		tlsCfg, err := buildTLSConfig(poolCfg.TLS, sName)
		if err != nil {
			return nil, err
		}

		maxIdle := poolCfg.MaxIdleConns
		if maxIdle <= 0 {
			maxIdle = 128
		}
		maxIdlePerHost := poolCfg.MaxIdleConnsPerHost
		if maxIdlePerHost <= 0 {
			maxIdlePerHost = 64
		}

		var proxyFunc func(*http.Request) (*url.URL, error)
		if poolCfg.HonorEnvProxy {
			proxyFunc = http.ProxyFromEnvironment
		}

		ownedTr = &http.Transport{
			Proxy:                 proxyFunc,
			DialContext:           dest.safeDialContext(timeouts.DialTimeout, timeouts.KeepAlive, host, port),
			TLSClientConfig:       tlsCfg,
			TLSHandshakeTimeout:   timeouts.TLSHandshakeTimeout,
			ResponseHeaderTimeout: timeouts.ResponseHeaderTimeout,
			ExpectContinueTimeout: timeouts.ExpectContinueTimeout,
			IdleConnTimeout:       timeouts.IdleConnTimeout,
			MaxIdleConns:          maxIdle,
			MaxIdleConnsPerHost:   maxIdlePerHost,
			MaxConnsPerHost:       poolCfg.MaxConnsPerHost,
			ForceAttemptHTTP2:     !poolCfg.DisableHTTP2 && u.Scheme == "https",
		}
		if poolCfg.DisableHTTP2 {
			ownedTr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
		}
		rt = ownedTr
	}

	b := &backend{
		proxy:              p,
		poolName:           strings.TrimSpace(poolCfg.Name),
		id:                 strings.TrimSpace(bCfg.ID),
		generation:         gen,
		targetURL:          u,
		targetHost:         host,
		targetPort:         port,
		healthCheckPath:    strings.TrimSpace(bCfg.HealthCheckPath),
		serverName:         strings.TrimSpace(bCfg.ServerName),
		metadata:           cloneStringMap(bCfg.Metadata),
		transport:          rt,
		ownedHTTPTransport: ownedTr,
		activeWork:         make(map[uint64]*trackedOperation),
	}
	b.weight.Store(int64(weight))
	b.maxInFlight.Store(int64(bCfg.MaxInFlight))

	switch {
	case bCfg.Draining:
		b.state.Store(stateDraining)
		b.lastTransitionReason = "configured_draining"
	case bCfg.InitiallyUnhealthy:
		b.state.Store(stateUnhealthy)
		b.unhealthySince = time.Now().UTC()
		b.lastTransitionReason = "initially_unhealthy"
	default:
		b.state.Store(stateHealthy)
		b.lastTransitionReason = "initial"
	}

	return b, nil
}

func (b *backend) sameTransportSpec(prevPoolCfg, nextPoolCfg PoolConfig, bCfg BackendConfig) bool {
	if b.id != strings.TrimSpace(bCfg.ID) {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(bCfg.URL))
	if err != nil {
		return false
	}
	if u.Path == "/" {
		u.Path = ""
	}
	if b.targetURL.String() != u.String() {
		return false
	}
	if b.serverName != strings.TrimSpace(bCfg.ServerName) {
		return false
	}
	if (b.ownedHTTPTransport == nil) != (bCfg.Transport != nil) {
		return false
	}
	if bCfg.Transport != nil && b.transport != bCfg.Transport {
		return false
	}
	if !samePoolTransportConfig(prevPoolCfg, nextPoolCfg) {
		return false
	}
	return true
}

func samePoolTransportConfig(a, b PoolConfig) bool {
	if a.DisableHTTP2 != b.DisableHTTP2 ||
		a.HonorEnvProxy != b.HonorEnvProxy ||
		a.MaxIdleConns != b.MaxIdleConns ||
		a.MaxIdleConnsPerHost != b.MaxIdleConnsPerHost ||
		a.MaxConnsPerHost != b.MaxConnsPerHost {
		return false
	}
	if (a.Timeouts == nil) != (b.Timeouts == nil) {
		return false
	}
	if a.Timeouts != nil && b.Timeouts != nil && *a.Timeouts != *b.Timeouts {
		return false
	}
	if a.TLS.ServerName != b.TLS.ServerName ||
		a.TLS.MinVersion != b.TLS.MinVersion ||
		a.TLS.InsecureSkipVerify != b.TLS.InsecureSkipVerify ||
		a.TLS.RootCAs != b.TLS.RootCAs ||
		!slices.Equal(a.TLS.RootCAPEM, b.TLS.RootCAPEM) ||
		!slices.Equal(a.TLS.ClientCertPEM, b.TLS.ClientCertPEM) ||
		!slices.Equal(a.TLS.ClientKeyPEM, b.TLS.ClientKeyPEM) ||
		len(a.TLS.ClientCertificates) != len(b.TLS.ClientCertificates) {
		return false
	}
	return true
}

func (b *backend) isEligible(allowUnhealthy bool) bool {
	st := b.state.Load()
	if st == stateDraining || st == stateRemoved {
		return false
	}
	if st == stateUnhealthy && !allowUnhealthy {
		return false
	}
	maxIF := b.maxInFlight.Load()
	if maxIF > 0 && b.inFlightTotal.Load() >= maxIF {
		return false
	}
	return true
}

// tryAdmit atomically verifies backend eligibility and reserves an in-flight slot.
func (b *backend) tryAdmit(allowUnhealthy bool, cancel context.CancelCauseFunc, failOpen bool) (*admissionLease, bool) {
	for {
		st := b.state.Load()
		if st == stateDraining || st == stateRemoved {
			return nil, false
		}
		if st == stateUnhealthy && !allowUnhealthy {
			return nil, false
		}
		cur := b.inFlightTotal.Load()
		maxIF := b.maxInFlight.Load()
		if maxIF > 0 && cur >= maxIF {
			b.rejectedOverloadTotal.Add(1)
			return nil, false
		}

		b.workMu.Lock()
		// Re-check under workMu to serialize against state transitions and drain channel creation
		st = b.state.Load()
		if st == stateDraining || st == stateRemoved || (st == stateUnhealthy && !allowUnhealthy) {
			b.workMu.Unlock()
			return nil, false
		}
		cur = b.inFlightTotal.Load()
		if maxIF > 0 && cur >= maxIF {
			b.workMu.Unlock()
			b.rejectedOverloadTotal.Add(1)
			return nil, false
		}

		b.inFlightTotal.Add(1)
		b.inFlightRequests.Add(1)
		b.proxy.activeRequests.Add(1)
		b.nextOpID++
		op := &trackedOperation{
			id:     b.nextOpID,
			cancel: cancel,
		}
		op.kind.Store(int32(workOrdinaryRequest))
		b.activeWork[op.id] = op
		b.workMu.Unlock()

		return &admissionLease{
			backend:      b,
			op:           op,
			failOpenUsed: failOpen,
		}, true
	}
}

func (b *backend) closeOwnedTransportIdleConnections() {
	if b.ownedHTTPTransport != nil {
		b.ownedHTTPTransport.CloseIdleConnections()
	}
}

// startDraining transitions the backend into BackendDraining state, closes idle keep-alive
// connections on owned transports so no idle sockets linger unnecessarily, waits up to
// drainTimeout for in-flight requests/streams/upgrades to complete, force-terminates any
// stragglers when drainTimeout expires, and optionally marks the backend BackendRemoved.
func (b *backend) startDraining(drainTimeout time.Duration, markRemovedWhenDone bool, reason string) {
	b.workMu.Lock()
	prev := BackendState(backendStateFromInt32(b.state.Load()))
	if prev == BackendRemoved {
		b.workMu.Unlock()
		return
	}
	b.state.Store(stateDraining)
	inFlight := b.inFlightTotal.Load()
	var waitCh chan struct{}
	if inFlight > 0 {
		if b.drainWaitCh == nil {
			b.drainWaitCh = make(chan struct{})
		}
		waitCh = b.drainWaitCh
	}
	b.workMu.Unlock()

	b.healthMu.Lock()
	b.lastTransitionReason = reason
	b.healthMu.Unlock()

	if prev != BackendDraining {
		b.proxy.emitDrainEvent(DrainEvent{
			Pool:      b.poolName,
			BackendID: b.id,
			Phase:     "started",
			InFlight:  inFlight,
			Reason:    reason,
			Timestamp: time.Now().UTC(),
		})
	}

	b.drainOnce.Do(func() {
		go func() {
			start := time.Now()
			timedOut := false
			if waitCh != nil {
				if drainTimeout <= 0 {
					drainTimeout = 10 * time.Second
				}
				timer := time.NewTimer(drainTimeout)
				select {
				case <-waitCh:
					timer.Stop()
				case <-timer.C:
					timedOut = true
					b.forceTerminateActiveWork(ErrProxyDraining)
				}
			}

			if markRemovedWhenDone {
				b.workMu.Lock()
				b.state.Store(stateRemoved)
				b.workMu.Unlock()
			}
			b.closeOwnedTransportIdleConnections()

			phase := "completed"
			if timedOut {
				phase = "timeout_forced"
			}
			b.proxy.emitDrainEvent(DrainEvent{
				Pool:      b.poolName,
				BackendID: b.id,
				Phase:     phase,
				InFlight:  b.inFlightTotal.Load(),
				Reason:    reason,
				Duration:  time.Since(start),
				Timestamp: time.Now().UTC(),
			})
		}()
	})
}

func (b *backend) forceTerminateActiveWork(cause error) {
	b.workMu.Lock()
	ops := make([]*trackedOperation, 0, len(b.activeWork))
	for _, op := range b.activeWork {
		ops = append(ops, op)
	}
	b.workMu.Unlock()

	for _, op := range ops {
		op.forceTerminate(cause)
	}
}

// ============================================================================
// Backend Pool & Load Balancing Algorithms
// ============================================================================

type backendPool struct {
	proxy    *Proxy
	cfg      PoolConfig
	name     string
	balancer BalancerKind
	selector Selector
	timeouts TimeoutPolicy

	mu       sync.RWMutex
	backends []*backend
	byID     map[string]*backend

	// Round-robin & least-in-flight tie-breaking atomic counter
	rrCounter atomic.Uint64

	// Smooth Weighted Round-Robin (SWRR) state protected by swrrMu
	swrrMu      sync.Mutex
	swrrCurrent map[string]int64

	// Google Maglev O(1) consistent-hash lookup snapshot & rebuild mutex
	maglevSnap    atomic.Pointer[maglevPoolSnapshot]
	maglevBuildMu sync.Mutex

	// Optional Envoy-style statistical passive outlier detector
	outlierDetector *OutlierDetector

	// Passive health config
	passiveEnabled   bool
	passiveThreshold int
	passiveCooldown  time.Duration
	passiveStatusMap map[int]struct{}

	// Retry policy & token-bucket retry budget
	retryMaxAttempts     int
	retryBackoff         time.Duration
	retryMaxBackoff      time.Duration
	retryMethods         map[string]struct{}
	retryStatusCodes     map[int]struct{}
	retryAllowIdempKey   bool
	retryMaxReplayBytes  int64
	retryBudgetMu        sync.Mutex
	retryTokens          float64
	retryRatePerSec      float64
	retryBurst           float64
	retryLastRefill      time.Time
	retryAttemptsTotal   atomic.Uint64
	retryExhaustedTotal  atomic.Uint64
}

func newBackendPool(
	p *Proxy,
	poolCfg PoolConfig,
	baseTimeouts TimeoutPolicy,
	dest *compiledDestinationPolicy,
	prevPool *backendPool,
) (*backendPool, error) {
	tPol := mergeTimeoutPolicies(baseTimeouts, poolCfg.Timeouts)
	bal := poolCfg.Balancer
	if bal == "" {
		bal = BalancerRoundRobin
	}

	passiveEnabled := true
	passiveThresh := 5
	passiveCooldown := 10 * time.Second
	passiveStatuses := make(map[int]struct{})
	if poolCfg.PassiveHealth != nil {
		passiveEnabled = !poolCfg.PassiveHealth.DisablePassiveHealth
		if poolCfg.PassiveHealth.FailureThreshold > 0 {
			passiveThresh = poolCfg.PassiveHealth.FailureThreshold
		}
		if poolCfg.PassiveHealth.Cooldown > 0 {
			passiveCooldown = poolCfg.PassiveHealth.Cooldown
		}
		for _, code := range poolCfg.PassiveHealth.TripStatusCodes {
			passiveStatuses[code] = struct{}{}
		}
	}

	maxAttempts := poolCfg.Retry.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	backoff := poolCfg.Retry.Backoff
	if backoff <= 0 {
		backoff = 25 * time.Millisecond
	}
	maxBackoff := poolCfg.Retry.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = 250 * time.Millisecond
	}
	retryMethods := make(map[string]struct{})
	if len(poolCfg.Retry.RetryableMethods) == 0 {
		for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace} {
			retryMethods[m] = struct{}{}
		}
	} else {
		for _, m := range poolCfg.Retry.RetryableMethods {
			retryMethods[strings.ToUpper(strings.TrimSpace(m))] = struct{}{}
		}
	}
	retryStatusCodes := make(map[int]struct{}, len(poolCfg.Retry.RetryOnStatusCodes))
	for _, code := range poolCfg.Retry.RetryOnStatusCodes {
		retryStatusCodes[code] = struct{}{}
	}
	ratePerSec := float64(poolCfg.Retry.BudgetMaxRetriesPerSec)
	if ratePerSec <= 0 {
		ratePerSec = 50
	}
	burst := float64(poolCfg.Retry.BudgetBurst)
	if burst <= 0 {
		burst = 25
	}

	bp := &backendPool{
		proxy:               p,
		cfg:                 poolCfg,
		name:                strings.TrimSpace(poolCfg.Name),
		balancer:            bal,
		selector:            poolCfg.Selector,
		timeouts:            tPol,
		byID:                make(map[string]*backend, len(poolCfg.Backends)),
		swrrCurrent:         make(map[string]int64, len(poolCfg.Backends)),
		passiveEnabled:      passiveEnabled,
		passiveThreshold:    passiveThresh,
		passiveCooldown:     passiveCooldown,
		passiveStatusMap:    passiveStatuses,
		retryMaxAttempts:    maxAttempts,
		retryBackoff:        backoff,
		retryMaxBackoff:     maxBackoff,
		retryMethods:        retryMethods,
		retryStatusCodes:    retryStatusCodes,
		retryAllowIdempKey:  poolCfg.Retry.AllowIdempotencyKeyRetries,
		retryMaxReplayBytes: poolCfg.Retry.MaxReplayBodyBytes,
		retryTokens:         burst,
		retryRatePerSec:     ratePerSec,
		retryBurst:          burst,
		retryLastRefill:     time.Now(),
	}

	var prevMap map[string]*backend
	if prevPool != nil {
		prevPool.mu.RLock()
		prevMap = make(map[string]*backend, len(prevPool.byID))
		for k, v := range prevPool.byID {
			prevMap[k] = v
		}
		prevPool.mu.RUnlock()
	}

	keptIDs := make(map[string]struct{}, len(poolCfg.Backends))
	for _, bCfg := range poolCfg.Backends {
		bID := strings.TrimSpace(bCfg.ID)
		if prevPool != nil {
			if existing, ok := prevMap[bID]; ok && existing.sameTransportSpec(prevPool.cfg, poolCfg, bCfg) && existing.state.Load() != stateRemoved {
				// Preserve existing backend (and its in-flight state, keep-alive pool, and probe history)
				w := bCfg.Weight
				if w <= 0 {
					w = 1
				}
				existing.weight.Store(int64(w))
				existing.maxInFlight.Store(int64(bCfg.MaxInFlight))
				existing.healthMu.Lock()
				existing.healthCheckPath = strings.TrimSpace(bCfg.HealthCheckPath)
				existing.metadata = cloneStringMap(bCfg.Metadata)
				existing.healthMu.Unlock()

				if bCfg.Draining && existing.state.Load() != stateDraining {
					existing.startDraining(tPol.DrainTimeout, false, "config_update_draining")
				} else if !bCfg.Draining && existing.state.Load() == stateDraining {
					existing.workMu.Lock()
					existing.state.Store(stateHealthy)
					existing.workMu.Unlock()
				}
				bp.backends = append(bp.backends, existing)
				bp.byID[bID] = existing
				keptIDs[bID] = struct{}{}
				continue
			}
		}

		gen := p.nextGeneration.Add(1)
		nb, err := newBackend(p, poolCfg, bCfg, gen, tPol, dest)
		if err != nil {
			return nil, err
		}
		bp.backends = append(bp.backends, nb)
		bp.byID[bID] = nb
	}

	// Any backend in prevPool that was removed or replaced by a new transport spec must be drained and retired cleanly!
	for prevID, prevB := range prevMap {
		if _, kept := keptIDs[prevID]; !kept {
			prevB.startDraining(tPol.DrainTimeout, true, "removed_by_config_update")
		}
	}

	if poolCfg.OutlierDetection != nil {
		ids := make([]string, len(bp.backends))
		for i, b := range bp.backends {
			ids[i] = b.id
		}
		bp.outlierDetector = NewOutlierDetector(*poolCfg.OutlierDetection, ids...)
	}

	if bal == BalanceMaglev {
		eligibleInit := make([]*backend, 0, len(bp.backends))
		for _, b := range bp.backends {
			if b.isEligible(false) {
				eligibleInit = append(eligibleInit, b)
			}
		}
		bp.ensureMaglevSnapshot(eligibleInit)
	}

	return bp, nil
}

func mergeTimeoutPolicies(base TimeoutPolicy, override *TimeoutPolicy) TimeoutPolicy {
	out := base
	if override == nil {
		return out
	}
	if override.DialTimeout != 0 {
		out.DialTimeout = override.DialTimeout
	}
	if override.KeepAlive != 0 {
		out.KeepAlive = override.KeepAlive
	}
	if override.TLSHandshakeTimeout != 0 {
		out.TLSHandshakeTimeout = override.TLSHandshakeTimeout
	}
	if override.ResponseHeaderTimeout != 0 {
		out.ResponseHeaderTimeout = override.ResponseHeaderTimeout
	}
	if override.ExpectContinueTimeout != 0 {
		out.ExpectContinueTimeout = override.ExpectContinueTimeout
	}
	if override.IdleConnTimeout != 0 {
		out.IdleConnTimeout = override.IdleConnTimeout
	}
	if override.RequestTimeout != 0 {
		out.RequestTimeout = override.RequestTimeout
	}
	if override.StreamTimeout != 0 {
		out.StreamTimeout = override.StreamTimeout
	}
	if override.StreamIdleTimeout != 0 {
		out.StreamIdleTimeout = override.StreamIdleTimeout
	}
	if override.DrainTimeout != 0 {
		out.DrainTimeout = override.DrainTimeout
	}
	return out
}

func (bp *backendPool) consumeRetryToken() bool {
	bp.retryBudgetMu.Lock()
	defer bp.retryBudgetMu.Unlock()

	now := time.Now()
	elapsed := now.Sub(bp.retryLastRefill).Seconds()
	if elapsed > 0 {
		bp.retryTokens = min(bp.retryBurst, bp.retryTokens+elapsed*bp.retryRatePerSec)
		bp.retryLastRefill = now
	}
	if bp.retryTokens >= 1.0 {
		bp.retryTokens -= 1.0
		bp.retryAttemptsTotal.Add(1)
		return true
	}
	bp.retryExhaustedTotal.Add(1)
	return false
}

// selectAndAdmit atomically selects and reserves capacity on an eligible backend in the pool.
// excludedIDs optionally excludes backends already attempted during a retry loop.
func (bp *backendPool) selectAndAdmit(
	ctx context.Context,
	r *http.Request,
	routeID string,
	clientIP string,
	cancel context.CancelCauseFunc,
	excludedIDs map[string]struct{},
) (*admissionLease, error) {
	bp.mu.RLock()
	all := append([]*backend(nil), bp.backends...)
	bp.mu.RUnlock()

	now := time.Now().UTC()
	activeProbing := bp.cfg.HealthCheck != nil && bp.cfg.HealthCheck.Enabled

	// Check if any passively-unhealthy backends have completed their cooldown when active probing is disabled
	if bp.passiveEnabled && !activeProbing {
		for _, b := range all {
			b.maybeRecoverFromPassiveCooldown(now, bp.passiveCooldown)
		}
	}

	lease, err := bp.attemptSelectionPass(ctx, r, routeID, clientIP, cancel, all, excludedIDs, false)
	if err != nil {
		return nil, err
	}
	if lease != nil {
		return lease, nil
	}

	// If no excluded backend succeeded and excludedIDs was non-empty, try healthy backends including excludedIDs
	if len(excludedIDs) > 0 {
		lease, err = bp.attemptSelectionPass(ctx, r, routeID, clientIP, cancel, all, nil, false)
		if err != nil {
			return nil, err
		}
		if lease != nil {
			return lease, nil
		}
	}

	// FailOpen fallback: ONLY if explicitly configured on PoolConfig, try unhealthy (but non-draining, non-removed, under-limit) backends.
	if bp.cfg.FailOpen {
		lease, err = bp.attemptSelectionPass(ctx, r, routeID, clientIP, cancel, all, excludedIDs, true)
		if err != nil {
			return nil, err
		}
		if lease != nil {
			return lease, nil
		}
	}

	return nil, &Error{
		Code:    CodeNoEligibleBackend,
		RouteID: routeID,
		Pool:    bp.name,
		Message: fmt.Sprintf("no eligible backend available in pool %q", bp.name),
		Cause:   ErrNoEligibleBackend,
	}
}

func (bp *backendPool) attemptSelectionPass(
	ctx context.Context,
	r *http.Request,
	routeID string,
	clientIP string,
	cancel context.CancelCauseFunc,
	all []*backend,
	excludedIDs map[string]struct{},
	allowUnhealthy bool,
) (*admissionLease, error) {
	eligible := make([]*backend, 0, len(all))
	for _, b := range all {
		if _, skip := excludedIDs[b.id]; skip {
			continue
		}
		if !allowUnhealthy && bp.outlierDetector != nil && bp.outlierDetector.IsEjected(b.id) {
			continue
		}
		if b.isEligible(allowUnhealthy) {
			eligible = append(eligible, b)
		}
	}
	if len(eligible) == 0 {
		return nil, nil
	}

	switch bp.balancer {
	case BalanceMaglev:
		return bp.selectMaglevAndAdmit(r, clientIP, cancel, eligible, allowUnhealthy), nil

	case BalancerRoundRobin:
		n := uint64(len(eligible))
		startIdx := (bp.rrCounter.Add(1) - 1) % n
		for i := uint64(0); i < n; i++ {
			cand := eligible[(startIdx+i)%n]
			if lease, ok := cand.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
				return lease, nil
			}
		}
		return nil, nil

	case BalancerWeighted:
		ordered := bp.orderBySmoothWeighted(eligible)
		for _, cand := range ordered {
			if lease, ok := cand.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
				return lease, nil
			}
		}
		return nil, nil

	case BalancerLeastInFlight:
		n := len(eligible)
		offset := int((bp.rrCounter.Add(1) - 1) % uint64(n))
		type ranked struct {
			b        *backend
			inFlight int64
			weight   int64
			tieOrder int
		}
		items := make([]ranked, n)
		for i, b := range eligible {
			items[i] = ranked{
				b:        b,
				inFlight: b.inFlightTotal.Load(),
				weight:   b.weight.Load(),
				tieOrder: (i - offset + n) % n,
			}
		}
		slices.SortFunc(items, func(a, b ranked) int {
			// Fewest in-flight wins
			if c := cmp.Compare(a.inFlight, b.inFlight); c != 0 {
				return c
			}
			// Higher weight breaks tie
			if c := cmp.Compare(b.weight, a.weight); c != 0 {
				return c
			}
			// Deterministic rotating tie-breaker
			return cmp.Compare(a.tieOrder, b.tieOrder)
		})
		for _, it := range items {
			if lease, ok := it.b.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
				return lease, nil
			}
		}
		return nil, nil

	case BalancerConsistentHash:
		key := bp.extractAffinityKey(r, clientIP)
		h := fnv1a64(key)
		n := uint64(len(eligible))
		startIdx := h % n
		for i := uint64(0); i < n; i++ {
			cand := eligible[(startIdx+i)%n]
			if lease, ok := cand.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
				return lease, nil
			}
		}
		return nil, nil

	case BalancerCustom:
		if bp.selector == nil {
			return nil, nil
		}
		candidates := make([]BackendCandidate, len(eligible))
		byID := make(map[string]*backend, len(eligible))
		for i, b := range eligible {
			b.healthMu.Lock()
			meta := cloneStringMap(b.metadata)
			b.healthMu.Unlock()
			candidates[i] = BackendCandidate{
				ID:          b.id,
				Target:      b.targetURL.String(),
				Weight:      int(b.weight.Load()),
				InFlight:    b.inFlightTotal.Load(),
				MaxInFlight: int(b.maxInFlight.Load()),
				Metadata:    meta,
			}
			byID[b.id] = b
		}
		selReq := &SelectionRequest{
			RouteID:  routeID,
			PoolName: bp.name,
			Method:   r.Method,
			Host:     r.Host,
			Path:     r.URL.Path,
			Query:    r.URL.RawQuery,
			Header:   r.Header,
			ClientIP: clientIP,
		}
		chosenID, err := bp.selector.Select(ctx, selReq, candidates)
		if err != nil {
			return nil, &Error{
				Code:    CodePolicyRejected,
				RouteID: routeID,
				Pool:    bp.name,
				Message: fmt.Sprintf("selector rejected request: %v", err),
				Cause:   fmt.Errorf("%w: %w", ErrPolicyRejected, err),
			}
		}
		chosen, ok := byID[strings.TrimSpace(chosenID)]
		if !ok {
			return nil, &Error{
				Code:    CodePolicyRejected,
				RouteID: routeID,
				Pool:    bp.name,
				Backend: chosenID,
				Message: fmt.Sprintf("selector returned unknown or ineligible backend %q", chosenID),
				Cause:   ErrPolicyRejected,
			}
		}
		if lease, ok := chosen.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
			return lease, nil
		}
		// If chosen backend became saturated/ineligible in the microsecond between candidate snapshot and tryAdmit,
		// try remaining eligible candidates in deterministic order.
		for _, b := range eligible {
			if b.id == chosen.id {
				continue
			}
			if lease, ok := b.tryAdmit(allowUnhealthy, cancel, allowUnhealthy); ok {
				return lease, nil
			}
		}
		return nil, nil

	default:
		return nil, nil
	}
}

// orderBySmoothWeighted implements Nginx Smooth Weighted Round-Robin (SWRR) for the current eligible set.
func (bp *backendPool) orderBySmoothWeighted(eligible []*backend) []*backend {
	bp.swrrMu.Lock()
	defer bp.swrrMu.Unlock()

	var totalWeight int64
	var best *backend
	var bestIdx int

	for i, b := range eligible {
		w := b.weight.Load()
		if w <= 0 {
			w = 1
		}
		totalWeight += w
		cur := bp.swrrCurrent[b.id] + w
		bp.swrrCurrent[b.id] = cur
		if best == nil || cur > bp.swrrCurrent[best.id] {
			best = b
			bestIdx = i
		}
	}
	if best != nil {
		bp.swrrCurrent[best.id] -= totalWeight
	}

	out := make([]*backend, 0, len(eligible))
	if best != nil {
		out = append(out, best)
	}
	for i, b := range eligible {
		if i != bestIdx {
			out = append(out, b)
		}
	}
	return out
}

func (bp *backendPool) extractAffinityKey(r *http.Request, clientIP string) string {
	if bp.cfg.AffinityCookie != "" {
		if c, err := r.Cookie(bp.cfg.AffinityCookie); err == nil && c.Value != "" {
			return c.Value
		}
	}
	if bp.cfg.AffinityHeader != "" {
		if v := strings.TrimSpace(r.Header.Get(bp.cfg.AffinityHeader)); v != "" {
			return v
		}
	}
	if bp.cfg.AffinityQueryParam != "" {
		if v := strings.TrimSpace(r.URL.Query().Get(bp.cfg.AffinityQueryParam)); v != "" {
			return v
		}
	}
	if clientIP != "" {
		return clientIP
	}
	return r.RemoteAddr
}

func fnv1a64(s string) uint64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, s)
	return h.Sum64()
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
