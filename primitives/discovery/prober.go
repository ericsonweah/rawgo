package discovery

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProbeConfig configures active health/readiness probing for a Registry.
type ProbeConfig struct {
	// Interval between probe cycles (default 5s).
	Interval time.Duration
	// Timeout per individual probe attempt (default 2s).
	Timeout time.Duration
	// MaxConcurrency bounds concurrent in-flight probes (default 16).
	MaxConcurrency int
	// FailureThreshold is the number of consecutive failed probes required before
	// transitioning a Ready/Healthy instance to Unready/Unhealthy (anti-flapping, default 3).
	FailureThreshold int
	// SuccessThreshold is the number of consecutive successful probes required before
	// transitioning an Unready/Unhealthy instance to Ready/Healthy (anti-flapping, default 2).
	SuccessThreshold int
	// DefaultHTTPPath is the default path probed on HTTP/HTTPS endpoints when an instance
	// does not specify Instance.Probe.HTTPPath (e.g. "/readyz"). If empty and Instance.Probe == nil,
	// only instances with an explicit Instance.Probe are actively probed.
	DefaultHTTPPath string
	// DestinationPolicy enforces SSRF, DNS-rebinding, and port restrictions on probe targets.
	DestinationPolicy DestinationPolicy
}

// DefaultProbeConfig returns safe defaults for active probing.
func DefaultProbeConfig() ProbeConfig {
	return ProbeConfig{
		Interval:          5 * time.Second,
		Timeout:           2 * time.Second,
		MaxConcurrency:    16,
		FailureThreshold:  3,
		SuccessThreshold:  2,
		DefaultHTTPPath:   "",
		DestinationPolicy: DefaultDestinationPolicy(),
	}
}

type probeHistoryState struct {
	consecutiveSuccesses int
	consecutiveFailures  int
}

// Prober performs bounded, SSRF-guarded active health/readiness checks against registered instances.
// Constructing a Prober never starts background goroutines until Start(ctx) is called.
type Prober struct {
	reg        *Registry
	cfg        ProbeConfig
	httpClient *http.Client
	dialFn     func(ctx context.Context, network, addr string) (net.Conn, error)

	mu      sync.Mutex
	states  map[string]*probeHistoryState // "namespace/service/instanceID" -> consecutive counts
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started bool
	closed  bool
}

// NewProber creates a Prober bound to reg with cfg.
func NewProber(reg *Registry, cfg ProbeConfig) *Prober {
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Second
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Second
	}
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = 16
	}
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 3
	}
	if cfg.SuccessThreshold <= 0 {
		cfg.SuccessThreshold = 2
	}
	return &Prober{
		reg:        reg,
		cfg:        cfg,
		httpClient: cfg.DestinationPolicy.NewSafeProbeHTTPClient(cfg.Timeout),
		dialFn:     cfg.DestinationPolicy.SafeDialContext(cfg.Timeout),
		states:     make(map[string]*probeHistoryState),
	}
}

// Start begins periodic background probing until ctx is canceled or Shutdown is called.
func (p *Prober) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return newError(CodeClosed, "prober is closed", ErrClosed)
	}
	if p.started {
		p.mu.Unlock()
		return nil
	}
	pCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.started = true
	p.wg.Add(1)
	p.mu.Unlock()

	go func() {
		defer p.wg.Done()
		ticker := time.NewTicker(p.cfg.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-pCtx.Done():
				return
			case <-ticker.C:
				p.ProbeOnce(pCtx)
			}
		}
	}()
	return nil
}

// ProbeOnce executes one bounded probe cycle across all active, non-expired instances
// configured for probing. It is safe to call directly in deterministic tests.
func (p *Prober) ProbeOnce(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	if p.reg == nil || ctx.Err() != nil {
		return
	}

	p.reg.mu.RLock()
	if p.reg.closed {
		p.reg.mu.RUnlock()
		return
	}
	var targets []Instance
	for _, svcs := range p.reg.catalog {
		for _, insts := range svcs {
			for _, rec := range insts {
				if rec.inst.Expired || rec.inst.Lifecycle != LifecycleActive {
					continue
				}
				if rec.inst.Probe != nil || p.cfg.DefaultHTTPPath != "" {
					targets = append(targets, rec.inst.Clone())
				}
			}
		}
	}
	p.reg.mu.RUnlock()

	if len(targets) == 0 {
		return
	}

	sem := make(chan struct{}, p.cfg.MaxConcurrency)
	var cycleWg sync.WaitGroup

	for _, inst := range targets {
		if ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break
		}
		cycleWg.Add(1)
		targetInst := inst
		go func() {
			defer cycleWg.Done()
			defer func() { <-sem }()
			p.probeInstance(ctx, targetInst)
		}()
	}
	cycleWg.Wait()
}

func (p *Prober) probeInstance(ctx context.Context, inst Instance) {
	probeCtx, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	defer cancel()

	var ep Endpoint
	var ok bool
	if inst.Probe != nil && inst.Probe.EndpointName != "" {
		ep, ok = inst.EndpointByName(inst.Probe.EndpointName)
	}
	if !ok {
		ep, ok = inst.PrimaryEndpoint()
	}
	if !ok {
		return
	}

	probeType := "http"
	httpPath := p.cfg.DefaultHTTPPath
	targetStatus := "readiness"
	if inst.Probe != nil {
		if strings.TrimSpace(inst.Probe.Type) != "" {
			probeType = strings.ToLower(strings.TrimSpace(inst.Probe.Type))
		} else if ep.Protocol == "tcp" || ep.Protocol == "tls" {
			probeType = "tcp"
		}
		if strings.TrimSpace(inst.Probe.HTTPPath) != "" {
			httpPath = strings.TrimSpace(inst.Probe.HTTPPath)
		}
		if strings.TrimSpace(inst.Probe.TargetStatus) != "" {
			targetStatus = strings.ToLower(strings.TrimSpace(inst.Probe.TargetStatus))
		}
	}
	if httpPath == "" {
		httpPath = "/readyz"
	}
	if !strings.HasPrefix(httpPath, "/") {
		httpPath = "/" + httpPath
	}

	p.reg.metrics.probesTotal.Add(1)
	var probeErr error

	switch probeType {
	case "tcp":
		addr := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
		conn, err := p.dialFn(probeCtx, "tcp", addr)
		if err != nil {
			probeErr = err
		} else {
			_ = conn.Close()
		}
	default:
		scheme := "http"
		if ep.Protocol == "https" || ep.Protocol == "wss" {
			scheme = "https"
		}
		u := scheme + "://" + net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port)) + httpPath
		req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, u, nil)
		if err != nil {
			probeErr = err
		} else {
			req.Header.Set("User-Agent", "RawGo-Discovery-Prober/1.0")
			resp, err := p.httpClient.Do(req)
			if err != nil {
				probeErr = err
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					probeErr = newError(CodeAuthorityUnavailable, "probe non-2xx HTTP status", nil)
				}
			}
		}
	}

	if probeErr != nil {
		p.reg.metrics.probeFailuresTotal.Add(1)
		if isProbeBlockedErr(probeErr) {
			p.reg.metrics.probeBlockedSSRFTotal.Add(1)
		}
	}

	key := inst.Namespace + "/" + inst.Service + "/" + inst.InstanceID
	p.mu.Lock()
	st := p.states[key]
	if st == nil {
		st = &probeHistoryState{}
		p.states[key] = st
	}
	var shouldMarkHealthy, shouldMarkUnhealthy bool
	if probeErr == nil {
		st.consecutiveFailures = 0
		st.consecutiveSuccesses++
		if st.consecutiveSuccesses >= p.cfg.SuccessThreshold {
			shouldMarkHealthy = true
		}
	} else {
		st.consecutiveSuccesses = 0
		st.consecutiveFailures++
		if st.consecutiveFailures >= p.cfg.FailureThreshold {
			shouldMarkUnhealthy = true
		}
	}
	p.mu.Unlock()

	if shouldMarkHealthy {
		if targetStatus == "liveness" {
			if inst.Liveness != LivenessHealthy {
				lv := LivenessHealthy
				_, _ = p.reg.Update(ctx, UpdateRequest{
					Namespace:  inst.Namespace,
					Service:    inst.Service,
					InstanceID: inst.InstanceID,
					LeaseID:    inst.LeaseID,
					Generation: inst.Generation,
					Liveness:   &lv,
				})
			}
		} else {
			if inst.Readiness != ReadinessReady {
				rd := ReadinessReady
				_, _ = p.reg.Update(ctx, UpdateRequest{
					Namespace:  inst.Namespace,
					Service:    inst.Service,
					InstanceID: inst.InstanceID,
					LeaseID:    inst.LeaseID,
					Generation: inst.Generation,
					Readiness:  &rd,
				})
			}
		}
	} else if shouldMarkUnhealthy {
		if targetStatus == "liveness" {
			if inst.Liveness != LivenessUnhealthy {
				lv := LivenessUnhealthy
				_, _ = p.reg.Update(ctx, UpdateRequest{
					Namespace:  inst.Namespace,
					Service:    inst.Service,
					InstanceID: inst.InstanceID,
					LeaseID:    inst.LeaseID,
					Generation: inst.Generation,
					Liveness:   &lv,
				})
			}
		} else {
			if inst.Readiness != ReadinessUnready {
				rd := ReadinessUnready
				_, _ = p.reg.Update(ctx, UpdateRequest{
					Namespace:  inst.Namespace,
					Service:    inst.Service,
					InstanceID: inst.InstanceID,
					LeaseID:    inst.LeaseID,
					Generation: inst.Generation,
					Readiness:  &rd,
				})
			}
		}
	}
}

func isProbeBlockedErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), string(CodeProbeBlocked)) || strings.Contains(err.Error(), "probe destination blocked")
}

// Shutdown stops background probing and waits for all in-flight probes to finish or ctx to expire.
func (p *Prober) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	cancel := p.cancel
	p.cancel = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
