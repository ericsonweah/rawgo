package push

import (
	"sync/atomic"
	"time"
)

// MetricsSnapshot provides a point-in-time, low-cardinality operational metrics snapshot
// for a Sender. No user IDs, endpoint capability paths, or secrets are ever stored in metrics.
type MetricsSnapshot struct {
	AttemptsTotal                uint64 `json:"attempts_total"`
	AcceptedTotal                uint64 `json:"accepted_total"`
	ValidationFailedTotal        uint64 `json:"validation_failed_total"`
	NotAttemptedTotal            uint64 `json:"not_attempted_total"`
	RejectedPermanentTotal       uint64 `json:"rejected_permanent_total"`
	RejectedAuthOrConfigTotal    uint64 `json:"rejected_auth_or_config_total"`
	RejectedPayloadTooLargeTotal uint64 `json:"rejected_payload_too_large_total"`
	ThrottledTotal               uint64 `json:"throttled_total"`
	FailedTransientTotal         uint64 `json:"failed_transient_total"`
	TransportFailureTotal        uint64 `json:"transport_failure_total"`
	CanceledTotal                uint64 `json:"canceled_total"`
	UncertainTotal               uint64 `json:"uncertain_total"`
	RetriesTotal                 uint64 `json:"retries_total"`
	SSRFBlockedTotal             uint64 `json:"ssrf_blocked_total"`
	StaleSubscriptionsTotal      uint64 `json:"stale_subscriptions_total"`
	ResubscribeRequiredTotal     uint64 `json:"resubscribe_required_total"`
	VAPIDCacheHitsTotal          uint64 `json:"vapid_cache_hits_total"`
	VAPIDCacheMissesTotal        uint64 `json:"vapid_cache_misses_total"`
	InFlightCurrent              int64  `json:"in_flight_current"`
	QueueWaitingCurrent          int64  `json:"queue_waiting_current"`
	SaturationRejectedTotal      uint64 `json:"saturation_rejected_total"`
	EncryptCount                 uint64 `json:"encrypt_count"`
	EncryptDurationNsTotal       uint64 `json:"encrypt_duration_ns_total"`
	SendCount                    uint64 `json:"send_count"`
	SendDurationNsTotal          uint64 `json:"send_duration_ns_total"`
}

type metricsCollector struct {
	attemptsTotal                atomic.Uint64
	acceptedTotal                atomic.Uint64
	validationFailedTotal        atomic.Uint64
	notAttemptedTotal            atomic.Uint64
	rejectedPermanentTotal       atomic.Uint64
	rejectedAuthOrConfigTotal    atomic.Uint64
	rejectedPayloadTooLargeTotal atomic.Uint64
	throttledTotal               atomic.Uint64
	failedTransientTotal         atomic.Uint64
	transportFailureTotal        atomic.Uint64
	canceledTotal                atomic.Uint64
	uncertainTotal               atomic.Uint64
	retriesTotal                 atomic.Uint64
	ssrfBlockedTotal             atomic.Uint64
	staleSubscriptionsTotal      atomic.Uint64
	resubscribeRequiredTotal     atomic.Uint64
	vapidCacheHitsTotal          atomic.Uint64
	vapidCacheMissesTotal        atomic.Uint64
	inFlightCurrent              atomic.Int64
	queueWaitingCurrent          atomic.Int64
	saturationRejectedTotal      atomic.Uint64
	encryptCount                 atomic.Uint64
	encryptDurationNsTotal       atomic.Uint64
	sendCount                    atomic.Uint64
	sendDurationNsTotal          atomic.Uint64
}

func (m *metricsCollector) snapshot() MetricsSnapshot {
	return MetricsSnapshot{
		AttemptsTotal:                m.attemptsTotal.Load(),
		AcceptedTotal:                m.acceptedTotal.Load(),
		ValidationFailedTotal:        m.validationFailedTotal.Load(),
		NotAttemptedTotal:            m.notAttemptedTotal.Load(),
		RejectedPermanentTotal:       m.rejectedPermanentTotal.Load(),
		RejectedAuthOrConfigTotal:    m.rejectedAuthOrConfigTotal.Load(),
		RejectedPayloadTooLargeTotal: m.rejectedPayloadTooLargeTotal.Load(),
		ThrottledTotal:               m.throttledTotal.Load(),
		FailedTransientTotal:         m.failedTransientTotal.Load(),
		TransportFailureTotal:        m.transportFailureTotal.Load(),
		CanceledTotal:                m.canceledTotal.Load(),
		UncertainTotal:               m.uncertainTotal.Load(),
		RetriesTotal:                 m.retriesTotal.Load(),
		SSRFBlockedTotal:             m.ssrfBlockedTotal.Load(),
		StaleSubscriptionsTotal:      m.staleSubscriptionsTotal.Load(),
		ResubscribeRequiredTotal:     m.resubscribeRequiredTotal.Load(),
		VAPIDCacheHitsTotal:          m.vapidCacheHitsTotal.Load(),
		VAPIDCacheMissesTotal:        m.vapidCacheMissesTotal.Load(),
		InFlightCurrent:              m.inFlightCurrent.Load(),
		QueueWaitingCurrent:          m.queueWaitingCurrent.Load(),
		SaturationRejectedTotal:      m.saturationRejectedTotal.Load(),
		EncryptCount:                 m.encryptCount.Load(),
		EncryptDurationNsTotal:       m.encryptDurationNsTotal.Load(),
		SendCount:                    m.sendCount.Load(),
		SendDurationNsTotal:          m.sendDurationNsTotal.Load(),
	}
}

func (m *metricsCollector) recordOutcome(o OutcomeStatus) {
	switch o {
	case OutcomeAccepted:
		m.acceptedTotal.Add(1)
	case OutcomeValidationFailed:
		m.validationFailedTotal.Add(1)
	case OutcomeNotAttempted:
		m.notAttemptedTotal.Add(1)
	case OutcomeRejectedPermanent:
		m.rejectedPermanentTotal.Add(1)
		m.staleSubscriptionsTotal.Add(1)
	case OutcomeRejectedAuthOrConfig:
		m.rejectedAuthOrConfigTotal.Add(1)
	case OutcomeRejectedPayloadTooLarge:
		m.rejectedPayloadTooLargeTotal.Add(1)
	case OutcomeThrottled:
		m.throttledTotal.Add(1)
	case OutcomeFailedTransient:
		m.failedTransientTotal.Add(1)
	case OutcomeTransportFailure:
		m.transportFailureTotal.Add(1)
	case OutcomeCanceled:
		m.canceledTotal.Add(1)
	case OutcomeUncertain:
		m.uncertainTotal.Add(1)
	}
}

// AttemptEvent describes a single outbound transmission attempt.
type AttemptEvent struct {
	MessageID        string
	ProviderHost     string
	RedactedEndpoint string
	VAPIDKeyID       string
	Attempt          int
	CiphertextBytes  int
	EffectiveTTL     int
	Urgency          Urgency
}

// ResultEvent describes the final outcome of a single-target or bulk-target delivery.
type ResultEvent struct {
	Result DeliveryResult
}

// ThrottleEvent is emitted when a push service responds with 429 Too Many Requests or Retry-After.
type ThrottleEvent struct {
	ProviderHost     string
	RedactedEndpoint string
	StatusCode       int
	RetryAfter       time.Duration
	RetryAfterAt     time.Time
	Attempt          int
}

// SaturationEvent is emitted when the Sender's concurrency or pending queue bounds are reached.
type SaturationEvent struct {
	InFlight     int64
	QueueWaiting int64
	MaxInFlight  int
	MaxPending   int
	Rejected     bool
}

// CleanupEvent is emitted when a subscription is flagged for deletion (404/410) or resubscription.
type CleanupEvent struct {
	SubscriptionID          string
	SubscriptionFingerprint string
	RedactedEndpoint        string
	ProviderHost            string
	StatusCode              int
	ShouldDelete            bool
	ShouldResubscribe       bool
}

// ObservabilityHooks configures optional synchronous, panic-safe operational callbacks.
// Callbacks must be non-blocking and fast; they are invoked with redacted, low-cardinality data.
type ObservabilityHooks struct {
	OnAttempt    func(AttemptEvent)
	OnResult     func(ResultEvent)
	OnThrottle   func(ThrottleEvent)
	OnSaturation func(SaturationEvent)
	OnCleanup    func(CleanupEvent)
}

func (h ObservabilityHooks) emitAttempt(ev AttemptEvent) {
	if h.OnAttempt == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnAttempt(ev)
}

func (h ObservabilityHooks) emitResult(ev ResultEvent) {
	if h.OnResult == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnResult(ev)
}

func (h ObservabilityHooks) emitThrottle(ev ThrottleEvent) {
	if h.OnThrottle == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnThrottle(ev)
}

func (h ObservabilityHooks) emitSaturation(ev SaturationEvent) {
	if h.OnSaturation == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnSaturation(ev)
}

func (h ObservabilityHooks) emitCleanup(ev CleanupEvent) {
	if h.OnCleanup == nil {
		return
	}
	defer func() { _ = recover() }()
	h.OnCleanup(ev)
}
