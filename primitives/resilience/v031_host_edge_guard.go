package resilience

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HostResiliencePolicy configures per-host bulkhead concurrency isolation, rolling circuit breaking,
// and passive upstream outlier ejection.
type HostResiliencePolicy struct {
	Host                  string `json:"host"`
	Enabled               bool   `json:"enabled"`
	MaxInFlight           int    `json:"max_in_flight"`
	MaxWaiters            int    `json:"max_waiters"`
	MaxQueueWaitMS        int    `json:"max_queue_wait_ms"`
	ConsecutiveFailures   int    `json:"consecutive_failures"`
	OpenCooldownMS        int    `json:"open_cooldown_ms"`
	HalfOpenMaxProbes     int    `json:"half_open_max_probes"`
	OutlierConsecutive5xx int    `json:"outlier_consecutive_5xx"`
	OutlierEjectMS        int    `json:"outlier_eject_ms"`
	RetryAfterSeconds     int    `json:"retry_after_seconds"`
}

// HostResilienceMetrics reports live circuit state, bulkhead saturation, shedding counters, and ejected outliers.
type HostResilienceMetrics struct {
	Host                   string   `json:"host"`
	Enabled                bool     `json:"enabled"`
	BreakerState           string   `json:"breaker_state"`
	MaxInFlight            int      `json:"max_in_flight"`
	CurrentInFlight        int      `json:"current_in_flight"`
	TotalAdmitted          int64    `json:"total_admitted"`
	BulkheadRejected       int64    `json:"bulkhead_rejected"`
	CircuitRejected        int64    `json:"circuit_rejected"`
	Upstream5xxCount       int64    `json:"upstream_5xx_count"`
	BreakerTrips           int64    `json:"breaker_trips"`
	OutlierEjections       int64    `json:"outlier_ejections"`
	ActiveEjectedUpstreams []string `json:"active_ejected_upstreams,omitempty"`
}

type upstreamOutlierState struct {
	consecutive5xx int
	ejectedUntil   time.Time
}

type hostResilienceSlot struct {
	policy   HostResiliencePolicy
	bulkhead *Bulkhead
	breaker  *CircuitBreaker

	admitted         atomic.Int64
	bulkheadRejected atomic.Int64
	circuitRejected  atomic.Int64
	upstream5xx      atomic.Int64
	breakerTrips     atomic.Int64
	outlierEjections atomic.Int64

	outlierMu sync.Mutex
	outliers  map[string]*upstreamOutlierState
}

// HostResilienceRegistry coordinates per-host circuit breakers, concurrency bulkheads, and passive outlier ejection.
type HostResilienceRegistry struct {
	mu    sync.RWMutex
	hosts map[string]*hostResilienceSlot
}

// NewHostResilienceRegistry creates an empty multi-host resilience guard registry.
func NewHostResilienceRegistry() *HostResilienceRegistry {
	return &HostResilienceRegistry{
		hosts: make(map[string]*hostResilienceSlot),
	}
}

func normalizeResilienceHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if hostOnly, _, err := net.SplitHostPort(h); err == nil && hostOnly != "" {
		h = hostOnly
	}
	return strings.TrimSuffix(h, ".")
}

var errUpstream5xx = errors.New("resilience: upstream returned HTTP 5xx")

// SetPolicy configures or updates the resilience guard for a host.
func (r *HostResilienceRegistry) SetPolicy(p HostResiliencePolicy) error {
	if r == nil {
		return nil
	}
	host := normalizeResilienceHost(p.Host)
	if host == "" {
		return ErrInvalidConfig
	}
	p.Host = host
	if p.MaxInFlight <= 0 {
		p.MaxInFlight = 64
	}
	if p.MaxWaiters < 0 {
		p.MaxWaiters = 0
	}
	if p.MaxQueueWaitMS < 0 {
		p.MaxQueueWaitMS = 0
	}
	if p.ConsecutiveFailures <= 0 {
		p.ConsecutiveFailures = 5
	}
	if p.OpenCooldownMS <= 0 {
		p.OpenCooldownMS = 10000
	}
	if p.HalfOpenMaxProbes <= 0 {
		p.HalfOpenMaxProbes = 2
	}
	if p.OutlierConsecutive5xx <= 0 {
		p.OutlierConsecutive5xx = 3
	}
	if p.OutlierEjectMS <= 0 {
		p.OutlierEjectMS = 15000
	}
	if p.RetryAfterSeconds <= 0 {
		p.RetryAfterSeconds = 5
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	slot := r.hosts[host]
	if slot == nil {
		slot = &hostResilienceSlot{
			outliers: make(map[string]*upstreamOutlierState),
		}
		r.hosts[host] = slot
	}

	bhCfg := DefaultBulkheadConfig("edge-bh-" + host)
	bhCfg.MaxConcurrent = p.MaxInFlight
	bhCfg.MaxWaiters = p.MaxWaiters
	if p.MaxQueueWaitMS > 0 {
		bhCfg.MaxWaitDuration = time.Duration(p.MaxQueueWaitMS) * time.Millisecond
	}
	bh, err := NewBulkhead(bhCfg)
	if err != nil {
		return err
	}

	cbCfg := DefaultCircuitBreakerConfig("edge-cb-" + host)
	cbCfg.ConsecutiveFailureThreshold = p.ConsecutiveFailures
	cbCfg.FailureRateThreshold = 0 // deterministic consecutive threshold + outlier tracking
	cbCfg.OpenTimeout = time.Duration(p.OpenCooldownMS) * time.Millisecond
	cbCfg.HalfOpenMaxProbes = p.HalfOpenMaxProbes
	cbCfg.HalfOpenSuccessThreshold = max(1, min(2, p.HalfOpenMaxProbes))
	cbCfg.Hooks.OnBreakerStateChange = func(ev BreakerTransitionEvent) {
		if ev.To == BreakerOpen {
			slot.breakerTrips.Add(1)
		}
	}
	cb, err := NewCircuitBreaker(cbCfg)
	if err != nil {
		return err
	}

	slot.policy = p
	slot.bulkhead = bh
	slot.breaker = cb
	return nil
}

// ClearPolicy removes resilience protection for host.
func (r *HostResilienceRegistry) ClearPolicy(host string) {
	if r == nil {
		return
	}
	h := normalizeResilienceHost(host)
	r.mu.Lock()
	delete(r.hosts, h)
	r.mu.Unlock()
}

// RecordUpstreamOutcome tracks per-upstream consecutive 5xx responses and ejects unhealthy outlier endpoints.
func (r *HostResilienceRegistry) RecordUpstreamOutcome(host, upstreamAddr string, statusCode int, callErr error, now time.Time) {
	if r == nil {
		return
	}
	h := normalizeResilienceHost(host)
	addr := strings.TrimSpace(upstreamAddr)
	if h == "" || addr == "" {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	r.mu.RLock()
	slot := r.hosts[h]
	if slot == nil || !slot.policy.Enabled {
		r.mu.RUnlock()
		return
	}
	pol := slot.policy
	r.mu.RUnlock()

	failed := callErr != nil || statusCode >= 500
	slot.outlierMu.Lock()
	st := slot.outliers[addr]
	if st == nil {
		st = &upstreamOutlierState{}
		slot.outliers[addr] = st
	}
	if failed {
		st.consecutive5xx++
		if st.consecutive5xx >= pol.OutlierConsecutive5xx && now.After(st.ejectedUntil) {
			st.ejectedUntil = now.Add(time.Duration(pol.OutlierEjectMS) * time.Millisecond)
			st.consecutive5xx = 0
			slot.outlierEjections.Add(1)
		}
	} else {
		st.consecutive5xx = 0
	}
	slot.outlierMu.Unlock()
}

// IsUpstreamEjected reports whether upstreamAddr is currently ejected by passive outlier detection.
func (r *HostResilienceRegistry) IsUpstreamEjected(host, upstreamAddr string, now time.Time) bool {
	if r == nil {
		return false
	}
	h := normalizeResilienceHost(host)
	addr := strings.TrimSpace(upstreamAddr)
	if h == "" || addr == "" {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	r.mu.RLock()
	slot := r.hosts[h]
	r.mu.RUnlock()
	if slot == nil {
		return false
	}
	slot.outlierMu.Lock()
	defer slot.outlierMu.Unlock()
	st := slot.outliers[addr]
	return st != nil && now.Before(st.ejectedUntil)
}

// HostMetrics returns live resilience metrics for host.
func (r *HostResilienceRegistry) HostMetrics(host string) HostResilienceMetrics {
	h := normalizeResilienceHost(host)
	if r == nil || h == "" {
		return HostResilienceMetrics{Host: h, BreakerState: string(BreakerClosed)}
	}
	r.mu.RLock()
	slot := r.hosts[h]
	if slot == nil {
		r.mu.RUnlock()
		return HostResilienceMetrics{Host: h, BreakerState: string(BreakerClosed)}
	}
	pol := slot.policy
	bh := slot.bulkhead
	cb := slot.breaker
	r.mu.RUnlock()

	state := string(BreakerClosed)
	if cb != nil {
		state = string(cb.State())
	}
	inFlight := 0
	if bh != nil {
		inFlight = bh.Snapshot().InFlight
	}

	now := time.Now().UTC()
	var ejected []string
	slot.outlierMu.Lock()
	for addr, st := range slot.outliers {
		if now.Before(st.ejectedUntil) {
			ejected = append(ejected, addr)
		}
	}
	slot.outlierMu.Unlock()
	sort.Strings(ejected)

	return HostResilienceMetrics{
		Host:                   h,
		Enabled:                pol.Enabled,
		BreakerState:           state,
		MaxInFlight:            pol.MaxInFlight,
		CurrentInFlight:        inFlight,
		TotalAdmitted:          slot.admitted.Load(),
		BulkheadRejected:       slot.bulkheadRejected.Load(),
		CircuitRejected:        slot.circuitRejected.Load(),
		Upstream5xxCount:       slot.upstream5xx.Load(),
		BreakerTrips:           slot.breakerTrips.Load(),
		OutlierEjections:       slot.outlierEjections.Load(),
		ActiveEjectedUpstreams: ejected,
	}
}

type statusObserverWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusObserverWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusObserverWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Middleware wraps an http.Handler with per-host circuit-breaker fast-fail and bulkhead load shedding.
func (r *HostResilienceRegistry) Middleware(next http.Handler) http.Handler {
	if r == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := normalizeResilienceHost(req.Host)
		r.mu.RLock()
		slot := r.hosts[host]
		var pol HostResiliencePolicy
		var bh *Bulkhead
		var cb *CircuitBreaker
		if slot != nil {
			pol = slot.policy
			bh = slot.bulkhead
			cb = slot.breaker
		}
		r.mu.RUnlock()

		if slot == nil || !pol.Enabled || bh == nil || cb == nil {
			next.ServeHTTP(w, req)
			return
		}

		cbLease, cbErr := cb.Acquire(req.Context())
		if cbErr != nil {
			slot.circuitRejected.Add(1)
			w.Header().Set("X-RawGo-Resilience-State", string(cb.State()))
			w.Header().Set("X-RawGo-Resilience-Shed", "circuit_open")
			w.Header().Set("Retry-After", strconv.Itoa(pol.RetryAfterSeconds))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":               "upstream circuit breaker open",
				"breaker_state":       string(cb.State()),
				"retry_after_seconds": pol.RetryAfterSeconds,
			})
			return
		}

		permit, bhErr := bh.Acquire(req.Context())
		if bhErr != nil {
			// Local admission shed does not count as downstream failure against the circuit breaker.
			cbLease.Release(nil)
			slot.bulkheadRejected.Add(1)
			w.Header().Set("X-RawGo-Resilience-State", string(cb.State()))
			w.Header().Set("X-RawGo-Resilience-Shed", "bulkhead_full")
			w.Header().Set("Retry-After", strconv.Itoa(pol.RetryAfterSeconds))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":               "bulkhead concurrency limit reached",
				"max_in_flight":       pol.MaxInFlight,
				"retry_after_seconds": pol.RetryAfterSeconds,
			})
			return
		}

		slot.admitted.Add(1)
		w.Header().Set("X-RawGo-Resilience-State", string(cb.State()))

		obs := &statusObserverWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			permit.Release()
			if obs.status >= 500 {
				slot.upstream5xx.Add(1)
				cbLease.Release(errUpstream5xx)
			} else {
				cbLease.Release(nil)
			}
		}()

		next.ServeHTTP(obs, req)
	})
}
