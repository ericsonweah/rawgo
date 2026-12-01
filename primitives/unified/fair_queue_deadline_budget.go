package unified

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultTenantHeader is the default inbound HTTP header inspected for tenant identification.
	DefaultTenantHeader = "X-RawGo-Tenant-ID"

	// DefaultTenantID is the fallback tenant identifier used when neither extractor nor header supplies one.
	DefaultTenantID = "default"

	// FairQueueRejectedHeader is set on 429 shed responses from TenantFairQueueScheduler.WrapHTTP.
	FairQueueRejectedHeader = "X-RawGo-FairQueue-Rejected"

	// FairQueueRejectTenantCap indicates per-tenant queue capacity (MaxQueuedPerTenant) was reached.
	FairQueueRejectTenantCap = "tenant_cap"

	// FairQueueRejectGlobalQueueFull indicates global wait-queue capacity (MaxTotalQueued) was reached.
	FairQueueRejectGlobalQueueFull = "global_queue_full"

	// FairQueueRejectQueueTimeout indicates QueueTimeout elapsed while queued in the WFQ min-heap.
	FairQueueRejectQueueTimeout = "queue_timeout"

	// HeaderTimeoutMs carries remaining timeout budget in integer milliseconds across RawGo hops.
	HeaderTimeoutMs = "X-RawGo-Timeout-Ms"

	// HeaderGrpcTimeout carries gRPC-compatible timeout strings (<N>H|M|S|m|u|n).
	HeaderGrpcTimeout = "Grpc-Timeout"

	// HeaderRequestDeadline carries an absolute deadline as Unix milliseconds or RFC 3339 timestamp.
	HeaderRequestDeadline = "X-Request-Deadline"

	// HeaderDeadlineShed is emitted on 504 Gateway Timeout responses shed before handler execution.
	HeaderDeadlineShed = "X-RawGo-Deadline-Shed"

	// DeadlineShedInsufficientBudget is the reason emitted in X-RawGo-Deadline-Shed on pre-execution shedding.
	DeadlineShedInsufficientBudget = "insufficient_budget"

	// EnvelopeMetaTimeoutMsKey is the canonical metadata key used for TCP/WS/UDP Envelope.Meta propagation.
	EnvelopeMetaTimeoutMsKey = "x-rawgo-timeout-ms"

	// EnvelopeMetaDeadlineKey is the canonical absolute-deadline metadata key used in Envelope.Meta.
	EnvelopeMetaDeadlineKey = "x-request-deadline"
)

const (
	defaultWFQMaxGlobalInFlight    = 64
	defaultWFQMaxTotalQueued       = 256
	defaultWFQMaxQueuedPerTenant   = 32
	defaultWFQMaxInFlightPerTenant = 32
	defaultWFQMaxTrackedTenants    = 4096
	defaultWFQTenantWeight         = 1
	defaultWFQQueueTimeout         = 250 * time.Millisecond
	defaultWFQEstimatedServiceCost = 1.0

	defaultDeadlineTimeout        = 5 * time.Second
	defaultDeadlineMaxTimeout     = 30 * time.Second
	defaultDeadlineMinRemaining   = 5 * time.Millisecond
	defaultDeadlineNetworkReserve = 1 * time.Millisecond
)

var (
	errFairQueueTenantCap = &UnifiedError{
		Code:      ErrCodeTenantFairQueueOverloaded,
		Transport: "http",
		Message:   "tenant_cap: per-tenant fair-queue capacity exceeded",
		Temporary: true,
	}
	errFairQueueGlobalFull = &UnifiedError{
		Code:      ErrCodeTenantFairQueueOverloaded,
		Transport: "http",
		Message:   "global_queue_full: global fair-queue capacity exceeded",
		Temporary: true,
	}
	errFairQueueTimeout = &UnifiedError{
		Code:      ErrCodeTenantFairQueueOverloaded,
		Transport: "http",
		Message:   "queue_timeout: tenant fair-queue wait timeout exceeded",
		Temporary: true,
		Timeout:   true,
	}

	shedBodyTenantCap       = []byte(`{"error":"tenant_fair_queue_overloaded","reason":"tenant_cap"}`)
	shedBodyGlobalQueueFull = []byte(`{"error":"tenant_fair_queue_overloaded","reason":"global_queue_full"}`)
	shedBodyQueueTimeout    = []byte(`{"error":"tenant_fair_queue_overloaded","reason":"queue_timeout"}`)
	shedBodyDeadlineBudget  = []byte(`{"error":"deadline_budget_insufficient","reason":"insufficient_budget"}`)
)

// =============================================================================
// 1. Multi-Tenant Weighted Fair-Queue (WFQ / Virtual-Finish-Time) Scheduler
// =============================================================================

// TenantFairQueueConfig configures a multi-tenant Virtual-Finish-Time Weighted Fair-Queue
// admission scheduler (TenantFairQueueScheduler).
type TenantFairQueueConfig struct {
	MaxGlobalInFlight    int            `json:"max_global_in_flight"`
	MaxTotalQueued       int            `json:"max_total_queued"`
	MaxQueuedPerTenant   int            `json:"max_queued_per_tenant"`
	MaxInFlightPerTenant int            `json:"max_in_flight_per_tenant"`
	MaxTrackedTenants    int            `json:"max_tracked_tenants"`
	DefaultTenantWeight  int            `json:"default_tenant_weight"`
	QueueTimeout         time.Duration  `json:"queue_timeout"`
	EstimatedServiceCost float64        `json:"estimated_service_cost"`
	TenantWeights        map[string]int `json:"tenant_weights,omitempty"`
	TenantHeader         string         `json:"tenant_header"`
}

// DefaultTenantFairQueueConfig returns validated production defaults for TenantFairQueueScheduler.
func DefaultTenantFairQueueConfig() TenantFairQueueConfig {
	return TenantFairQueueConfig{
		MaxGlobalInFlight:    defaultWFQMaxGlobalInFlight,
		MaxTotalQueued:       defaultWFQMaxTotalQueued,
		MaxQueuedPerTenant:   defaultWFQMaxQueuedPerTenant,
		MaxInFlightPerTenant: defaultWFQMaxInFlightPerTenant,
		MaxTrackedTenants:    defaultWFQMaxTrackedTenants,
		DefaultTenantWeight:  defaultWFQTenantWeight,
		QueueTimeout:         defaultWFQQueueTimeout,
		EstimatedServiceCost: defaultWFQEstimatedServiceCost,
		TenantHeader:         DefaultTenantHeader,
	}
}

func normalizeTenantFairQueueConfig(cfg TenantFairQueueConfig) TenantFairQueueConfig {
	if cfg.MaxGlobalInFlight <= 0 {
		cfg.MaxGlobalInFlight = defaultWFQMaxGlobalInFlight
	}
	if cfg.MaxInFlightPerTenant <= 0 {
		cfg.MaxInFlightPerTenant = cfg.MaxGlobalInFlight
	}
	if cfg.MaxInFlightPerTenant > cfg.MaxGlobalInFlight {
		cfg.MaxInFlightPerTenant = cfg.MaxGlobalInFlight
	}
	if cfg.MaxTotalQueued <= 0 {
		if cfg.MaxQueuedPerTenant > defaultWFQMaxTotalQueued {
			cfg.MaxTotalQueued = cfg.MaxQueuedPerTenant * 2
		} else {
			cfg.MaxTotalQueued = defaultWFQMaxTotalQueued
		}
	}
	if cfg.MaxQueuedPerTenant <= 0 {
		cfg.MaxQueuedPerTenant = defaultWFQMaxQueuedPerTenant
		if cfg.MaxQueuedPerTenant > cfg.MaxTotalQueued {
			cfg.MaxQueuedPerTenant = cfg.MaxTotalQueued
		}
	}
	if cfg.MaxTrackedTenants <= 0 {
		cfg.MaxTrackedTenants = defaultWFQMaxTrackedTenants
	}
	if cfg.DefaultTenantWeight <= 0 {
		cfg.DefaultTenantWeight = defaultWFQTenantWeight
	}
	if cfg.QueueTimeout <= 0 {
		cfg.QueueTimeout = defaultWFQQueueTimeout
	}
	if cfg.EstimatedServiceCost <= 0 || math.IsNaN(cfg.EstimatedServiceCost) || math.IsInf(cfg.EstimatedServiceCost, 0) {
		cfg.EstimatedServiceCost = defaultWFQEstimatedServiceCost
	}
	cfg.TenantHeader = strings.TrimSpace(cfg.TenantHeader)
	if cfg.TenantHeader == "" {
		cfg.TenantHeader = DefaultTenantHeader
	} else {
		cfg.TenantHeader = textproto.CanonicalMIMEHeaderKey(cfg.TenantHeader)
	}
	if len(cfg.TenantWeights) > 0 {
		copied := make(map[string]int, len(cfg.TenantWeights))
		for k, w := range cfg.TenantWeights {
			clean := strings.TrimSpace(k)
			if clean != "" && w > 0 {
				copied[clean] = w
			}
		}
		cfg.TenantWeights = copied
	} else {
		cfg.TenantWeights = nil
	}
	return cfg
}

// TenantFairQueueSnapshot reports a point-in-time view of TenantFairQueueScheduler state and counters.
type TenantFairQueueSnapshot struct {
	GlobalInFlight            int64   `json:"global_in_flight"`
	TotalQueued               int64   `json:"total_queued"`
	AdmittedTotal             uint64  `json:"admitted_total"`
	RejectedNoisyTenantTotal  uint64  `json:"rejected_noisy_tenant_total"`
	RejectedGlobalQueueTotal  uint64  `json:"rejected_global_queue_total"`
	RejectedQueueTimeoutTotal uint64  `json:"rejected_queue_timeout_total"`
	ActiveTenants             int     `json:"active_tenants"`
	TrackedTenants            int     `json:"tracked_tenants"`
	EvictedIdleTenantsTotal   uint64  `json:"evicted_idle_tenants_total"`
	VirtualTime               float64 `json:"virtual_time"`
}

type wfqWaiter struct {
	startTag  float64
	finishTag float64
	seq       uint64
	ch        chan struct{}
	granted   bool
}

type tenantFQState struct {
	id            string
	invWeightCost float64 // cfg.EstimatedServiceCost / float64(weight)
	inFlight      int
	queued        int
	lastFinishTag float64
	waiters       []*wfqWaiter

	// Index in scheduler.eligibleHeap, or -1 when not eligible/queued.
	heapIdx int

	// Intrusive doubly-linked LRU list pointers when idle (inFlight == 0 && queued == 0).
	inIdleList bool
	idlePrev   *tenantFQState
	idleNext   *tenantFQState
}

// TenantFairQueueScheduler enforces multi-tenant Start-Time / Virtual-Finish-Time Weighted Fair
// Queuing (WFQ) over a bounded concurrency pool without spawning any background goroutines.
type TenantFairQueueScheduler struct {
	// 64-bit atomics placed first for 32-bit alignment.
	globalInFlightAtomic      atomic.Int64
	totalQueuedAtomic         atomic.Int64
	activeTenantsAtomic       atomic.Int64
	trackedTenantsAtomic      atomic.Int64
	admittedTotal             atomic.Uint64
	rejectedNoisyTenantTotal  atomic.Uint64
	rejectedGlobalQueueTotal  atomic.Uint64
	rejectedQueueTimeoutTotal atomic.Uint64
	evictedIdleTenantsTotal   atomic.Uint64
	virtualTimeBits           atomic.Uint64

	cfg                TenantFairQueueConfig
	defaultInvWCost    float64
	canonicalHeaderKey string

	mu               sync.Mutex
	globalInFlight   int
	totalQueued      int
	virtualTime      float64
	maxFinishTagSeen float64
	seq              uint64
	tenants          map[string]*tenantFQState
	eligibleHeap     []*tenantFQState
	idleHead         *tenantFQState
	idleTail         *tenantFQState
}

// NewTenantFairQueueScheduler constructs a TenantFairQueueScheduler with zero background goroutines.
func NewTenantFairQueueScheduler(cfg TenantFairQueueConfig) *TenantFairQueueScheduler {
	norm := normalizeTenantFairQueueConfig(cfg)
	initialMapCap := 64
	if norm.MaxTrackedTenants < initialMapCap {
		initialMapCap = norm.MaxTrackedTenants
	}
	return &TenantFairQueueScheduler{
		cfg:                norm,
		defaultInvWCost:    norm.EstimatedServiceCost / float64(norm.DefaultTenantWeight),
		canonicalHeaderKey: textproto.CanonicalMIMEHeaderKey(norm.TenantHeader),
		tenants:            make(map[string]*tenantFQState, initialMapCap),
	}
}

// Config returns a copy of the scheduler's normalized TenantFairQueueConfig.
func (s *TenantFairQueueScheduler) Config() TenantFairQueueConfig {
	if s == nil {
		return DefaultTenantFairQueueConfig()
	}
	cp := s.cfg
	if len(s.cfg.TenantWeights) > 0 {
		cp.TenantWeights = make(map[string]int, len(s.cfg.TenantWeights))
		for k, v := range s.cfg.TenantWeights {
			cp.TenantWeights[k] = v
		}
	}
	return cp
}

// Snapshot returns a lock-free point-in-time snapshot of the scheduler's concurrency, queue, and fairness counters.
func (s *TenantFairQueueScheduler) Snapshot() TenantFairQueueSnapshot {
	if s == nil {
		return TenantFairQueueSnapshot{}
	}
	return TenantFairQueueSnapshot{
		GlobalInFlight:            s.globalInFlightAtomic.Load(),
		TotalQueued:               s.totalQueuedAtomic.Load(),
		AdmittedTotal:             s.admittedTotal.Load(),
		RejectedNoisyTenantTotal:  s.rejectedNoisyTenantTotal.Load(),
		RejectedGlobalQueueTotal:  s.rejectedGlobalQueueTotal.Load(),
		RejectedQueueTimeoutTotal: s.rejectedQueueTimeoutTotal.Load(),
		ActiveTenants:             int(s.activeTenantsAtomic.Load()),
		TrackedTenants:            int(s.trackedTenantsAtomic.Load()),
		EvictedIdleTenantsTotal:   s.evictedIdleTenantsTotal.Load(),
		VirtualTime:               math.Float64frombits(s.virtualTimeBits.Load()),
	}
}

func (s *TenantFairQueueScheduler) tenantInvWeightCost(tenantID string) float64 {
	if len(s.cfg.TenantWeights) > 0 {
		if w, ok := s.cfg.TenantWeights[tenantID]; ok && w > 0 {
			return s.cfg.EstimatedServiceCost / float64(w)
		}
	}
	return s.defaultInvWCost
}

func (s *TenantFairQueueScheduler) unlinkIdleLocked(t *tenantFQState) {
	if !t.inIdleList {
		return
	}
	if t.idlePrev != nil {
		t.idlePrev.idleNext = t.idleNext
	} else {
		s.idleHead = t.idleNext
	}
	if t.idleNext != nil {
		t.idleNext.idlePrev = t.idlePrev
	} else {
		s.idleTail = t.idlePrev
	}
	t.idlePrev = nil
	t.idleNext = nil
	t.inIdleList = false
}

func (s *TenantFairQueueScheduler) appendIdleLocked(t *tenantFQState) {
	if t.inIdleList {
		return
	}
	t.idlePrev = s.idleTail
	t.idleNext = nil
	if s.idleTail != nil {
		s.idleTail.idleNext = t
	} else {
		s.idleHead = t
	}
	s.idleTail = t
	t.inIdleList = true
}

func (s *TenantFairQueueScheduler) evictIdleIfNeededLocked() {
	for len(s.tenants) > s.cfg.MaxTrackedTenants && s.idleHead != nil {
		victim := s.idleHead
		s.unlinkIdleLocked(victim)
		delete(s.tenants, victim.id)
		s.trackedTenantsAtomic.Add(-1)
		s.evictedIdleTenantsTotal.Add(1)
	}
}

func (s *TenantFairQueueScheduler) getOrCreateTenantLocked(tenantID string) *tenantFQState {
	if t, ok := s.tenants[tenantID]; ok {
		return t
	}
	for len(s.tenants) >= s.cfg.MaxTrackedTenants && s.idleHead != nil {
		victim := s.idleHead
		s.unlinkIdleLocked(victim)
		delete(s.tenants, victim.id)
		s.trackedTenantsAtomic.Add(-1)
		s.evictedIdleTenantsTotal.Add(1)
	}
	t := &tenantFQState{
		id:            tenantID,
		invWeightCost: s.tenantInvWeightCost(tenantID),
		heapIdx:       -1,
	}
	s.tenants[tenantID] = t
	s.trackedTenantsAtomic.Add(1)
	s.appendIdleLocked(t)
	return t
}

func (s *TenantFairQueueScheduler) markTenantActiveLocked(t *tenantFQState) {
	if t.inIdleList {
		s.unlinkIdleLocked(t)
		s.activeTenantsAtomic.Add(1)
	}
}

func (s *TenantFairQueueScheduler) maybeMarkTenantIdleLocked(t *tenantFQState) {
	if t.inFlight == 0 && t.queued == 0 && !t.inIdleList {
		s.activeTenantsAtomic.Add(-1)
		if len(s.tenants) > s.cfg.MaxTrackedTenants {
			delete(s.tenants, t.id)
			s.trackedTenantsAtomic.Add(-1)
			s.evictedIdleTenantsTotal.Add(1)
			return
		}
		s.appendIdleLocked(t)
		s.evictIdleIfNeededLocked()
	}
}

func (s *TenantFairQueueScheduler) setVirtualTimeLocked(v float64) {
	if v > s.virtualTime {
		s.virtualTime = v
		s.virtualTimeBits.Store(math.Float64bits(v))
	}
}

// Min-heap of eligible tenants ordered by (waiters[0].finishTag, waiters[0].seq).
func wfqTenantLess(a, b *tenantFQState) bool {
	wa := a.waiters[0]
	wb := b.waiters[0]
	if wa.finishTag != wb.finishTag {
		return wa.finishTag < wb.finishTag
	}
	return wa.seq < wb.seq
}

func (s *TenantFairQueueScheduler) heapSwapLocked(i, j int) {
	s.eligibleHeap[i], s.eligibleHeap[j] = s.eligibleHeap[j], s.eligibleHeap[i]
	s.eligibleHeap[i].heapIdx = i
	s.eligibleHeap[j].heapIdx = j
}

func (s *TenantFairQueueScheduler) heapUpLocked(j int) {
	for {
		i := (j - 1) / 2
		if i == j || !wfqTenantLess(s.eligibleHeap[j], s.eligibleHeap[i]) {
			break
		}
		s.heapSwapLocked(i, j)
		j = i
	}
}

func (s *TenantFairQueueScheduler) heapDownLocked(i0, n int) bool {
	i := i0
	for {
		j1 := 2*i + 1
		if j1 >= n || j1 < 0 {
			break
		}
		j := j1
		if j2 := j1 + 1; j2 < n && wfqTenantLess(s.eligibleHeap[j2], s.eligibleHeap[j1]) {
			j = j2
		}
		if !wfqTenantLess(s.eligibleHeap[j], s.eligibleHeap[i]) {
			break
		}
		s.heapSwapLocked(i, j)
		i = j
	}
	return i > i0
}

func (s *TenantFairQueueScheduler) heapPushTenantLocked(t *tenantFQState) {
	if t.heapIdx >= 0 || len(t.waiters) == 0 || t.inFlight >= s.cfg.MaxInFlightPerTenant {
		return
	}
	t.heapIdx = len(s.eligibleHeap)
	s.eligibleHeap = append(s.eligibleHeap, t)
	s.heapUpLocked(t.heapIdx)
}

func (s *TenantFairQueueScheduler) heapFixTenantLocked(t *tenantFQState) {
	idx := t.heapIdx
	if idx < 0 || idx >= len(s.eligibleHeap) {
		return
	}
	if !s.heapDownLocked(idx, len(s.eligibleHeap)) {
		s.heapUpLocked(idx)
	}
}

func (s *TenantFairQueueScheduler) heapRemoveTenantLocked(t *tenantFQState) {
	idx := t.heapIdx
	if idx < 0 || idx >= len(s.eligibleHeap) {
		return
	}
	n := len(s.eligibleHeap) - 1
	if idx != n {
		s.heapSwapLocked(idx, n)
		s.eligibleHeap[n] = nil
		s.eligibleHeap = s.eligibleHeap[:n]
		t.heapIdx = -1
		if !s.heapDownLocked(idx, n) {
			s.heapUpLocked(idx)
		}
		return
	}
	s.eligibleHeap[n] = nil
	s.eligibleHeap = s.eligibleHeap[:n]
	t.heapIdx = -1
}

func (s *TenantFairQueueScheduler) dispatchLocked() {
	for s.globalInFlight < s.cfg.MaxGlobalInFlight && len(s.eligibleHeap) > 0 {
		t := s.eligibleHeap[0]
		if len(t.waiters) == 0 || t.inFlight >= s.cfg.MaxInFlightPerTenant {
			s.heapRemoveTenantLocked(t)
			continue
		}

		w := t.waiters[0]
		copy(t.waiters, t.waiters[1:])
		t.waiters[len(t.waiters)-1] = nil
		t.waiters = t.waiters[:len(t.waiters)-1]

		t.queued--
		s.totalQueued--
		s.totalQueuedAtomic.Add(-1)

		t.inFlight++
		s.globalInFlight++
		s.globalInFlightAtomic.Add(1)

		s.setVirtualTimeLocked(w.startTag)
		w.granted = true

		if len(t.waiters) == 0 || t.inFlight >= s.cfg.MaxInFlightPerTenant {
			s.heapRemoveTenantLocked(t)
		} else {
			s.heapFixTenantLocked(t)
		}

		w.ch <- struct{}{}
	}
}

func (s *TenantFairQueueScheduler) removeWaiterLocked(t *tenantFQState, target *wfqWaiter) bool {
	for i, w := range t.waiters {
		if w == target {
			wasHead := i == 0
			copy(t.waiters[i:], t.waiters[i+1:])
			t.waiters[len(t.waiters)-1] = nil
			t.waiters = t.waiters[:len(t.waiters)-1]

			t.queued--
			s.totalQueued--
			s.totalQueuedAtomic.Add(-1)

			if t.heapIdx >= 0 {
				if len(t.waiters) == 0 {
					s.heapRemoveTenantLocked(t)
				} else if wasHead {
					s.heapFixTenantLocked(t)
				}
			}
			s.maybeMarkTenantIdleLocked(t)
			return true
		}
	}
	return false
}

func (s *TenantFairQueueScheduler) releaseEntry(t *tenantFQState) {
	if s == nil || t == nil {
		return
	}
	s.mu.Lock()
	t.inFlight--
	s.globalInFlight--
	s.globalInFlightAtomic.Add(-1)

	if len(t.waiters) > 0 && t.inFlight < s.cfg.MaxInFlightPerTenant && t.heapIdx < 0 {
		s.heapPushTenantLocked(t)
	}
	s.dispatchLocked()

	if s.globalInFlight == 0 && s.totalQueued == 0 && s.maxFinishTagSeen > s.virtualTime {
		s.setVirtualTimeLocked(s.maxFinishTagSeen)
	}
	s.maybeMarkTenantIdleLocked(t)
	s.mu.Unlock()
}

func (s *TenantFairQueueScheduler) acquireEntry(ctx context.Context, tenantID string) (*tenantFQState, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if s == nil {
		return nil, "", nil
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}

	s.mu.Lock()
	t := s.getOrCreateTenantLocked(tenantID)

	// Fast Path: global pool has room, zero waiters are queued, and tenant is below MaxInFlightPerTenant.
	if s.globalInFlight < s.cfg.MaxGlobalInFlight && s.totalQueued == 0 && t.inFlight < s.cfg.MaxInFlightPerTenant {
		s.markTenantActiveLocked(t)
		startTag := s.virtualTime
		if t.lastFinishTag > startTag {
			startTag = t.lastFinishTag
		}
		finishTag := startTag + t.invWeightCost
		t.lastFinishTag = finishTag
		if finishTag > s.maxFinishTagSeen {
			s.maxFinishTagSeen = finishTag
		}
		s.setVirtualTimeLocked(startTag)

		t.inFlight++
		s.globalInFlight++
		s.globalInFlightAtomic.Add(1)
		s.mu.Unlock()

		s.admittedTotal.Add(1)
		return t, "", nil
	}

	// Contended Virtual-Time WFQ Path: enforce per-tenant and global queue bounds first.
	if t.queued >= s.cfg.MaxQueuedPerTenant {
		s.maybeMarkTenantIdleLocked(t)
		s.mu.Unlock()
		s.rejectedNoisyTenantTotal.Add(1)
		return nil, FairQueueRejectTenantCap, errFairQueueTenantCap
	}
	if s.totalQueued >= s.cfg.MaxTotalQueued {
		s.maybeMarkTenantIdleLocked(t)
		s.mu.Unlock()
		s.rejectedGlobalQueueTotal.Add(1)
		return nil, FairQueueRejectGlobalQueueFull, errFairQueueGlobalFull
	}

	s.markTenantActiveLocked(t)
	s.seq++
	startTag := s.virtualTime
	if t.lastFinishTag > startTag {
		startTag = t.lastFinishTag
	}
	finishTag := startTag + t.invWeightCost
	t.lastFinishTag = finishTag
	if finishTag > s.maxFinishTagSeen {
		s.maxFinishTagSeen = finishTag
	}

	w := &wfqWaiter{
		startTag:  startTag,
		finishTag: finishTag,
		seq:       s.seq,
		ch:        make(chan struct{}, 1),
	}
	t.waiters = append(t.waiters, w)
	t.queued++
	s.totalQueued++
	s.totalQueuedAtomic.Add(1)

	if t.inFlight < s.cfg.MaxInFlightPerTenant && t.heapIdx < 0 {
		s.heapPushTenantLocked(t)
	}
	s.dispatchLocked()
	s.mu.Unlock()

	timer := acquireAdaptiveTimer(s.cfg.QueueTimeout)
	select {
	case <-w.ch:
		releaseAdaptiveTimer(timer)
		if err := ctx.Err(); err != nil {
			s.releaseEntry(t)
			return nil, "", err
		}
		s.admittedTotal.Add(1)
		return t, "", nil

	case <-ctx.Done():
		releaseAdaptiveTimer(timer)
		s.mu.Lock()
		granted := w.granted
		if !granted {
			s.removeWaiterLocked(t, w)
		}
		s.mu.Unlock()
		if granted {
			<-w.ch
			s.releaseEntry(t)
		}
		return nil, "", ctx.Err()

	case <-timer.C:
		releaseAdaptiveTimer(timer)
		s.mu.Lock()
		granted := w.granted
		if !granted {
			s.removeWaiterLocked(t, w)
		}
		s.mu.Unlock()
		if granted {
			<-w.ch
			s.releaseEntry(t)
		}
		s.rejectedQueueTimeoutTotal.Add(1)
		return nil, FairQueueRejectQueueTimeout, errFairQueueTimeout
	}
}

// Acquire admits a request for tenantID immediately on the uncontended fast path or queues it in
// the Virtual-Finish-Time WFQ min-heap bounded by MaxQueuedPerTenant, MaxTotalQueued, and QueueTimeout.
// Returns an idempotent release callback or ErrTenantFairQueueOverloaded (or ctx.Err()).
func (s *TenantFairQueueScheduler) Acquire(ctx context.Context, tenantID string) (release func(), err error) {
	entry, _, err := s.acquireEntry(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return func() {}, nil
	}
	var done atomic.Bool
	return func() {
		if done.CompareAndSwap(false, true) {
			s.releaseEntry(entry)
		}
	}, nil
}

// AcquireWithReason behaves identically to Acquire while also returning the machine-readable shed
// reason ("tenant_cap", "global_queue_full", or "queue_timeout") when ErrTenantFairQueueOverloaded is returned.
func (s *TenantFairQueueScheduler) AcquireWithReason(ctx context.Context, tenantID string) (release func(), reason string, err error) {
	entry, reason, err := s.acquireEntry(ctx, tenantID)
	if err != nil {
		return nil, reason, err
	}
	if entry == nil {
		return func() {}, "", nil
	}
	var done atomic.Bool
	return func() {
		if done.CompareAndSwap(false, true) {
			s.releaseEntry(entry)
		}
	}, "", nil
}

func fairQueueShedBody(reason string) []byte {
	switch reason {
	case FairQueueRejectTenantCap:
		return shedBodyTenantCap
	case FairQueueRejectGlobalQueueFull:
		return shedBodyGlobalQueueFull
	default:
		return shedBodyQueueTimeout
	}
}

// WrapHTTP returns an HTTP middleware enforcing multi-tenant WFQ admission control.
// Tenant IDs are resolved via extractor(r) if non-nil, falling back to TenantHeader
// (default "X-RawGo-Tenant-ID") and then "default". Shed requests receive 429 Too Many Requests
// with Retry-After: 1 and X-RawGo-FairQueue-Rejected: tenant_cap|global_queue_full|queue_timeout.
func (s *TenantFairQueueScheduler) WrapHTTP(extractor func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if next == nil {
			next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		}
		if s == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var tenantID string
			if extractor != nil {
				tenantID = strings.TrimSpace(extractor(r))
			}
			if tenantID == "" && r != nil && r.Header != nil {
				if vals := r.Header[s.canonicalHeaderKey]; len(vals) > 0 {
					tenantID = strings.TrimSpace(vals[0])
				}
			}
			if tenantID == "" {
				tenantID = DefaultTenantID
			}

			entry, reason, err := s.acquireEntry(r.Context(), tenantID)
			if err != nil {
				if reason != "" {
					h := w.Header()
					h.Set("Retry-After", "1")
					h.Set(FairQueueRejectedHeader, reason)
					h.Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write(fairQueueShedBody(reason))
					return
				}
				if errors.Is(err, context.DeadlineExceeded) {
					w.WriteHeader(http.StatusGatewayTimeout)
					return
				}
				w.WriteHeader(http.StatusRequestTimeout)
				return
			}
			defer s.releaseEntry(entry)
			next.ServeHTTP(w, r)
		})
	}
}

// =============================================================================
// 2. Cross-Transport Deadline-Budget Propagation & Pre-Execution Shedding
// =============================================================================

// DeadlineBudgetPolicy configures inbound deadline-header parsing, MaxTimeout clamping,
// and pre-execution expired-budget load shedding.
type DeadlineBudgetPolicy struct {
	// DefaultTimeout is applied when an inbound request supplies no deadline header (default: 5s).
	DefaultTimeout time.Duration `json:"default_timeout"`

	// MaxTimeout clamps inbound timeout budgets so untrusted clients cannot request unbounded timeouts (default: 30s).
	MaxTimeout time.Duration `json:"max_timeout"`

	// MinRemainingBudget is the pre-execution budget floor (default: 5ms). Requests arriving with
	// remaining budget < MinRemainingBudget (after subtracting NetworkOverheadReserve) are shed
	// immediately with 504 Gateway Timeout before invoking downstream handlers.
	MinRemainingBudget time.Duration `json:"min_remaining_budget"`

	// NetworkOverheadReserve is subtracted from parsed inbound deadline budgets to account for
	// network transit and serialization overhead (default: 1ms in DefaultDeadlineBudgetPolicy).
	NetworkOverheadReserve time.Duration `json:"network_overhead_reserve"`

	// Clock is an optional injectable clock (defaults to time.Now) used to evaluate absolute
	// X-Request-Deadline headers deterministically in unit tests.
	Clock func() time.Time `json:"-"`
}

// DefaultDeadlineBudgetPolicy returns production defaults for cross-transport deadline-budget enforcement.
func DefaultDeadlineBudgetPolicy() DeadlineBudgetPolicy {
	return DeadlineBudgetPolicy{
		DefaultTimeout:         defaultDeadlineTimeout,
		MaxTimeout:             defaultDeadlineMaxTimeout,
		MinRemainingBudget:     defaultDeadlineMinRemaining,
		NetworkOverheadReserve: defaultDeadlineNetworkReserve,
	}
}

func normalizeDeadlineBudgetPolicy(p DeadlineBudgetPolicy) DeadlineBudgetPolicy {
	if p.DefaultTimeout == 0 && p.MaxTimeout == 0 && p.MinRemainingBudget == 0 && p.NetworkOverheadReserve == 0 && p.Clock == nil {
		return DefaultDeadlineBudgetPolicy()
	}
	if p.MaxTimeout <= 0 {
		p.MaxTimeout = defaultDeadlineMaxTimeout
		if p.DefaultTimeout > p.MaxTimeout {
			p.MaxTimeout = p.DefaultTimeout
		}
	}
	if p.DefaultTimeout <= 0 {
		p.DefaultTimeout = defaultDeadlineTimeout
	}
	if p.DefaultTimeout > p.MaxTimeout {
		p.DefaultTimeout = p.MaxTimeout
	}
	if p.MinRemainingBudget <= 0 {
		p.MinRemainingBudget = defaultDeadlineMinRemaining
	}
	if p.NetworkOverheadReserve < 0 {
		p.NetworkOverheadReserve = 0
	}
	return p
}

// DeadlineBudgetSnapshot exposes lock-free counters for DeadlineBudgetController.
type DeadlineBudgetSnapshot struct {
	AdmittedTotal            uint64 `json:"admitted_total"`
	ExpiredOnArrivalTotal    uint64 `json:"expired_on_arrival_total"`
	ClampedToMaxTotal        uint64 `json:"clamped_to_max_total"`
	DefaultAppliedTotal      uint64 `json:"default_applied_total"`
	InboundHeaderParsedTotal uint64 `json:"inbound_header_parsed_total"`
}

// DeadlineBudgetController enforces inbound timeout-budget parsing, MaxTimeout clamping,
// pre-execution expired-budget load shedding (504 Gateway Timeout), and context deadline attachment.
type DeadlineBudgetController struct {
	admittedTotal            atomic.Uint64
	expiredOnArrivalTotal    atomic.Uint64
	clampedToMaxTotal        atomic.Uint64
	defaultAppliedTotal      atomic.Uint64
	inboundHeaderParsedTotal atomic.Uint64

	policy DeadlineBudgetPolicy
}

// NewDeadlineBudgetController constructs a DeadlineBudgetController with zero background goroutines.
func NewDeadlineBudgetController(policy DeadlineBudgetPolicy) *DeadlineBudgetController {
	return &DeadlineBudgetController{
		policy: normalizeDeadlineBudgetPolicy(policy),
	}
}

// Policy returns the normalized DeadlineBudgetPolicy of c.
func (c *DeadlineBudgetController) Policy() DeadlineBudgetPolicy {
	if c == nil {
		return DefaultDeadlineBudgetPolicy()
	}
	return c.policy
}

// Snapshot returns a lock-free point-in-time DeadlineBudgetSnapshot.
func (c *DeadlineBudgetController) Snapshot() DeadlineBudgetSnapshot {
	if c == nil {
		return DeadlineBudgetSnapshot{}
	}
	return DeadlineBudgetSnapshot{
		AdmittedTotal:            c.admittedTotal.Load(),
		ExpiredOnArrivalTotal:    c.expiredOnArrivalTotal.Load(),
		ClampedToMaxTotal:        c.clampedToMaxTotal.Load(),
		DefaultAppliedTotal:      c.defaultAppliedTotal.Load(),
		InboundHeaderParsedTotal: c.inboundHeaderParsedTotal.Load(),
	}
}

func (c *DeadlineBudgetController) now() time.Time {
	if c != nil && c.policy.Clock != nil {
		return c.policy.Clock()
	}
	return time.Now()
}

var (
	canonHeaderTimeoutMs       = textproto.CanonicalMIMEHeaderKey(HeaderTimeoutMs)
	canonHeaderGrpcTimeout     = textproto.CanonicalMIMEHeaderKey(HeaderGrpcTimeout)
	canonHeaderRequestDeadline = textproto.CanonicalMIMEHeaderKey(HeaderRequestDeadline)
)

func parseStrictASCIIInt64(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if len(s) == 0 {
		return 0, false
	}
	neg := false
	idx := 0
	if s[0] == '-' {
		neg = true
		idx = 1
	} else if s[0] == '+' {
		idx = 1
	}
	if idx >= len(s) {
		return 0, false
	}
	for i := idx; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			if neg {
				return math.MinInt64, true
			}
			return math.MaxInt64, true
		}
		return 0, false
	}
	return v, true
}

func multiplyDurationClamped(n int64, unit time.Duration) time.Duration {
	if n <= 0 {
		if n == 0 {
			return 0
		}
		if n < math.MinInt64/int64(unit) {
			return time.Duration(math.MinInt64)
		}
		return time.Duration(n) * unit
	}
	if n > math.MaxInt64/int64(unit) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(n) * unit
}

// ParseGrpcTimeout parses a gRPC wire timeout string (<N>H|M|S|m|u|n) into a time.Duration,
// clamping overflows safely to math.MaxInt64.
func ParseGrpcTimeout(raw string) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 {
		return 0, false
	}
	unitChar := s[len(s)-1]
	numPart := s[:len(s)-1]
	if len(numPart) > 8 {
		// gRPC spec limits timeout integers to at most 8 ASCII digits; still ensure pure digits.
		for i := 0; i < len(numPart); i++ {
			if numPart[i] < '0' || numPart[i] > '9' {
				return 0, false
			}
		}
	}
	for i := 0; i < len(numPart); i++ {
		if numPart[i] < '0' || numPart[i] > '9' {
			return 0, false
		}
	}
	val, err := strconv.ParseInt(numPart, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			val = math.MaxInt64
		} else {
			return 0, false
		}
	}
	var unit time.Duration
	switch unitChar {
	case 'H':
		unit = time.Hour
	case 'M':
		unit = time.Minute
	case 'S':
		unit = time.Second
	case 'm':
		unit = time.Millisecond
	case 'u':
		unit = time.Microsecond
	case 'n':
		unit = time.Nanosecond
	default:
		return 0, false
	}
	return multiplyDurationClamped(val, unit), true
}

func parseRequestDeadlineValue(raw string, now time.Time) (time.Duration, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if unixMs, ok := parseStrictASCIIInt64(s); ok {
		dl := time.UnixMilli(unixMs)
		return dl.Sub(now), true
	}
	if dl, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return dl.Sub(now), true
	}
	return 0, false
}

// ParseInboundDeadlineBudget inspects X-RawGo-Timeout-Ms, Grpc-Timeout, and X-Request-Deadline
// (RFC 3339 or Unix-ms), returning the tightest remaining duration across present headers.
func ParseInboundDeadlineBudget(h http.Header, now time.Time) (remaining time.Duration, found bool) {
	if len(h) == 0 {
		return 0, false
	}
	merge := func(d time.Duration) {
		if !found || d < remaining {
			remaining = d
			found = true
		}
	}

	if vals := h[canonHeaderTimeoutMs]; len(vals) > 0 {
		for _, v := range vals {
			if ms, ok := parseStrictASCIIInt64(v); ok {
				merge(multiplyDurationClamped(ms, time.Millisecond))
			}
		}
	}
	if vals := h[canonHeaderGrpcTimeout]; len(vals) > 0 {
		for _, v := range vals {
			if d, ok := ParseGrpcTimeout(v); ok {
				merge(d)
			}
		}
	}
	if vals := h[canonHeaderRequestDeadline]; len(vals) > 0 {
		for _, v := range vals {
			if d, ok := parseRequestDeadlineValue(v, now); ok {
				merge(d)
			}
		}
	}
	return remaining, found
}

func writeInsufficientDeadlineShed(w http.ResponseWriter) {
	h := w.Header()
	h.Set(HeaderDeadlineShed, DeadlineShedInsufficientBudget)
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusGatewayTimeout)
	_, _ = w.Write(shedBodyDeadlineBudget)
}

var preClosedDeadlineCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

const (
	lazyDeadlineActive   int32 = 0
	lazyDeadlineCanceled int32 = 1
	lazyDeadlineExceeded int32 = 2
	lazyDeadlineParent   int32 = 3
)

// lazyDeadlineCtx attaches a request deadline without allocating a runtime time.Timer
// unless a consumer actually calls Done(), while strictly latching the first terminal
// error per Go's context.Context contract.
type lazyDeadlineCtx struct {
	parent    context.Context
	deadline  time.Time
	errState  atomic.Int32
	mu        sync.Mutex
	subCtx    context.Context
	subCancel context.CancelFunc
}

func (d *lazyDeadlineCtx) checkAndLatchState() int32 {
	if st := d.errState.Load(); st != lazyDeadlineActive {
		return st
	}
	if d.parent.Err() != nil {
		if d.errState.CompareAndSwap(lazyDeadlineActive, lazyDeadlineParent) {
			return lazyDeadlineParent
		}
		return d.errState.Load()
	}
	if !time.Now().Before(d.deadline) {
		if d.errState.CompareAndSwap(lazyDeadlineActive, lazyDeadlineExceeded) {
			return lazyDeadlineExceeded
		}
		return d.errState.Load()
	}
	return lazyDeadlineActive
}

func (d *lazyDeadlineCtx) Deadline() (time.Time, bool) {
	return d.deadline, true
}

func (d *lazyDeadlineCtx) Done() <-chan struct{} {
	if d.checkAndLatchState() != lazyDeadlineActive {
		return preClosedDeadlineCh
	}
	d.mu.Lock()
	if d.subCtx != nil {
		ch := d.subCtx.Done()
		d.mu.Unlock()
		return ch
	}
	if d.checkAndLatchState() != lazyDeadlineActive {
		d.mu.Unlock()
		return preClosedDeadlineCh
	}
	d.subCtx, d.subCancel = context.WithDeadline(d.parent, d.deadline)
	ch := d.subCtx.Done()
	d.mu.Unlock()
	return ch
}

func (d *lazyDeadlineCtx) Err() error {
	switch d.checkAndLatchState() {
	case lazyDeadlineCanceled:
		return context.Canceled
	case lazyDeadlineExceeded:
		return context.DeadlineExceeded
	case lazyDeadlineParent:
		if err := d.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	default:
		return nil
	}
}

func (d *lazyDeadlineCtx) Value(key any) any {
	return d.parent.Value(key)
}

func (d *lazyDeadlineCtx) cancel() {
	if !d.errState.CompareAndSwap(lazyDeadlineActive, lazyDeadlineCanceled) {
		return
	}
	d.mu.Lock()
	cancel := d.subCancel
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// WrapHTTP wraps next with inbound deadline-header parsing, MaxTimeout clamping, pre-execution
// MinRemainingBudget shedding (504 Gateway Timeout with X-RawGo-Deadline-Shed: insufficient_budget),
// and context.WithTimeout propagation.
func (c *DeadlineBudgetController) WrapHTTP(next http.Handler) http.Handler {
	if next == nil {
		next = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	}
	if c == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := c.now()
		inboundRem, hasInbound := ParseInboundDeadlineBudget(r.Header, now)

		var effective time.Duration
		if hasInbound {
			c.inboundHeaderParsedTotal.Add(1)
			effective = inboundRem - c.policy.NetworkOverheadReserve
			if effective <= 0 || effective < c.policy.MinRemainingBudget {
				c.expiredOnArrivalTotal.Add(1)
				writeInsufficientDeadlineShed(w)
				return
			}
			if effective > c.policy.MaxTimeout {
				effective = c.policy.MaxTimeout
				c.clampedToMaxTotal.Add(1)
			}
		} else {
			c.defaultAppliedTotal.Add(1)
			effective = c.policy.DefaultTimeout
			if effective > c.policy.MaxTimeout {
				effective = c.policy.MaxTimeout
			}
		}

		parentCtx := r.Context()
		if dl, hasCtxDL := parentCtx.Deadline(); hasCtxDL {
			ctxRem := dl.Sub(now)
			if ctxRem <= 0 || ctxRem < c.policy.MinRemainingBudget {
				c.expiredOnArrivalTotal.Add(1)
				writeInsufficientDeadlineShed(w)
				return
			}
			if ctxRem < effective {
				effective = ctxRem
			}
		}

		c.admittedTotal.Add(1)
		dctx := &lazyDeadlineCtx{
			parent:   parentCtx,
			deadline: time.Now().Add(effective),
		}
		defer dctx.cancel()
		next.ServeHTTP(w, r.WithContext(dctx))
	})
}

// Middleware returns a standard func(http.Handler) http.Handler middleware bound to c.
func (c *DeadlineBudgetController) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return c.WrapHTTP(next)
	}
}

// DeadlineBudgetMiddleware constructs a standalone HTTP middleware enforcing policy.
func DeadlineBudgetMiddleware(policy DeadlineBudgetPolicy) func(http.Handler) http.Handler {
	ctrl := NewDeadlineBudgetController(policy)
	return ctrl.Middleware()
}

func formatGrpcTimeout(d time.Duration) string {
	if d <= 0 {
		return "0n"
	}
	if ms := d / time.Millisecond; ms > 0 && ms <= 99999999 {
		return strconv.FormatInt(int64(ms), 10) + "m"
	}
	if us := d / time.Microsecond; us > 0 && us <= 99999999 {
		return strconv.FormatInt(int64(us), 10) + "u"
	}
	if ns := d.Nanoseconds(); ns > 0 && ns <= 99999999 {
		return strconv.FormatInt(ns, 10) + "n"
	}
	if sec := d / time.Second; sec > 0 && sec <= 99999999 {
		return strconv.FormatInt(int64(sec), 10) + "S"
	}
	if min := d / time.Minute; min > 0 && min <= 99999999 {
		return strconv.FormatInt(int64(min), 10) + "M"
	}
	hr := d / time.Hour
	if hr > 99999999 {
		hr = 99999999
	}
	return strconv.FormatInt(int64(hr), 10) + "H"
}

// InjectOutboundDeadlineHeaders writes remaining context deadline minus reserve into outbound
// HTTP headers (X-RawGo-Timeout-Ms, Grpc-Timeout, and RFC 3339 X-Request-Deadline).
// Returns false without mutating h if ctx carries no deadline or remaining <= 0 after reserve.
func InjectOutboundDeadlineHeaders(ctx context.Context, h http.Header, reserve time.Duration) bool {
	if ctx == nil || h == nil {
		return false
	}
	dl, ok := ctx.Deadline()
	if !ok {
		return false
	}
	if reserve < 0 {
		reserve = 0
	}
	effectiveDL := dl.Add(-reserve)
	rem := time.Until(effectiveDL)
	if rem <= 0 {
		return false
	}
	ms := rem.Milliseconds()
	if ms <= 0 {
		ms = 1
	}
	h.Set(HeaderTimeoutMs, strconv.FormatInt(ms, 10))
	h.Set(HeaderGrpcTimeout, formatGrpcTimeout(rem))
	h.Set(HeaderRequestDeadline, effectiveDL.UTC().Format(time.RFC3339Nano))
	return true
}

// PropagateDeadlineHeaders injects outbound deadline headers using the default 1ms network reserve.
func PropagateDeadlineHeaders(ctx context.Context, h http.Header) bool {
	return InjectOutboundDeadlineHeaders(ctx, h, defaultDeadlineNetworkReserve)
}

// DeadlineRemainingMillis returns the remaining budget in milliseconds for ctx (for TCP/WS/UDP
// envelope metadata propagation) and true if ctx carries a deadline, or (0, false) if unbounded.
// When a deadline is present and already expired, returns (0, true).
func DeadlineRemainingMillis(ctx context.Context) (int64, bool) {
	if ctx == nil {
		return 0, false
	}
	dl, ok := ctx.Deadline()
	if !ok {
		return 0, false
	}
	rem := time.Until(dl)
	if rem <= 0 {
		return 0, true
	}
	ms := rem.Milliseconds()
	if ms == 0 {
		ms = 1
	}
	return ms, true
}

// InjectDeadlineEnvelopeMeta writes remaining deadline budget minus reserve into a TCP, WebSocket,
// or UDP Envelope.Meta map ("x-rawgo-timeout-ms" and "x-request-deadline").
func InjectDeadlineEnvelopeMeta(ctx context.Context, meta map[string]string, reserve time.Duration) bool {
	if ctx == nil || meta == nil {
		return false
	}
	dl, ok := ctx.Deadline()
	if !ok {
		return false
	}
	if reserve < 0 {
		reserve = 0
	}
	effectiveDL := dl.Add(-reserve)
	rem := time.Until(effectiveDL)
	if rem <= 0 {
		return false
	}
	ms := rem.Milliseconds()
	if ms <= 0 {
		ms = 1
	}
	meta[EnvelopeMetaTimeoutMsKey] = strconv.FormatInt(ms, 10)
	meta[EnvelopeMetaDeadlineKey] = effectiveDL.UTC().Format(time.RFC3339Nano)
	return true
}

// ExtractDeadlineEnvelopeMeta parses remaining deadline budget from a TCP, WebSocket, or UDP
// Envelope.Meta map ("x-rawgo-timeout-ms" or "x-request-deadline").
func ExtractDeadlineEnvelopeMeta(meta map[string]string, now time.Time) (time.Duration, bool) {
	if len(meta) == 0 {
		return 0, false
	}
	var (
		best  time.Duration
		found bool
	)
	merge := func(d time.Duration) {
		if !found || d < best {
			best = d
			found = true
		}
	}
	if rawMs, ok := meta[EnvelopeMetaTimeoutMsKey]; ok {
		if ms, valid := parseStrictASCIIInt64(rawMs); valid {
			merge(multiplyDurationClamped(ms, time.Millisecond))
		}
	}
	if rawDL, ok := meta[EnvelopeMetaDeadlineKey]; ok {
		if d, valid := parseRequestDeadlineValue(rawDL, now); valid {
			merge(d)
		}
	}
	return best, found
}

// =============================================================================
// 3. *unified.Server Integration Helpers
// =============================================================================

func (s *Server) rebuildHTTPOuterMiddlewareLocked() {
	if s == nil || s.httpServer == nil {
		return
	}
	dc := s.drainCtrl.Load()
	dbc := s.deadlineBudgetCtrl.Load()
	fqs := s.fairQueueSched.Load()
	if dc == nil && dbc == nil && fqs == nil {
		s.httpServer.SetOuterMiddleware(nil)
		return
	}
	s.httpServer.SetOuterMiddleware(func(next http.Handler) http.Handler {
		h := next
		if fqs != nil {
			h = fqs.WrapHTTP(nil)(h)
		}
		if dbc != nil {
			h = dbc.WrapHTTP(h)
		}
		if dc != nil {
			h = dc.WrapHTTP(h)
		}
		return h
	})
}

// EnableTenantFairQueue attaches a multi-tenant Virtual-Finish-Time WFQ scheduler to s's HTTP engine.
func (s *Server) EnableTenantFairQueue(cfg TenantFairQueueConfig) *TenantFairQueueScheduler {
	sched := NewTenantFairQueueScheduler(cfg)
	if s == nil {
		return sched
	}
	s.mu.Lock()
	s.fairQueueSched.Store(sched)
	s.rebuildHTTPOuterMiddlewareLocked()
	s.mu.Unlock()
	return sched
}

// TenantFairQueueScheduler returns the Server's active *TenantFairQueueScheduler, or nil if not enabled.
func (s *Server) TenantFairQueueScheduler() *TenantFairQueueScheduler {
	if s == nil {
		return nil
	}
	return s.fairQueueSched.Load()
}

// TenantFairQueueSnapshot returns a point-in-time snapshot of the Server's TenantFairQueueScheduler
// and true if enabled, or (TenantFairQueueSnapshot{}, false) otherwise.
func (s *Server) TenantFairQueueSnapshot() (TenantFairQueueSnapshot, bool) {
	if s == nil {
		return TenantFairQueueSnapshot{}, false
	}
	sched := s.fairQueueSched.Load()
	if sched == nil {
		return TenantFairQueueSnapshot{}, false
	}
	return sched.Snapshot(), true
}

// EnableDeadlineBudget attaches a cross-transport DeadlineBudgetController to s's HTTP engine.
func (s *Server) EnableDeadlineBudget(policy DeadlineBudgetPolicy) *DeadlineBudgetController {
	ctrl := NewDeadlineBudgetController(policy)
	if s == nil {
		return ctrl
	}
	s.mu.Lock()
	s.deadlineBudgetCtrl.Store(ctrl)
	s.rebuildHTTPOuterMiddlewareLocked()
	s.mu.Unlock()
	return ctrl
}

// DeadlineBudgetController returns the Server's active *DeadlineBudgetController, or nil if not enabled.
func (s *Server) DeadlineBudgetController() *DeadlineBudgetController {
	if s == nil {
		return nil
	}
	return s.deadlineBudgetCtrl.Load()
}

// DeadlineBudgetSnapshot returns a point-in-time snapshot of the Server's DeadlineBudgetController
// and true if enabled, or (DeadlineBudgetSnapshot{}, false) otherwise.
func (s *Server) DeadlineBudgetSnapshot() (DeadlineBudgetSnapshot, bool) {
	if s == nil {
		return DeadlineBudgetSnapshot{}, false
	}
	ctrl := s.deadlineBudgetCtrl.Load()
	if ctrl == nil {
		return DeadlineBudgetSnapshot{}, false
	}
	return ctrl.Snapshot(), true
}
