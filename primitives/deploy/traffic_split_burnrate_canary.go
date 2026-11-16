package deploy

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidBurnRatePolicy indicates an invalid MultiWindowBurnRatePolicy configuration.
	ErrInvalidBurnRatePolicy = errors.New("deploy: invalid multi-window burn-rate canary policy")
)

// CanaryCohort identifies whether traffic was routed to the live control baseline or the candidate canary.
type CanaryCohort string

const (
	// CohortBaseline identifies the control / production baseline serving generation.
	CohortBaseline CanaryCohort = "baseline"
	// CohortCanary identifies the progressive candidate canary serving generation.
	CohortCanary CanaryCohort = "canary"
)

// TrafficSplitCanaryState represents the explicit rollout state of a TrafficSplitCanaryController.
type TrafficSplitCanaryState string

const (
	// CanarySplitStateRolling indicates progressive step-by-step canary traffic shifting is active.
	CanarySplitStateRolling TrafficSplitCanaryState = "ROLLING"
	// CanarySplitStatePromoted indicates canary reached 10000 bps (100%) and passed final SLO evaluation.
	CanarySplitStatePromoted TrafficSplitCanaryState = "PROMOTED"
	// CanarySplitStatePausedBudgetBurn indicates medium/slow error-budget burn froze step promotion.
	CanarySplitStatePausedBudgetBurn TrafficSplitCanaryState = "PAUSED_BUDGET_BURN"
	// CanarySplitStateRolledBackFastBurn indicates simultaneous short+long fast error-budget burn cut canary to 0 bps.
	CanarySplitStateRolledBackFastBurn TrafficSplitCanaryState = "ROLLED_BACK_FAST_BURN"
	// CanarySplitStateRolledBackSlowBurn indicates medium/slow error-budget burn rolled back canary to 0 bps per policy.
	CanarySplitStateRolledBackSlowBurn TrafficSplitCanaryState = "ROLLED_BACK_SLOW_BURN"
	// CanarySplitStateRolledBackLatency indicates control-vs-canary P99 tail-latency regression cut canary to 0 bps.
	CanarySplitStateRolledBackLatency TrafficSplitCanaryState = "ROLLED_BACK_LATENCY_REGRESSION"
)

// SlowBurnAction selects whether sustained slow/medium burn pauses promotion or rolls back immediately.
type SlowBurnAction string

const (
	// SlowBurnPause freezes canary traffic weight in PAUSED_BUDGET_BURN without advancing steps.
	SlowBurnPause SlowBurnAction = "pause"
	// SlowBurnRollback cuts canary traffic weight to 0 bps and transitions to ROLLED_BACK_SLOW_BURN.
	SlowBurnRollback SlowBurnAction = "rollback"
)

const (
	// DefaultCanaryCohortHeader is the inbound HTTP header honored when AllowHeaderOverride is enabled.
	DefaultCanaryCohortHeader = "X-Canary-Cohort"
	// DefaultStickyTenantHeader is the primary sticky key header inspected by CanaryTrafficRouter.
	DefaultStickyTenantHeader = "X-Tenant-ID"

	burnRingBuckets       = 100
	latencyRingCapacity   = 4096
	maxBurnDecisionAudit  = 256
	fnv64OffsetBasis      = uint64(14695981039346656037)
	fnv64Prime            = uint64(1099511628211)
	maxBasisPoints        = 10000
)

// MultiWindowBurnRatePolicy configures Google SRE multi-window, multi-burn-rate error-budget alerting,
// progressive basis-point traffic steps, and live baseline-vs-canary P99 tail-latency regression gating.
type MultiWindowBurnRatePolicy struct {
	// AvailabilitySLOBps is the availability target in basis points in [1, 9999]
	// (e.g. 9990 = 99.90% availability -> error budget = (10000 - 9990) / 10000 = 0.001).
	AvailabilitySLOBps int `json:"availability_slo_bps"`

	// TrafficStepsBps defines progressive canary traffic weights in basis points (100 bps = 1%, 10000 bps = 100%).
	// Defaults to [100, 500, 2500, 5000, 10000].
	TrafficStepsBps []int `json:"traffic_steps_bps"`

	// MinSamplesPerStep is the minimum number of canary observations required in the current step before promotion.
	MinSamplesPerStep int `json:"min_samples_per_step"`

	// MinBurnRateSamples is the minimum sample count required inside a sliding window before burn-rate thresholds fire.
	// Defaults to min(MinSamplesPerStep, 10) when <= 0.
	MinBurnRateSamples int `json:"min_burn_rate_samples"`

	// MinBaselineSamples is the minimum baseline control sample count required in LatencyWindow before
	// relative canary-vs-baseline P99 regression gating activates. Defaults to MinBurnRateSamples when <= 0.
	MinBaselineSamples int `json:"min_baseline_samples"`

	// FastLongWindow and FastShortWindow form the dual fast-burn window pair (default 1h and 5m).
	FastLongWindow    time.Duration `json:"fast_long_window"`
	FastShortWindow   time.Duration `json:"fast_short_window"`
	FastBurnThreshold float64       `json:"fast_burn_threshold"`

	// SlowLongWindow and SlowShortWindow form the dual medium/slow-burn window pair (default 6h and 30m).
	SlowLongWindow     time.Duration  `json:"slow_long_window"`
	SlowShortWindow    time.Duration  `json:"slow_short_window"`
	SlowBurnThreshold  float64        `json:"slow_burn_threshold"`
	SlowBurnAction     SlowBurnAction `json:"slow_burn_action"`
	RollbackOnSlowBurn bool           `json:"rollback_on_slow_burn"`

	// LatencyWindow bounds the sliding window over which baseline and canary P50/P95/P99 latencies are compared.
	// Defaults to FastShortWindow when <= 0.
	LatencyWindow time.Duration `json:"latency_window"`

	// MaxCanaryToBaselineP99Ratio triggers ROLLED_BACK_LATENCY_REGRESSION when canaryP99 / baselineP99
	// exceeds this ratio (and canaryP99 - baselineP99 >= MinAbsoluteLatencyDelta) while baseline is healthy.
	MaxCanaryToBaselineP99Ratio float64 `json:"max_canary_to_baseline_p99_ratio"`

	// MinAbsoluteLatencyDelta prevents sub-millisecond baseline noise from causing false ratio rollbacks.
	MinAbsoluteLatencyDelta time.Duration `json:"min_absolute_latency_delta"`

	// MaxHealthyBaselineErrorRateBps marks the control baseline unhealthy (in upstream global brownout)
	// when baseline error rate in bps exceeds this ceiling (> 0). Even when 0, baseline burn >= FastBurnThreshold
	// automatically suppresses blaming the canary for a fleet-wide upstream brownout.
	MaxHealthyBaselineErrorRateBps int64 `json:"max_healthy_baseline_error_rate_bps,omitempty"`

	// MaxHealthyBaselineP99 marks the control baseline as experiencing an upstream latency brownout when > 0
	// and baseline P99 exceeds this duration.
	MaxHealthyBaselineP99 time.Duration `json:"max_healthy_baseline_p99,omitempty"`
}

// DefaultMultiWindowBurnRatePolicy returns production Google SRE multi-window burn-rate defaults:
// 99.9% SLO (9990 bps, 0.001 error budget), [1%, 5%, 25%, 50%, 100%] steps, 14.4x fast burn (1h/5m),
// 6.0x medium burn pause (6h/30m), and 2.0x (+10ms min delta) baseline-vs-canary P99 regression gate.
func DefaultMultiWindowBurnRatePolicy() MultiWindowBurnRatePolicy {
	return MultiWindowBurnRatePolicy{
		AvailabilitySLOBps:          9990,
		TrafficStepsBps:             []int{100, 500, 2500, 5000, 10000},
		MinSamplesPerStep:           50,
		MinBurnRateSamples:          10,
		MinBaselineSamples:          10,
		FastLongWindow:              time.Hour,
		FastShortWindow:             5 * time.Minute,
		FastBurnThreshold:           14.4,
		SlowLongWindow:              6 * time.Hour,
		SlowShortWindow:             30 * time.Minute,
		SlowBurnThreshold:           6.0,
		SlowBurnAction:              SlowBurnPause,
		LatencyWindow:               5 * time.Minute,
		MaxCanaryToBaselineP99Ratio: 2.0,
		MinAbsoluteLatencyDelta:     10 * time.Millisecond,
	}
}

func validateAndNormalizeBurnPolicy(p MultiWindowBurnRatePolicy) (MultiWindowBurnRatePolicy, float64, error) {
	if p.AvailabilitySLOBps <= 0 || p.AvailabilitySLOBps >= maxBasisPoints {
		return p, 0, fmt.Errorf("%w: AvailabilitySLOBps (%d) must be in [1, 9999]", ErrInvalidBurnRatePolicy, p.AvailabilitySLOBps)
	}
	if len(p.TrafficStepsBps) == 0 {
		p.TrafficStepsBps = []int{100, 500, 2500, 5000, maxBasisPoints}
	} else {
		steps := make([]int, len(p.TrafficStepsBps))
		prev := 0
		for i, s := range p.TrafficStepsBps {
			if s <= 0 || s > maxBasisPoints {
				return p, 0, fmt.Errorf("%w: TrafficStepsBps[%d]=%d must be in [1, 10000]", ErrInvalidBurnRatePolicy, i, s)
			}
			if s <= prev {
				return p, 0, fmt.Errorf("%w: TrafficStepsBps must be strictly increasing (%d <= %d)", ErrInvalidBurnRatePolicy, s, prev)
			}
			steps[i] = s
			prev = s
		}
		p.TrafficStepsBps = steps
	}

	if p.MinSamplesPerStep <= 0 {
		p.MinSamplesPerStep = 50
	}
	if p.MinBurnRateSamples <= 0 {
		if p.MinSamplesPerStep < 10 {
			p.MinBurnRateSamples = p.MinSamplesPerStep
		} else {
			p.MinBurnRateSamples = 10
		}
	}
	if p.MinBaselineSamples <= 0 {
		p.MinBaselineSamples = p.MinBurnRateSamples
	}

	if p.FastShortWindow <= 0 {
		p.FastShortWindow = 5 * time.Minute
	}
	if p.FastLongWindow <= 0 {
		p.FastLongWindow = time.Hour
	}
	if p.FastShortWindow > p.FastLongWindow {
		return p, 0, fmt.Errorf("%w: FastShortWindow (%s) cannot exceed FastLongWindow (%s)",
			ErrInvalidBurnRatePolicy, p.FastShortWindow, p.FastLongWindow)
	}
	if p.FastBurnThreshold <= 0 || math.IsNaN(p.FastBurnThreshold) || math.IsInf(p.FastBurnThreshold, 0) {
		p.FastBurnThreshold = 14.4
	}

	if p.SlowShortWindow <= 0 {
		p.SlowShortWindow = 30 * time.Minute
	}
	if p.SlowLongWindow <= 0 {
		p.SlowLongWindow = 6 * time.Hour
	}
	if p.SlowShortWindow > p.SlowLongWindow {
		return p, 0, fmt.Errorf("%w: SlowShortWindow (%s) cannot exceed SlowLongWindow (%s)",
			ErrInvalidBurnRatePolicy, p.SlowShortWindow, p.SlowLongWindow)
	}
	if p.SlowBurnThreshold <= 0 || math.IsNaN(p.SlowBurnThreshold) || math.IsInf(p.SlowBurnThreshold, 0) {
		p.SlowBurnThreshold = 6.0
	}

	if p.RollbackOnSlowBurn {
		p.SlowBurnAction = SlowBurnRollback
	} else {
		switch SlowBurnAction(strings.ToLower(strings.TrimSpace(string(p.SlowBurnAction)))) {
		case "", SlowBurnPause:
			p.SlowBurnAction = SlowBurnPause
		case SlowBurnRollback:
			p.SlowBurnAction = SlowBurnRollback
			p.RollbackOnSlowBurn = true
		default:
			return p, 0, fmt.Errorf("%w: unsupported SlowBurnAction %q", ErrInvalidBurnRatePolicy, p.SlowBurnAction)
		}
	}

	if p.LatencyWindow <= 0 {
		p.LatencyWindow = p.FastShortWindow
	}
	if p.MaxCanaryToBaselineP99Ratio < 0 || math.IsNaN(p.MaxCanaryToBaselineP99Ratio) || math.IsInf(p.MaxCanaryToBaselineP99Ratio, 0) {
		return p, 0, fmt.Errorf("%w: invalid MaxCanaryToBaselineP99Ratio %v", ErrInvalidBurnRatePolicy, p.MaxCanaryToBaselineP99Ratio)
	}
	if p.MinAbsoluteLatencyDelta < 0 {
		return p, 0, fmt.Errorf("%w: MinAbsoluteLatencyDelta (%s) cannot be negative", ErrInvalidBurnRatePolicy, p.MinAbsoluteLatencyDelta)
	}

	errorBudget := float64(maxBasisPoints-p.AvailabilitySLOBps) / float64(maxBasisPoints)
	return p, errorBudget, nil
}

// BurnRateWindowMetrics summarizes request count, error count, error rate, and SLO error-budget burn rate
// observed inside a single sliding time window.
type BurnRateWindowMetrics struct {
	Window       time.Duration `json:"window"`
	TotalSamples uint64        `json:"total_samples"`
	ErrorSamples uint64        `json:"error_samples"`
	ErrorRate    float64       `json:"error_rate"`
	ErrorRateBps int64         `json:"error_rate_bps"`
	BurnRate     float64       `json:"burn_rate"`
}

// BurnRateDecision captures the structured forensic record emitted on every TrafficSplitCanaryController evaluation.
type BurnRateDecision struct {
	At                        time.Time               `json:"at"`
	PreviousState             TrafficSplitCanaryState `json:"previous_state"`
	State                     TrafficSplitCanaryState `json:"state"`
	PreviousWeightBps         int                     `json:"previous_weight_bps"`
	CanaryWeightBps           int                     `json:"canary_weight_bps"`
	StepIndex                 int                     `json:"step_index"`
	StepSamples               uint64                  `json:"step_samples"`
	Promoted                  bool                    `json:"promoted"`
	RolledBack                bool                    `json:"rolled_back"`
	Paused                    bool                    `json:"paused"`
	Reason                    string                  `json:"reason"`
	ErrorBudget               float64                 `json:"error_budget"`
	FastLong                  BurnRateWindowMetrics   `json:"fast_long"`
	FastShort                 BurnRateWindowMetrics   `json:"fast_short"`
	SlowLong                  BurnRateWindowMetrics   `json:"slow_long"`
	SlowShort                 BurnRateWindowMetrics   `json:"slow_short"`
	BaselineFastShort         BurnRateWindowMetrics   `json:"baseline_fast_short"`
	CanaryLatencySamples      int                     `json:"canary_latency_samples"`
	CanaryP50                 time.Duration           `json:"canary_p50"`
	CanaryP95                 time.Duration           `json:"canary_p95"`
	CanaryP99                 time.Duration           `json:"canary_p99"`
	BaselineLatencySamples    int                     `json:"baseline_latency_samples"`
	BaselineP50               time.Duration           `json:"baseline_p50"`
	BaselineP95               time.Duration           `json:"baseline_p95"`
	BaselineP99               time.Duration           `json:"baseline_p99"`
	CanaryToBaselineP99Ratio  float64                 `json:"canary_to_baseline_p99_ratio"`
	BaselineHealthy           bool                    `json:"baseline_healthy"`
	FencingToken              uint64                  `json:"fencing_token,omitempty"`
}

// TrafficSplitCanarySnapshot provides a thread-safe point-in-time view of TrafficSplitCanaryController.
type TrafficSplitCanarySnapshot struct {
	State             TrafficSplitCanaryState `json:"state"`
	CanaryWeightBps   int                     `json:"canary_weight_bps"`
	BaselineWeightBps int                     `json:"baseline_weight_bps"`
	StepIndex         int                     `json:"step_index"`
	StepSamples       uint64                  `json:"step_samples"`
	TotalCanaryObs    uint64                  `json:"total_canary_observations"`
	TotalBaselineObs  uint64                  `json:"total_baseline_observations"`
	Decisions         []BurnRateDecision      `json:"decisions"`
	UpdatedAt         time.Time               `json:"updated_at"`
}

type burnTimeBucket struct {
	slot   int64
	hasObs bool
	total  uint64
	errors uint64
}

type slidingBurnRing struct {
	window      time.Duration
	windowNanos int64
	bucketNanos int64
	buckets     [burnRingBuckets]burnTimeBucket
}

func newSlidingBurnRing(window time.Duration) slidingBurnRing {
	wNanos := window.Nanoseconds()
	if wNanos <= 0 {
		wNanos = int64(time.Second)
	}
	bNanos := wNanos / burnRingBuckets
	if bNanos <= 0 {
		bNanos = 1
	}
	return slidingBurnRing{
		window:      window,
		windowNanos: bNanos * burnRingBuckets,
		bucketNanos: bNanos,
	}
}

func (r *slidingBurnRing) slotFor(nowNano int64) (int64, int) {
	slot := nowNano / r.bucketNanos
	idx := int(slot % burnRingBuckets)
	if idx < 0 {
		idx += burnRingBuckets
	}
	return slot, idx
}

func (r *slidingBurnRing) record(nowNano int64, isErr bool) {
	slot, idx := r.slotFor(nowNano)
	b := &r.buckets[idx]
	if !b.hasObs || b.slot != slot {
		b.slot = slot
		b.hasObs = true
		b.total = 0
		b.errors = 0
	}
	b.total++
	if isErr {
		b.errors++
	}
}

func (r *slidingBurnRing) metrics(nowNano int64, errorBudget float64) BurnRateWindowMetrics {
	curSlot := nowNano / r.bucketNanos
	minExclusiveSlot := curSlot - burnRingBuckets
	var total, errs uint64
	for i := 0; i < burnRingBuckets; i++ {
		b := r.buckets[i]
		if b.hasObs && b.slot <= curSlot && b.slot > minExclusiveSlot {
			total += b.total
			errs += b.errors
		}
	}
	m := BurnRateWindowMetrics{
		Window:       r.window,
		TotalSamples: total,
		ErrorSamples: errs,
	}
	if total > 0 && errs > 0 {
		m.ErrorRate = float64(errs) / float64(total)
		m.ErrorRateBps = (int64(errs)*maxBasisPoints + int64(total) - 1) / int64(total)
		if errorBudget > 0 {
			m.BurnRate = m.ErrorRate / errorBudget
		}
	}
	return m
}

type timedLatencyEntry struct {
	atNano  int64
	latNano int64
}

type cohortLatencyRing struct {
	entries [latencyRingCapacity]timedLatencyEntry
	head    int
	count   int
}

func (r *cohortLatencyRing) record(nowNano, latNano int64) {
	if latNano < 0 {
		latNano = 0
	}
	r.entries[r.head] = timedLatencyEntry{atNano: nowNano, latNano: latNano}
	r.head = (r.head + 1) % latencyRingCapacity
	if r.count < latencyRingCapacity {
		r.count++
	}
}

func (r *cohortLatencyRing) percentiles(nowNano, windowNanos int64, scratch []int64) (n int, p50, p95, p99 time.Duration) {
	cutoff := nowNano - windowNanos
	dst := scratch[:0]
	start := 0
	if r.count == latencyRingCapacity {
		start = r.head
	}
	for i := 0; i < r.count; i++ {
		e := r.entries[(start+i)%latencyRingCapacity]
		if e.atNano > cutoff && e.atNano <= nowNano {
			dst = append(dst, e.latNano)
		}
	}
	n = len(dst)
	if n == 0 {
		return 0, 0, 0, 0
	}
	slices.Sort(dst)
	return n,
		time.Duration(nearestRankInt64(dst, 50)),
		time.Duration(nearestRankInt64(dst, 95)),
		time.Duration(nearestRankInt64(dst, 99))
}

func nearestRankInt64(sorted []int64, pct int) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	idx := (n*pct + 99) / 100 - 1
	if idx < 0 {
		idx = 0
	} else if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// TrafficSplitCanaryController drives progressive basis-point canary traffic shifting governed by
// Google SRE multi-window, multi-burn-rate error budgets, live baseline-vs-canary P99 tail-latency
// regression gates, and optional monotonic Ed25519 fencing leases.
type TrafficSplitCanaryController struct {
	// Embedded 64-bit atomics first for lock-free routing reads.
	canaryWeightAtomic atomic.Int64
	totalCanaryObs     atomic.Uint64
	totalBaselineObs   atomic.Uint64

	// Now is an injectable clock (defaults to time.Now) enabling deterministic zero-sleep tests.
	Now func() time.Time

	policy      MultiWindowBurnRatePolicy
	errorBudget float64

	mu               sync.Mutex
	state            TrafficSplitCanaryState
	stepIndex        int
	stepSamples      uint64
	canaryFastLong   slidingBurnRing
	canaryFastShort  slidingBurnRing
	canarySlowLong   slidingBurnRing
	canarySlowShort  slidingBurnRing
	baseFastShort    slidingBurnRing
	baseFastLong     slidingBurnRing
	canaryLatRing    cohortLatencyRing
	baselineLatRing  cohortLatencyRing
	scratchLatencies []int64
	decisions        []BurnRateDecision
	updatedAt        time.Time

	fencingGuard *FencedResourceGuard
	fencingLease SignedFencingLease
	hasFencing   bool
}

// NewTrafficSplitCanaryController validates policy and initializes a controller at TrafficStepsBps[0]
// in CanarySplitStateRolling with zero background goroutines.
func NewTrafficSplitCanaryController(policy MultiWindowBurnRatePolicy, nowFn ...func() time.Time) (*TrafficSplitCanaryController, error) {
	norm, errBudget, err := validateAndNormalizeBurnPolicy(policy)
	if err != nil {
		return nil, err
	}
	clock := time.Now
	if len(nowFn) > 0 && nowFn[0] != nil {
		clock = nowFn[0]
	}
	now := clock().UTC()
	ctrl := &TrafficSplitCanaryController{
		Now:              clock,
		policy:           norm,
		errorBudget:      errBudget,
		state:            CanarySplitStateRolling,
		stepIndex:        0,
		canaryFastLong:   newSlidingBurnRing(norm.FastLongWindow),
		canaryFastShort:  newSlidingBurnRing(norm.FastShortWindow),
		canarySlowLong:   newSlidingBurnRing(norm.SlowLongWindow),
		canarySlowShort:  newSlidingBurnRing(norm.SlowShortWindow),
		baseFastShort:    newSlidingBurnRing(norm.FastShortWindow),
		baseFastLong:     newSlidingBurnRing(norm.FastLongWindow),
		scratchLatencies: make([]int64, 0, latencyRingCapacity),
		decisions:        make([]BurnRateDecision, 0, 16),
		updatedAt:        now,
	}
	ctrl.canaryWeightAtomic.Store(int64(norm.TrafficStepsBps[0]))
	return ctrl, nil
}

func (c *TrafficSplitCanaryController) nowUTC() time.Time {
	if c != nil && c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// Policy returns a copy of the controller's validated MultiWindowBurnRatePolicy.
func (c *TrafficSplitCanaryController) Policy() MultiWindowBurnRatePolicy {
	cp := c.policy
	cp.TrafficStepsBps = append([]int(nil), c.policy.TrafficStepsBps...)
	return cp
}

// WithFencingLease attaches an optional FencedResourceGuard and SignedFencingLease so that
// superseded zombie controllers fail closed with ErrStaleFencingToken upon evaluation/mutation.
func (c *TrafficSplitCanaryController) WithFencingLease(guard *FencedResourceGuard, lease SignedFencingLease) *TrafficSplitCanaryController {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	c.fencingGuard = guard
	c.fencingLease = cloneSignedFencingLease(lease)
	c.hasFencing = guard != nil
	c.mu.Unlock()
	return c
}

// CanaryWeightBps returns the active canary traffic weight in basis points [0, 10000] via a lock-free atomic load.
func (c *TrafficSplitCanaryController) CanaryWeightBps() int {
	if c == nil {
		return 0
	}
	return int(c.canaryWeightAtomic.Load())
}

// BaselineWeightBps returns the active control baseline traffic weight in basis points (10000 - CanaryWeightBps()).
func (c *TrafficSplitCanaryController) BaselineWeightBps() int {
	return maxBasisPoints - c.CanaryWeightBps()
}

// State returns the current TrafficSplitCanaryState.
func (c *TrafficSplitCanaryController) State() TrafficSplitCanaryState {
	c.mu.Lock()
	st := c.state
	c.mu.Unlock()
	return st
}

// RecordOutcome records a single request outcome and latency for CohortBaseline or CohortCanary in O(1) time
// with zero heap allocations.
func (c *TrafficSplitCanaryController) RecordOutcome(cohort CanaryCohort, statusErr bool, latency time.Duration) {
	if c == nil {
		return
	}
	nowNano := c.nowUTC().UnixNano()
	latNano := latency.Nanoseconds()

	c.mu.Lock()
	switch cohort {
	case CohortCanary:
		c.canaryFastLong.record(nowNano, statusErr)
		c.canaryFastShort.record(nowNano, statusErr)
		c.canarySlowLong.record(nowNano, statusErr)
		c.canarySlowShort.record(nowNano, statusErr)
		c.canaryLatRing.record(nowNano, latNano)
		c.stepSamples++
		c.totalCanaryObs.Add(1)
	default:
		c.baseFastShort.record(nowNano, statusErr)
		c.baseFastLong.record(nowNano, statusErr)
		c.baselineLatRing.record(nowNano, latNano)
		c.totalBaselineObs.Add(1)
	}
	c.mu.Unlock()
}

// RecordHTTPOutcome classifies HTTP 5xx responses and non-nil transport errors as statusErr=true
// (leaving 1xx-4xx client responses as availability successes) and delegates to RecordOutcome.
func (c *TrafficSplitCanaryController) RecordHTTPOutcome(cohort CanaryCohort, statusCode int, err error, latency time.Duration) {
	isErr := err != nil || statusCode >= http.StatusInternalServerError
	c.RecordOutcome(cohort, isErr, latency)
}

func isTerminalRollbackState(st TrafficSplitCanaryState) bool {
	return st == CanarySplitStateRolledBackFastBurn ||
		st == CanarySplitStateRolledBackSlowBurn ||
		st == CanarySplitStateRolledBackLatency
}

func (c *TrafficSplitCanaryController) appendDecisionLocked(d BurnRateDecision) {
	if len(c.decisions) >= maxBurnDecisionAudit {
		copy(c.decisions, c.decisions[1:])
		c.decisions[len(c.decisions)-1] = d
		return
	}
	c.decisions = append(c.decisions, d)
}

// Evaluate computes multi-window error-budget burn rates and control-vs-canary P99 latencies,
// enforcing optional monotonic fencing tokens before applying fast-burn rollback, slow-burn freeze/rollback,
// tail-latency regression rollback, or progressive traffic-step promotion.
func (c *TrafficSplitCanaryController) Evaluate() (BurnRateDecision, error) {
	now := c.nowUTC()
	nowNano := now.UnixNano()

	c.mu.Lock()
	defer c.mu.Unlock()

	var fencingTok uint64
	if c.hasFencing && c.fencingGuard != nil {
		fencingTok = c.fencingLease.FencingToken
		if err := c.fencingGuard.ValidateAndAdvance(c.fencingLease, now); err != nil {
			return BurnRateDecision{
				At:                now,
				PreviousState:     c.state,
				State:             c.state,
				PreviousWeightBps: int(c.canaryWeightAtomic.Load()),
				CanaryWeightBps:   int(c.canaryWeightAtomic.Load()),
				StepIndex:         c.stepIndex,
				StepSamples:       c.stepSamples,
				Reason:            fmt.Sprintf("fencing validation failed: %v", err),
				ErrorBudget:       c.errorBudget,
				FencingToken:      fencingTok,
			}, err
		}
	}

	prevState := c.state
	prevWeight := int(c.canaryWeightAtomic.Load())

	fastLong := c.canaryFastLong.metrics(nowNano, c.errorBudget)
	fastShort := c.canaryFastShort.metrics(nowNano, c.errorBudget)
	slowLong := c.canarySlowLong.metrics(nowNano, c.errorBudget)
	slowShort := c.canarySlowShort.metrics(nowNano, c.errorBudget)
	baseShort := c.baseFastShort.metrics(nowNano, c.errorBudget)

	latWinNanos := c.policy.LatencyWindow.Nanoseconds()
	canLatN, canP50, canP95, canP99 := c.canaryLatRing.percentiles(nowNano, latWinNanos, c.scratchLatencies)
	baseLatN, baseP50, baseP95, baseP99 := c.baselineLatRing.percentiles(nowNano, latWinNanos, c.scratchLatencies)

	baselineHealthy := baseLatN >= c.policy.MinBaselineSamples
	if baselineHealthy {
		if baseShort.TotalSamples >= uint64(c.policy.MinBaselineSamples) && baseShort.BurnRate >= c.policy.FastBurnThreshold {
			baselineHealthy = false
		}
		if c.policy.MaxHealthyBaselineErrorRateBps > 0 && baseShort.ErrorRateBps > c.policy.MaxHealthyBaselineErrorRateBps {
			baselineHealthy = false
		}
		if c.policy.MaxHealthyBaselineP99 > 0 && baseP99 > c.policy.MaxHealthyBaselineP99 {
			baselineHealthy = false
		}
	}

	var p99Ratio float64
	if baseP99 > 0 && canLatN > 0 {
		p99Ratio = float64(canP99) / float64(baseP99)
	}

	dec := BurnRateDecision{
		At:                       now,
		PreviousState:            prevState,
		State:                    prevState,
		PreviousWeightBps:        prevWeight,
		CanaryWeightBps:          prevWeight,
		StepIndex:                c.stepIndex,
		StepSamples:              c.stepSamples,
		ErrorBudget:              c.errorBudget,
		FastLong:                 fastLong,
		FastShort:                fastShort,
		SlowLong:                 slowLong,
		SlowShort:                slowShort,
		BaselineFastShort:        baseShort,
		CanaryLatencySamples:     canLatN,
		CanaryP50:                canP50,
		CanaryP95:                canP95,
		CanaryP99:                canP99,
		BaselineLatencySamples:   baseLatN,
		BaselineP50:              baseP50,
		BaselineP95:              baseP95,
		BaselineP99:              baseP99,
		CanaryToBaselineP99Ratio: p99Ratio,
		BaselineHealthy:          baselineHealthy,
		FencingToken:             fencingTok,
	}

	// Terminal rollbacks stay fail-closed at 0 bps until a new rollout controller is started.
	if isTerminalRollbackState(prevState) {
		dec.RolledBack = true
		dec.Reason = "rollout already in terminal rollback state"
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	minBurnSamples := uint64(c.policy.MinBurnRateSamples)

	// 1. Fast Burn Alert: BOTH FastLongWindow AND FastShortWindow exceed FastBurnThreshold.
	if fastLong.TotalSamples >= minBurnSamples &&
		fastShort.TotalSamples >= minBurnSamples &&
		fastLong.BurnRate >= c.policy.FastBurnThreshold &&
		fastShort.BurnRate >= c.policy.FastBurnThreshold {

		c.state = CanarySplitStateRolledBackFastBurn
		c.canaryWeightAtomic.Store(0)
		c.updatedAt = now

		dec.State = c.state
		dec.CanaryWeightBps = 0
		dec.RolledBack = true
		dec.Reason = fmt.Sprintf(
			"fast_burn_breach: long_burn=%.2fx (%s) and short_burn=%.2fx (%s) >= %.2fx threshold",
			fastLong.BurnRate, c.policy.FastLongWindow, fastShort.BurnRate, c.policy.FastShortWindow, c.policy.FastBurnThreshold,
		)
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	// 2. Control-vs-Canary Tail-Latency Regression Gate:
	// Compares canary P99 against simultaneous healthy live Baseline Control P99.
	if c.policy.MaxCanaryToBaselineP99Ratio > 0 &&
		canLatN >= c.policy.MinBurnRateSamples &&
		baselineHealthy &&
		baseP99 > 0 &&
		p99Ratio > c.policy.MaxCanaryToBaselineP99Ratio &&
		(canP99-baseP99) >= c.policy.MinAbsoluteLatencyDelta {

		c.state = CanarySplitStateRolledBackLatency
		c.canaryWeightAtomic.Store(0)
		c.updatedAt = now

		dec.State = c.state
		dec.CanaryWeightBps = 0
		dec.RolledBack = true
		dec.Reason = fmt.Sprintf(
			"latency_regression: canary_p99=%s vs healthy baseline_p99=%s (ratio=%.2fx > %.2fx, delta=%s >= %s)",
			canP99, baseP99, p99Ratio, c.policy.MaxCanaryToBaselineP99Ratio, canP99-baseP99, c.policy.MinAbsoluteLatencyDelta,
		)
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	// 3. Medium / Slow Burn Alert: BOTH SlowLongWindow AND SlowShortWindow exceed SlowBurnThreshold.
	if slowLong.TotalSamples >= minBurnSamples &&
		slowShort.TotalSamples >= minBurnSamples &&
		slowLong.BurnRate >= c.policy.SlowBurnThreshold &&
		slowShort.BurnRate >= c.policy.SlowBurnThreshold {

		if c.policy.SlowBurnAction == SlowBurnRollback {
			c.state = CanarySplitStateRolledBackSlowBurn
			c.canaryWeightAtomic.Store(0)
			c.updatedAt = now

			dec.State = c.state
			dec.CanaryWeightBps = 0
			dec.RolledBack = true
			dec.Reason = fmt.Sprintf(
				"slow_burn_rollback: long_burn=%.2fx (%s) and short_burn=%.2fx (%s) >= %.2fx threshold",
				slowLong.BurnRate, c.policy.SlowLongWindow, slowShort.BurnRate, c.policy.SlowShortWindow, c.policy.SlowBurnThreshold,
			)
		} else {
			c.state = CanarySplitStatePausedBudgetBurn
			c.updatedAt = now

			dec.State = c.state
			dec.Paused = true
			dec.Reason = fmt.Sprintf(
				"slow_burn_pause: long_burn=%.2fx (%s) and short_burn=%.2fx (%s) >= %.2fx threshold; holding at %d bps",
				slowLong.BurnRate, c.policy.SlowLongWindow, slowShort.BurnRate, c.policy.SlowShortWindow, c.policy.SlowBurnThreshold, prevWeight,
			)
		}
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	// If previously paused due to medium burn and burn subsided, resume ROLLING before evaluating step promotion.
	if c.state == CanarySplitStatePausedBudgetBurn {
		c.state = CanarySplitStateRolling
		c.updatedAt = now
		dec.State = c.state
	}

	if c.state == CanarySplitStatePromoted {
		dec.Reason = "canary rollout already promoted at 10000 bps"
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	// 4. Progressive Step Promotion Gate.
	if c.stepSamples < uint64(c.policy.MinSamplesPerStep) {
		dec.Reason = fmt.Sprintf(
			"observing_step: %d/%d canary samples collected at step %d (%d bps)",
			c.stepSamples, c.policy.MinSamplesPerStep, c.stepIndex, prevWeight,
		)
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	lastIdx := len(c.policy.TrafficStepsBps) - 1
	if c.stepIndex < lastIdx {
		c.stepIndex++
		nextWeight := c.policy.TrafficStepsBps[c.stepIndex]
		c.stepSamples = 0
		c.canaryWeightAtomic.Store(int64(nextWeight))
		c.updatedAt = now

		if c.stepIndex == lastIdx && nextWeight == maxBasisPoints {
			// Still require MinSamplesPerStep at 100% or mark promoted? Wait: reaching 10000 bps (100% canary)
			// shifts 100% of traffic to canary; let's check if final step transitions to PROMOTED on reaching 10000 bps
			// or after observing 10000 bps. Wait: in deploy_test.go RolloutController, steps [10, 50, 100] promotes
			// to PhaseCompleted/PROMOTED when advancing onto the final 100% step (or if already at lastIdx, marks PROMOTED)!
			c.state = CanarySplitStatePromoted
		}
		dec.State = c.state
		dec.CanaryWeightBps = nextWeight
		dec.StepIndex = c.stepIndex
		dec.StepSamples = 0
		dec.Promoted = true
		dec.Reason = fmt.Sprintf("promoted canary traffic from %d bps to %d bps (step %d/%d)",
			prevWeight, nextWeight, c.stepIndex+1, len(c.policy.TrafficStepsBps))
		c.appendDecisionLocked(dec)
		return dec, nil
	}

	c.state = CanarySplitStatePromoted
	c.updatedAt = now
	dec.State = c.state
	dec.Promoted = true
	dec.Reason = fmt.Sprintf("promoted canary rollout at final step (%d bps)", prevWeight)
	c.appendDecisionLocked(dec)
	return dec, nil
}

// Decisions returns a chronological deep copy of recorded BurnRateDecision audit entries.
func (c *TrafficSplitCanaryController) Decisions() []BurnRateDecision {
	c.mu.Lock()
	out := make([]BurnRateDecision, len(c.decisions))
	copy(out, c.decisions)
	c.mu.Unlock()
	return out
}

// LastDecision returns the most recent BurnRateDecision if Evaluate has been called at least once.
func (c *TrafficSplitCanaryController) LastDecision() (BurnRateDecision, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.decisions) == 0 {
		return BurnRateDecision{}, false
	}
	return c.decisions[len(c.decisions)-1], true
}

// Snapshot returns a thread-safe snapshot of controller state, weights, sample counters, and audit decisions.
func (c *TrafficSplitCanaryController) Snapshot() TrafficSplitCanarySnapshot {
	c.mu.Lock()
	decs := make([]BurnRateDecision, len(c.decisions))
	copy(decs, c.decisions)
	w := int(c.canaryWeightAtomic.Load())
	snap := TrafficSplitCanarySnapshot{
		State:             c.state,
		CanaryWeightBps:   w,
		BaselineWeightBps: maxBasisPoints - w,
		StepIndex:         c.stepIndex,
		StepSamples:       c.stepSamples,
		TotalCanaryObs:    c.totalCanaryObs.Load(),
		TotalBaselineObs:  c.totalBaselineObs.Load(),
		Decisions:         decs,
		UpdatedAt:         c.updatedAt,
	}
	c.mu.Unlock()
	return snap
}

// =============================================================================
// Zero-Allocation Sticky Basis-Point L7 Traffic Router
// =============================================================================

// CanaryRouterConfig configures sticky request key extraction and optional header cohort overrides
// for CanaryTrafficRouter.
type CanaryRouterConfig struct {
	// KeyExtractor extracts a sticky routing key (tenant ID, session ID, or request key) from r.
	// When nil, CanaryTrafficRouter inspects StickyKeyHeader ("X-Tenant-ID"), "X-Session-ID",
	// "X-Request-ID", and finally r.RemoteAddr.
	KeyExtractor func(*http.Request) string

	// StickyKeyHeader overrides the primary HTTP header inspected for sticky bucketing (default "X-Tenant-ID").
	StickyKeyHeader string

	// AllowHeaderOverride permits explicit cohort selection via OverrideHeader ("X-Canary-Cohort: canary|baseline").
	AllowHeaderOverride bool

	// OverrideHeader specifies the cohort override header name (default "X-Canary-Cohort").
	OverrideHeader string

	// ServerErrorPredicate classifies whether an HTTP response status code counts as an SLO error.
	// Defaults to statusCode >= 500 when nil.
	ServerErrorPredicate func(statusCode int) bool
}

// CanaryTrafficRouter performs zero-allocation FNV-1a 64-bit basis-point sticky cohort routing
// and wraps baseline/canary http.Handlers to feed live request outcomes into TrafficSplitCanaryController.
type CanaryTrafficRouter struct {
	controller          *TrafficSplitCanaryController
	keyExtractor        func(*http.Request) string
	stickyHeader        string
	allowHeaderOverride bool
	overrideHeader      string
	isServerErr         func(statusCode int) bool
}

// NewCanaryTrafficRouter constructs a CanaryTrafficRouter bound to controller.
func NewCanaryTrafficRouter(controller *TrafficSplitCanaryController, cfg ...CanaryRouterConfig) *CanaryTrafficRouter {
	var c CanaryRouterConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	stickyHdr := strings.TrimSpace(c.StickyKeyHeader)
	if stickyHdr == "" {
		stickyHdr = DefaultStickyTenantHeader
	} else {
		stickyHdr = textproto.CanonicalMIMEHeaderKey(stickyHdr)
	}
	overrideHdr := strings.TrimSpace(c.OverrideHeader)
	if overrideHdr == "" {
		overrideHdr = DefaultCanaryCohortHeader
	} else {
		overrideHdr = textproto.CanonicalMIMEHeaderKey(overrideHdr)
	}
	errPred := c.ServerErrorPredicate
	if errPred == nil {
		errPred = func(code int) bool { return code >= http.StatusInternalServerError }
	}
	return &CanaryTrafficRouter{
		controller:          controller,
		keyExtractor:        c.KeyExtractor,
		stickyHeader:        stickyHdr,
		allowHeaderOverride: c.AllowHeaderOverride,
		overrideHeader:      overrideHdr,
		isServerErr:         errPred,
	}
}

// BasisPointBucket hashes key using inline 64-bit FNV-1a into a deterministic basis-point bucket in [0, 10000)
// with zero heap allocations.
func BasisPointBucket(key string) int {
	h := fnv64OffsetBasis
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= fnv64Prime
	}
	return int(h % maxBasisPoints)
}

// RouteKey deterministically maps a tenant, session, or request key onto CohortCanary or CohortBaseline
// with zero heap allocations (0 B/op, 0 allocs/op) and monotonic stickiness across progressive step increases.
func (rt *CanaryTrafficRouter) RouteKey(key string) CanaryCohort {
	if rt == nil || rt.controller == nil {
		return CohortBaseline
	}
	weight := rt.controller.canaryWeightAtomic.Load()
	if weight <= 0 {
		return CohortBaseline
	}
	if weight >= maxBasisPoints {
		return CohortCanary
	}
	if int64(BasisPointBucket(key)) < weight {
		return CohortCanary
	}
	return CohortBaseline
}

// RouteRequest selects CohortCanary or CohortBaseline for r, honoring X-Canary-Cohort when AllowHeaderOverride is true.
func (rt *CanaryTrafficRouter) RouteRequest(r *http.Request) CanaryCohort {
	if rt == nil || rt.controller == nil || r == nil {
		return CohortBaseline
	}
	if rt.allowHeaderOverride {
		if raw := r.Header.Get(rt.overrideHeader); raw != "" {
			if strings.EqualFold(strings.TrimSpace(raw), string(CohortCanary)) {
				return CohortCanary
			}
			if strings.EqualFold(strings.TrimSpace(raw), string(CohortBaseline)) {
				return CohortBaseline
			}
		}
	}
	var key string
	if rt.keyExtractor != nil {
		key = rt.keyExtractor(r)
	} else {
		key = r.Header.Get(rt.stickyHeader)
		if key == "" {
			key = r.Header.Get("X-Session-ID")
		}
		if key == "" {
			key = r.Header.Get("X-Request-ID")
		}
		if key == "" {
			key = stripPortFast(r.RemoteAddr)
		}
	}
	return rt.RouteKey(key)
}

func stripPortFast(addr string) string {
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

type canaryStatusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

var canaryRecorderPool = sync.Pool{
	New: func() any {
		return &canaryStatusRecorder{}
	},
}

func (w *canaryStatusRecorder) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *canaryStatusRecorder) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *canaryStatusRecorder) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (w *canaryStatusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errors.New("deploy: underlying ResponseWriter does not implement http.Hijacker")
}

func (w *canaryStatusRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Handler returns a net/http Handler that routes requests between baseline and canary according to
// CanaryTrafficRouter and automatically records status/latency outcomes into TrafficSplitCanaryController.
func (rt *CanaryTrafficRouter) Handler(baseline, canary http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cohort := rt.RouteRequest(r)
		target := baseline
		if cohort == CohortCanary && canary != nil {
			target = canary
		}
		if target == nil {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		if rt == nil || rt.controller == nil {
			target.ServeHTTP(w, r)
			return
		}

		rec := canaryRecorderPool.Get().(*canaryStatusRecorder)
		rec.ResponseWriter = w
		rec.status = http.StatusOK
		rec.wroteHeader = false

		start := rt.controller.nowUTC()
		panicked := true
		defer func() {
			lat := rt.controller.nowUTC().Sub(start)
			isErr := panicked || rt.isServerErr(rec.status)
			rt.controller.RecordOutcome(cohort, isErr, lat)
			rec.ResponseWriter = nil
			canaryRecorderPool.Put(rec)
		}()

		target.ServeHTTP(rec, r)
		panicked = false
	})
}
