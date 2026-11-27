package proxy

import (
	"encoding/json"
	"net/http"
	"time"
)

// Hooks defines structured, dependency-free observability callbacks invoked by a Proxy.
// Callbacks are executed synchronously with panic recovery and must not block indefinitely.
type Hooks struct {
	OnRequestComplete func(ev RequestEvent)
	OnRetry           func(ev RetryEvent)
	OnHealthChange    func(ev HealthTransitionEvent)
	OnDrainChange     func(ev DrainEvent)
	OnConfigReload    func(ev ConfigReloadEvent)
	OnShutdown        func(ev ShutdownEvent)
}

func (h Hooks) isZero() bool {
	return h.OnRequestComplete == nil &&
		h.OnRetry == nil &&
		h.OnHealthChange == nil &&
		h.OnDrainChange == nil &&
		h.OnConfigReload == nil &&
		h.OnShutdown == nil
}

// RequestEvent records the outcome and telemetry of a completed proxied HTTP request, stream, or upgrade.
type RequestEvent struct {
	RouteID          string        `json:"route_id"`
	Pool             string        `json:"pool"`
	BackendID        string        `json:"backend_id,omitempty"`
	Method           string        `json:"method"`
	Host             string        `json:"host"`
	Path             string        `json:"path"`
	RedactedQuery    string        `json:"redacted_query,omitempty"`
	ClientIP         string        `json:"client_ip,omitempty"`
	StatusCode       int           `json:"status_code"`
	Outcome          Outcome       `json:"outcome"`
	Attempts         int           `json:"attempts"`
	FailOpenUsed     bool          `json:"fail_open_used,omitempty"`
	IsStream         bool          `json:"is_stream,omitempty"`
	IsUpgrade        bool          `json:"is_upgrade,omitempty"`
	UncertainOutcome bool          `json:"uncertain_outcome,omitempty"`
	BytesIn          int64         `json:"bytes_in"`
	BytesOut         int64         `json:"bytes_out"`
	Duration         time.Duration `json:"duration"`
	Error            string        `json:"error,omitempty"`
	Timestamp        time.Time     `json:"timestamp"`
}

// RetryEvent records an individual proxy retry decision.
type RetryEvent struct {
	RouteID         string        `json:"route_id"`
	Pool            string        `json:"pool"`
	Attempt         int           `json:"attempt"`
	MaxAttempts     int           `json:"max_attempts"`
	FailedBackendID string        `json:"failed_backend_id"`
	Reason          string        `json:"reason"`
	Backoff         time.Duration `json:"backoff"`
	Timestamp       time.Time     `json:"timestamp"`
}

// HealthTransitionEvent records a backend transitioning between Healthy, Unhealthy, Draining, or Removed states.
type HealthTransitionEvent struct {
	Pool       string       `json:"pool"`
	BackendID  string       `json:"backend_id"`
	Previous   BackendState `json:"previous"`
	Current    BackendState `json:"current"`
	Source     string       `json:"source"`
	Reason     string       `json:"reason"`
	Generation uint64       `json:"generation"`
	Timestamp  time.Time    `json:"timestamp"`
}

// DrainEvent records the start, completion, or deadline-forced termination of backend draining.
type DrainEvent struct {
	Pool      string        `json:"pool"`
	BackendID string        `json:"backend_id"`
	Phase     string        `json:"phase"`
	InFlight  int64         `json:"in_flight"`
	Reason    string        `json:"reason"`
	Duration  time.Duration `json:"duration,omitempty"`
	Timestamp time.Time     `json:"timestamp"`
}

// ConfigReloadEvent records an atomic configuration or backend pool update attempt.
type ConfigReloadEvent struct {
	Revision  uint64    `json:"revision"`
	Applied   bool      `json:"applied"`
	Pools     int       `json:"pools"`
	Routes    int       `json:"routes"`
	Error     string    `json:"error,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// ShutdownEvent records completion of Proxy.Shutdown.
type ShutdownEvent struct {
	ForcedTerminations int           `json:"forced_terminations"`
	Duration           time.Duration `json:"duration"`
	Error              string        `json:"error,omitempty"`
	Timestamp          time.Time     `json:"timestamp"`
}

// ProxySnapshot is an immutable point-in-time diagnostic view of the proxy, its routes, pools, and backends.
type ProxySnapshot struct {
	Version                   string             `json:"version"`
	Alive                     bool               `json:"alive"`
	Ready                     bool               `json:"ready"`
	State                     ProxyState         `json:"state"`
	ConfigRevision            uint64             `json:"config_revision"`
	ActiveRequests            int64              `json:"active_requests"`
	ActiveStreams             int64              `json:"active_streams"`
	ActiveUpgrades            int64              `json:"active_upgrades"`
	QueuedAdmissions          int64              `json:"queued_admissions"`
	RequestsTotal             uint64             `json:"requests_total"`
	AdmissionRejectedTotal    uint64             `json:"admission_rejected_total"`
	RetriesTotal              uint64             `json:"retries_total"`
	RetryBudgetExhaustedTotal uint64             `json:"retry_budget_exhausted_total"`
	BytesInTotal              uint64             `json:"bytes_in_total"`
	BytesOutTotal             uint64             `json:"bytes_out_total"`
	ProbesTotal               uint64             `json:"probes_total"`
	ProbeFailuresTotal        uint64             `json:"probe_failures_total"`
	StaleProbesIgnoredTotal   uint64             `json:"stale_probes_ignored_total"`
	HealthTransitionsTotal    uint64             `json:"health_transitions_total"`
	ConfigReloadsTotal        uint64             `json:"config_reloads_total"`
	ConfigReloadFailuresTotal uint64             `json:"config_reload_failures_total"`
	Outcomes                  map[Outcome]uint64 `json:"outcomes"`
	SecurityWarnings          []string           `json:"security_warnings,omitempty"`
	Routes                    []RouteSnapshot    `json:"routes"`
	Pools                     []PoolSnapshot     `json:"pools"`
	Timestamp                 time.Time          `json:"timestamp"`
}

// RouteSnapshot reports per-route traffic and error counters.
type RouteSnapshot struct {
	ID            string   `json:"id"`
	Priority      int      `json:"priority"`
	Hosts         []string `json:"hosts,omitempty"`
	PathExact     string   `json:"path_exact,omitempty"`
	PathPrefix    string   `json:"path_prefix,omitempty"`
	Methods       []string `json:"methods,omitempty"`
	Pool          string   `json:"pool"`
	MatchedTotal  uint64   `json:"matched_total"`
	ActiveTotal   int64    `json:"active_total"`
	ErrorsTotal   uint64   `json:"errors_total"`
	BytesInTotal  uint64   `json:"bytes_in_total"`
	BytesOutTotal uint64   `json:"bytes_out_total"`
}

// PoolSnapshot reports per-pool load-balancing, retry, and backend health state.
type PoolSnapshot struct {
	Name                      string            `json:"name"`
	Balancer                  BalancerKind      `json:"balancer"`
	FailOpen                  bool              `json:"fail_open"`
	TotalBackends             int               `json:"total_backends"`
	EligibleBackends          int               `json:"eligible_backends"`
	HealthyBackends           int               `json:"healthy_backends"`
	UnhealthyBackends         int               `json:"unhealthy_backends"`
	DrainingBackends          int               `json:"draining_backends"`
	RetryAttemptsTotal        uint64            `json:"retry_attempts_total"`
	RetryBudgetExhaustedTotal uint64            `json:"retry_budget_exhausted_total"`
	Backends                  []BackendSnapshot `json:"backends"`
}

// BackendSnapshot reports point-in-time state, health history, and traffic counters for a single backend.
type BackendSnapshot struct {
	ID                    string            `json:"id"`
	Target                string            `json:"target"`
	State                 BackendState      `json:"state"`
	Eligible              bool              `json:"eligible"`
	Weight                int               `json:"weight"`
	InFlight              int64             `json:"in_flight"`
	InFlightRequests      int64             `json:"in_flight_requests"`
	InFlightStreams       int64             `json:"in_flight_streams"`
	InFlightUpgrades      int64             `json:"in_flight_upgrades"`
	MaxInFlight           int               `json:"max_in_flight"`
	RequestsTotal         uint64            `json:"requests_total"`
	ErrorsTotal           uint64            `json:"errors_total"`
	RejectedOverloadTotal uint64            `json:"rejected_overload_total"`
	BytesInTotal          uint64            `json:"bytes_in_total"`
	BytesOutTotal         uint64            `json:"bytes_out_total"`
	ConsecutiveSuccesses  int               `json:"consecutive_successes"`
	ConsecutiveFailures   int               `json:"consecutive_failures"`
	PassiveFailures       int               `json:"passive_failures"`
	LastProbeAt           time.Time         `json:"last_probe_at,omitempty"`
	LastProbeLatencyMS    float64           `json:"last_probe_latency_ms,omitempty"`
	LastProbeError        string            `json:"last_probe_error,omitempty"`
	LastTransitionReason  string            `json:"last_transition_reason,omitempty"`
	Generation            uint64            `json:"generation"`
	Metadata              map[string]string `json:"metadata,omitempty"`
}

func (p *Proxy) emitRequestEvent(ev RequestEvent) {
	snap := p.activeState.Load()
	if snap == nil || snap.hooks.OnRequestComplete == nil {
		return
	}
	defer func() { _ = recover() }()
	snap.hooks.OnRequestComplete(ev)
}

func (p *Proxy) emitRetryEvent(ev RetryEvent) {
	snap := p.activeState.Load()
	if snap == nil || snap.hooks.OnRetry == nil {
		return
	}
	defer func() { _ = recover() }()
	snap.hooks.OnRetry(ev)
}

func (p *Proxy) emitHealthEvent(ev HealthTransitionEvent) {
	snap := p.activeState.Load()
	if snap == nil || snap.hooks.OnHealthChange == nil {
		return
	}
	defer func() { _ = recover() }()
	snap.hooks.OnHealthChange(ev)
}

func (p *Proxy) emitDrainEvent(ev DrainEvent) {
	snap := p.activeState.Load()
	if snap == nil || snap.hooks.OnDrainChange == nil {
		return
	}
	defer func() { _ = recover() }()
	snap.hooks.OnDrainChange(ev)
}

func (p *Proxy) emitConfigReloadEvent(ev ConfigReloadEvent) {
	snap := p.activeState.Load()
	if snap == nil || snap.hooks.OnConfigReload == nil {
		return
	}
	defer func() { _ = recover() }()
	snap.hooks.OnConfigReload(ev)
}

func (p *Proxy) emitShutdownEvent(ev ShutdownEvent) {
	snap := p.activeState.Load()
	if snap == nil || snap.hooks.OnShutdown == nil {
		return
	}
	defer func() { _ = recover() }()
	snap.hooks.OnShutdown(ev)
}

// Snapshot returns a point-in-time ProxySnapshot suitable for metrics exporters, health checks, and diagnostics.
func (p *Proxy) Snapshot() ProxySnapshot {
	st := p.State()
	alive := st != StateStopped
	snap := p.activeState.Load()

	outcomes := map[Outcome]uint64{
		OutcomeSuccess:            p.outcomeSuccess.Load(),
		OutcomeUpstreamHTTPStatus: p.outcomeUpstreamStatus.Load(),
		OutcomeUpstreamFailure:    p.outcomeUpstreamFailure.Load(),
		OutcomeTimeout:            p.outcomeTimeout.Load(),
		OutcomeClientDisconnect:   p.outcomeClientDisconnect.Load(),
		OutcomeNoEligibleBackend:  p.outcomeNoBackend.Load(),
		OutcomeLocalOverload:      p.outcomeLocalOverload.Load(),
		OutcomePolicyRejected:     p.outcomePolicyRejected.Load(),
		OutcomeRouteNotFound:      p.outcomeRouteNotFound.Load(),
	}

	out := ProxySnapshot{
		Version:                   Version,
		Alive:                     alive,
		Ready:                     false,
		State:                     st,
		ActiveRequests:            p.activeRequests.Load(),
		ActiveStreams:             p.activeStreams.Load(),
		ActiveUpgrades:            p.activeUpgrades.Load(),
		QueuedAdmissions:          p.queuedAdmissions.Load(),
		RequestsTotal:             p.requestsTotal.Load(),
		AdmissionRejectedTotal:    p.admissionRejectedTotal.Load(),
		RetriesTotal:              p.retriesTotal.Load(),
		RetryBudgetExhaustedTotal: p.retryBudgetExhaustedTotal.Load(),
		BytesInTotal:              p.bytesInTotal.Load(),
		BytesOutTotal:             p.bytesOutTotal.Load(),
		ProbesTotal:               p.probesTotal.Load(),
		ProbeFailuresTotal:        p.probeFailuresTotal.Load(),
		StaleProbesIgnoredTotal:   p.staleProbesIgnoredTotal.Load(),
		HealthTransitionsTotal:    p.healthTransitionsTotal.Load(),
		ConfigReloadsTotal:        p.configReloadsTotal.Load(),
		ConfigReloadFailuresTotal: p.configReloadFailuresTotal.Load(),
		Outcomes:                  outcomes,
		Timestamp:                 time.Now().UTC(),
	}

	if snap == nil {
		return out
	}

	out.ConfigRevision = snap.revision
	out.SecurityWarnings = append([]string(nil), snap.securityWarnings...)

	out.Routes = make([]RouteSnapshot, len(snap.routes))
	for i, rt := range snap.routes {
		out.Routes[i] = RouteSnapshot{
			ID:            rt.id,
			Priority:      rt.priority,
			Hosts:         append([]string(nil), rt.cfg.Hosts...),
			PathExact:     rt.cfg.PathExact,
			PathPrefix:    rt.cfg.PathPrefix,
			Methods:       append([]string(nil), rt.cfg.Methods...),
			Pool:          rt.poolName,
			MatchedTotal:  rt.matchedTotal.Load(),
			ActiveTotal:   rt.activeTotal.Load(),
			ErrorsTotal:   rt.errorsTotal.Load(),
			BytesInTotal:  rt.bytesInTotal.Load(),
			BytesOutTotal: rt.bytesOutTotal.Load(),
		}
	}

	anyPoolEligible := false
	out.Pools = make([]PoolSnapshot, len(snap.poolList))
	for i, bp := range snap.poolList {
		bp.mu.RLock()
		bList := append([]*backend(nil), bp.backends...)
		bp.mu.RUnlock()

		ps := PoolSnapshot{
			Name:                      bp.name,
			Balancer:                  bp.balancer,
			FailOpen:                  bp.cfg.FailOpen,
			TotalBackends:             len(bList),
			RetryAttemptsTotal:        bp.retryAttemptsTotal.Load(),
			RetryBudgetExhaustedTotal: bp.retryExhaustedTotal.Load(),
			Backends:                  make([]BackendSnapshot, len(bList)),
		}

		for j, b := range bList {
			bState := backendStateFromInt32(b.state.Load())
			elig := b.isEligible(false)
			if elig {
				ps.EligibleBackends++
			}
			switch bState {
			case BackendHealthy:
				ps.HealthyBackends++
			case BackendUnhealthy:
				ps.UnhealthyBackends++
			case BackendDraining:
				ps.DrainingBackends++
			}

			b.healthMu.Lock()
			cSucc := b.consecutiveSuccesses
			cFail := b.consecutiveFailures
			pFail := b.passiveFailures
			lastAt := b.lastProbeAt
			lastLatMS := float64(b.lastProbeLatency.Microseconds()) / 1000.0
			lastErr := b.lastProbeError
			lastReason := b.lastTransitionReason
			meta := cloneStringMap(b.metadata)
			b.healthMu.Unlock()

			ps.Backends[j] = BackendSnapshot{
				ID:                    b.id,
				Target:                b.targetURL.String(),
				State:                 bState,
				Eligible:              elig,
				Weight:                int(b.weight.Load()),
				InFlight:              b.inFlightTotal.Load(),
				InFlightRequests:      b.inFlightRequests.Load(),
				InFlightStreams:       b.inFlightStreams.Load(),
				InFlightUpgrades:      b.inFlightUpgrades.Load(),
				MaxInFlight:           int(b.maxInFlight.Load()),
				RequestsTotal:         b.requestsTotal.Load(),
				ErrorsTotal:           b.errorsTotal.Load(),
				RejectedOverloadTotal: b.rejectedOverloadTotal.Load(),
				BytesInTotal:          b.bytesInTotal.Load(),
				BytesOutTotal:         b.bytesOutTotal.Load(),
				ConsecutiveSuccesses:  cSucc,
				ConsecutiveFailures:   cFail,
				PassiveFailures:       pFail,
				LastProbeAt:           lastAt,
				LastProbeLatencyMS:    lastLatMS,
				LastProbeError:        lastErr,
				LastTransitionReason:  lastReason,
				Generation:            b.generation,
				Metadata:              meta,
			}
		}

		if ps.EligibleBackends > 0 || (bp.cfg.FailOpen && ps.TotalBackends > ps.DrainingBackends) {
			anyPoolEligible = true
		}
		out.Pools[i] = ps
	}

	if (st == StateConstructed || st == StateRunning) && anyPoolEligible {
		out.Ready = true
	}

	return out
}

// LivenessHandler returns an http.Handler reporting process/proxy liveness (200 OK while not stopped, 503 when stopped).
// Consuming applications choose where and how to mount this handler.
func (p *Proxy) LivenessHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		st := p.State()
		status := http.StatusOK
		if st == StateStopped {
			status = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"alive": status == http.StatusOK,
			"state": string(st),
		})
	})
}

// ReadinessHandler returns an http.Handler reporting proxy readiness (200 OK when not draining/stopped
// and at least one backend pool has eligible capacity; 503 Service Unavailable otherwise).
func (p *Proxy) ReadinessHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		snap := p.Snapshot()
		status := http.StatusOK
		if !snap.Ready {
			status = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ready":           snap.Ready,
			"state":           string(snap.State),
			"config_revision": snap.ConfigRevision,
		})
	})
}

// SnapshotHandler returns an http.Handler that serializes p.Snapshot() as JSON.
// Because snapshots include backend topology and health metrics, applications should mount
// this endpoint behind administrative authentication/authorization middleware.
func (p *Proxy) SnapshotHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		snap := p.Snapshot()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(snap)
	})
}
