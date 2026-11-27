package discovery

import (
	"sync/atomic"
	"time"
)

// MetricsSnapshot provides a dependency-free operational snapshot of Registry,
// Prober, and Client/Cache health and resource saturation.
type MetricsSnapshot struct {
	RegistryID string `json:"registry_id"`
	Epoch      uint64 `json:"epoch"`
	Revision   uint64 `json:"revision"`

	// Current gauge state
	ActiveServices     int `json:"active_services"`
	ActiveInstances    int `json:"active_instances"`
	EligibleInstances  int `json:"eligible_instances"`
	DrainingInstances  int `json:"draining_instances"`
	UnreadyInstances   int `json:"unready_instances"`
	WithdrawnInstances int `json:"withdrawn_instances"`
	ExpiredInstances   int `json:"expired_instances"`
	ActiveWatchers     int `json:"active_watchers"`
	RetainedWatchEvents int `json:"retained_watch_events"`

	// Cumulative mutation counters
	RegistrationsTotal          uint64 `json:"registrations_total"`
	IdempotentRegistrationsTotal uint64 `json:"idempotent_registrations_total"`
	RegistrationConflictsTotal  uint64 `json:"registration_conflicts_total"`
	GenerationReplacementsTotal uint64 `json:"generation_replacements_total"`
	RenewalsTotal               uint64 `json:"renewals_total"`
	RenewalFailuresTotal        uint64 `json:"renewal_failures_total"`
	StaleLeaseRejectionsTotal   uint64 `json:"stale_lease_rejections_total"`
	UpdatesTotal                uint64 `json:"updates_total"`
	DeregistrationsTotal        uint64 `json:"deregistrations_total"`
	ExpiriesTotal               uint64 `json:"expiries_total"`

	// Resolution & query counters
	ResolveRequestsTotal      uint64 `json:"resolve_requests_total"`
	ResolveEmptyTotal         uint64 `json:"resolve_empty_total"`
	ResolveErrorsTotal        uint64 `json:"resolve_errors_total"`
	ResolveLatencyMicrosTotal uint64 `json:"resolve_latency_micros_total"`
	ResolveLatencyMaxMicros   uint64 `json:"resolve_latency_max_micros"`

	// Watch observation counters
	WatchSubscriptionsTotal uint64 `json:"watch_subscriptions_total"`
	WatchEventsEmittedTotal uint64 `json:"watch_events_emitted_total"`
	WatchLagDropsTotal      uint64 `json:"watch_lag_drops_total"`
	WatchResyncsTotal       uint64 `json:"watch_resyncs_total"`

	// Security & saturation counters
	AuthFailuresTotal       uint64 `json:"auth_failures_total"`
	AuthzDenialsTotal       uint64 `json:"authz_denials_total"`
	RejectedOverloadTotal   uint64 `json:"rejected_overload_total"`
	RejectedValidationTotal uint64 `json:"rejected_validation_total"`

	// Active probing counters
	ProbesTotal          uint64 `json:"probes_total"`
	ProbeFailuresTotal   uint64 `json:"probe_failures_total"`
	ProbeBlockedSSRFTotal uint64 `json:"probe_blocked_ssrf_total"`

	// Persistence counters
	PersistenceWritesTotal     uint64 `json:"persistence_writes_total"`
	PersistenceErrorsTotal     uint64 `json:"persistence_errors_total"`
	PersistenceRecoveriesTotal uint64 `json:"persistence_recoveries_total"`
}

type atomicMetrics struct {
	registrationsTotal           atomic.Uint64
	idempotentRegistrationsTotal atomic.Uint64
	registrationConflictsTotal   atomic.Uint64
	generationReplacementsTotal  atomic.Uint64
	renewalsTotal                atomic.Uint64
	renewalFailuresTotal         atomic.Uint64
	staleLeaseRejectionsTotal    atomic.Uint64
	updatesTotal                 atomic.Uint64
	deregistrationsTotal         atomic.Uint64
	expiriesTotal                atomic.Uint64

	resolveRequestsTotal      atomic.Uint64
	resolveEmptyTotal         atomic.Uint64
	resolveErrorsTotal        atomic.Uint64
	resolveLatencyMicrosTotal atomic.Uint64
	resolveLatencyMaxMicros   atomic.Uint64

	watchSubscriptionsTotal atomic.Uint64
	watchEventsEmittedTotal atomic.Uint64
	watchLagDropsTotal      atomic.Uint64
	watchResyncsTotal       atomic.Uint64

	authFailuresTotal       atomic.Uint64
	authzDenialsTotal       atomic.Uint64
	rejectedOverloadTotal   atomic.Uint64
	rejectedValidationTotal atomic.Uint64

	probesTotal           atomic.Uint64
	probeFailuresTotal    atomic.Uint64
	probeBlockedSSRFTotal atomic.Uint64

	persistenceWritesTotal     atomic.Uint64
	persistenceErrorsTotal     atomic.Uint64
	persistenceRecoveriesTotal atomic.Uint64
}

func (m *atomicMetrics) recordResolveLatency(d time.Duration) {
	us := uint64(d.Microseconds())
	m.resolveLatencyMicrosTotal.Add(us)
	for {
		cur := m.resolveLatencyMaxMicros.Load()
		if us <= cur || m.resolveLatencyMaxMicros.CompareAndSwap(cur, us) {
			break
		}
	}
}

// LifecycleTransition describes an instance change delivered to Hooks.OnLifecycleChange.
// Sensitive metadata values are always redacted before hook invocation.
type LifecycleTransition struct {
	Reason     string    `json:"reason"`
	Previous   *Instance `json:"previous,omitempty"`
	Current    *Instance `json:"current,omitempty"`
	Revision   uint64    `json:"revision"`
	RegistryID string    `json:"registry_id"`
	ObservedAt time.Time `json:"observed_at"`
}

// Hooks provides optional dependency-free operational callbacks.
// All hooks are invoked outside Registry locks with panic recovery so slow or
// faulty callbacks never block or crash registry mutations.
type Hooks struct {
	OnLifecycleChange func(ev LifecycleTransition)
	OnLeaseExpired    func(inst Instance)
	OnWatchLag        func(watcherID string, namespace, service string, droppedRevision uint64)
	OnWatchResync     func(watcherID string, reason string)
	OnAuthFailure     func(op string, reason string)
	OnAuthorityError  func(op string, err error)
	OnResolve         func(namespace, service string, eligibleCount int, latency time.Duration, err error)
}

func safeInvoke(fn func()) {
	if fn == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	fn()
}
