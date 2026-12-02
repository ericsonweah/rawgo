package discovery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Resolver is the consumer-facing interface for resolving service endpoints.
type Resolver interface {
	Resolve(ctx context.Context, query ResolveQuery) (ResolveResult, error)
}

// Catalog is the full control-plane interface implemented by *Registry and *Client.
type Catalog interface {
	Resolver
	Register(ctx context.Context, req RegisterRequest) (RegisterResult, error)
	Renew(ctx context.Context, req RenewRequest) (RenewResult, error)
	Update(ctx context.Context, req UpdateRequest) (UpdateResult, error)
	Deregister(ctx context.Context, req DeregisterRequest) (DeregisterResult, error)
	Get(ctx context.Context, namespace, service, instanceID string) (Instance, error)
	ListServices(ctx context.Context, query ListServicesQuery) (ListServicesResult, error)
	Watch(ctx context.Context, query WatchQuery) (Watcher, error)
}

// RegistryConfig configures a *Registry instance.
type RegistryConfig struct {
	// RegistryID uniquely identifies this authority generation. If empty, a 128-bit random hex ID is generated.
	RegistryID string
	// Limits bounds services, instances, endpoints, metadata, TTLs, watchers, and history.
	Limits Limits
	// Persistence enables optional crash-safe WAL + atomic snapshot persistence.
	Persistence *FileStore
	// Clock supplies the current time. When nil, time.Now is used Together with monotonic elapsed-time tracking.
	Clock func() time.Time
	// Hooks registers optional dependency-free operational callbacks (invoked outside locks).
	Hooks Hooks
	// Logger is an optional structured logger; sensitive metadata is always redacted before logging.
	Logger *slog.Logger
}

type storedInstance struct {
	inst           Instance
	renewedElapsed time.Duration
}

type registryServiceSnapshot struct {
	instances          []Instance
	totalEligible      int
	earliestExpiryNano int64
}

type registryCatalogSnapshot struct {
	closed             bool
	revision           uint64
	registryID         string
	epoch              uint64
	hooks              Hooks
	earliestExpiryNano int64
	byNamespace        map[string]map[string]*registryServiceSnapshot
}

// Registry is RawGo's self-contained service catalog, lease authority, and watch coordinator.
// Constructing a Registry never starts background goroutines or opens network sockets.
type Registry struct {
	mu         sync.RWMutex
	registryID string
	epoch      uint64
	revision   uint64
	limits     Limits
	store      *FileStore
	recovery   RecoveryReport
	hooks      Hooks
	logger     *slog.Logger

	customClock bool
	clockFn     func() time.Time
	monoAnchor  time.Time

	// namespace -> service -> instanceID -> *storedInstance
	catalog       map[string]map[string]map[string]*storedInstance
	totalServices int
	totalRecords  int
	snap          atomic.Pointer[registryCatalogSnapshot]

	// Bounded revision history ring buffer for gap-free Watch cursor replay
	history    []historyTransition
	watchers   map[string]*registryWatcher
	nextLease  atomic.Uint64
	nextWatcherSeq atomic.Uint64

	metrics    atomicMetrics
	reaperWg   sync.WaitGroup
	reaperStop context.CancelFunc
	closed     bool
}

// NewRegistry creates a new Registry with the given configuration.
// If cfg.Persistence is provided, persisted records are recovered immediately.
func NewRegistry(cfgs ...RegistryConfig) (*Registry, error) {
	var cfg RegistryConfig
	if len(cfgs) > 0 {
		cfg = cfgs[0]
	}
	limits := cfg.Limits.withDefaults()
	regID := strings.TrimSpace(cfg.RegistryID)
	if regID == "" {
		regID = randomHex(16)
	}
	anchor := time.Now()
	clockFn := cfg.Clock
	customClock := clockFn != nil
	if clockFn == nil {
		clockFn = time.Now
	}

	r := &Registry{
		registryID:  regID,
		epoch:       1,
		revision:    0,
		limits:      limits,
		store:       cfg.Persistence,
		hooks:       cfg.Hooks,
		logger:      cfg.Logger,
		customClock: customClock,
		clockFn:     clockFn,
		monoAnchor:  anchor,
		catalog:     make(map[string]map[string]map[string]*storedInstance),
		history:     make([]historyTransition, 0, minInt(limits.MaxWatchHistory, 256)),
		watchers:    make(map[string]*registryWatcher),
	}

	if r.store != nil {
		now, elapsed := r.nowAndElapsed()
		restored, rep, err := r.store.Recover(now)
		if err != nil {
			r.metrics.persistenceErrorsTotal.Add(1)
			return nil, err
		}
		r.metrics.persistenceRecoveriesTotal.Add(1)
		r.recovery = rep
		if rep.RegistryID != "" && cfg.RegistryID == "" {
			r.registryID = rep.RegistryID
		}
		if rep.Epoch > 0 {
			r.epoch = rep.Epoch
		}
		if rep.Revision > 0 {
			r.revision = rep.Revision
		}
		for _, inst := range restored {
			rem := inst.ExpiresAt.Sub(now)
			if rem < 0 {
				rem = 0
			}
			rec := &storedInstance{
				inst:           inst.Clone(),
				renewedElapsed: elapsed - (inst.TTL - rem),
			}
			r.putRecordLocked(rec)
		}
	}
	r.rebuildFullSnapshotLocked()
	return r, nil
}

// RegistryID returns the authority identifier for this Registry.
func (r *Registry) RegistryID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.registryID
}

// Epoch returns the current authority epoch (incremented across persistent restarts).
func (r *Registry) Epoch() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.epoch
}

// Revision returns the current monotonic catalog revision.
func (r *Registry) Revision() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.revision
}

// Limits returns the active resource limits for this Registry.
func (r *Registry) Limits() Limits {
	return r.limits
}

// RecoveryReport returns the persistence recovery report from startup, if any.
func (r *Registry) RecoveryReport() RecoveryReport {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.recovery
}

func (r *Registry) nowAndElapsed() (time.Time, time.Duration) {
	now := r.clockFn()
	if r.customClock {
		return now.UTC(), now.Sub(r.monoAnchor)
	}
	// time.Since(r.monoAnchor) uses Go's monotonic clock reading attached to r.monoAnchor.
	return now.UTC(), time.Since(r.monoAnchor)
}

func (r *Registry) isRecordExpired(rec *storedInstance, now time.Time, elapsed time.Duration) bool {
	if rec == nil {
		return true
	}
	if rec.inst.Expired {
		return true
	}
	if rec.inst.TTL <= 0 {
		return false
	}
	if !r.customClock {
		return (elapsed - rec.renewedElapsed) >= rec.inst.TTL
	}
	return !rec.inst.ExpiresAt.After(now)
}

func (r *Registry) recordExpiryNanoLocked(rec *storedInstance) int64 {
	if rec == nil || rec.inst.Expired || rec.inst.TTL <= 0 {
		return math.MaxInt64
	}
	if r.customClock {
		return rec.inst.ExpiresAt.UnixNano()
	}
	return int64(rec.renewedElapsed + rec.inst.TTL)
}

func (r *Registry) buildServiceSnapshotLocked(ns, svc string) *registryServiceSnapshot {
	svcs := r.catalog[ns]
	if svcs == nil {
		return nil
	}
	insts := svcs[svc]
	if len(insts) == 0 {
		return nil
	}
	list := make([]Instance, 0, len(insts))
	totalEligible := 0
	earliest := int64(math.MaxInt64)
	for _, rec := range insts {
		if rec.inst.Eligible {
			totalEligible++
		}
		if exp := r.recordExpiryNanoLocked(rec); exp < earliest {
			earliest = exp
		}
		list = append(list, rec.inst.Clone())
	}
	sortInstances(list)
	return &registryServiceSnapshot{
		instances:          list,
		totalEligible:      totalEligible,
		earliestExpiryNano: earliest,
	}
}

func (r *Registry) rebuildFullSnapshotLocked() {
	if r.closed {
		r.publishClosedSnapshotLocked()
		return
	}
	byNS := make(map[string]map[string]*registryServiceSnapshot, len(r.catalog))
	earliest := int64(math.MaxInt64)
	for ns, svcs := range r.catalog {
		if len(svcs) == 0 {
			continue
		}
		svcMap := make(map[string]*registryServiceSnapshot, len(svcs))
		for svc := range svcs {
			if ss := r.buildServiceSnapshotLocked(ns, svc); ss != nil {
				svcMap[svc] = ss
				if ss.earliestExpiryNano < earliest {
					earliest = ss.earliestExpiryNano
				}
			}
		}
		if len(svcMap) > 0 {
			byNS[ns] = svcMap
		}
	}
	r.snap.Store(&registryCatalogSnapshot{
		closed:             false,
		revision:           r.revision,
		registryID:         r.registryID,
		epoch:              r.epoch,
		hooks:              r.hooks,
		earliestExpiryNano: earliest,
		byNamespace:        byNS,
	})
}

func (r *Registry) refreshServiceSnapshotLocked(ns, svc string) {
	if r.closed {
		r.publishClosedSnapshotLocked()
		return
	}
	prev := r.snap.Load()
	if prev == nil {
		r.rebuildFullSnapshotLocked()
		return
	}
	byNS := make(map[string]map[string]*registryServiceSnapshot, len(prev.byNamespace)+1)
	for k, v := range prev.byNamespace {
		byNS[k] = v
	}
	prevSvcs := prev.byNamespace[ns]
	newSvcs := make(map[string]*registryServiceSnapshot, len(prevSvcs)+1)
	for k, v := range prevSvcs {
		if k != svc {
			newSvcs[k] = v
		}
	}
	if updated := r.buildServiceSnapshotLocked(ns, svc); updated != nil {
		newSvcs[svc] = updated
	}
	if len(newSvcs) > 0 {
		byNS[ns] = newSvcs
	} else {
		delete(byNS, ns)
	}

	earliest := int64(math.MaxInt64)
	for _, svcMap := range byNS {
		for _, ss := range svcMap {
			if ss.earliestExpiryNano < earliest {
				earliest = ss.earliestExpiryNano
			}
		}
	}
	r.snap.Store(&registryCatalogSnapshot{
		closed:             false,
		revision:           r.revision,
		registryID:         r.registryID,
		epoch:              r.epoch,
		hooks:              r.hooks,
		earliestExpiryNano: earliest,
		byNamespace:        byNS,
	})
}

func (r *Registry) publishClosedSnapshotLocked() {
	r.snap.Store(&registryCatalogSnapshot{
		closed:             true,
		revision:           r.revision,
		registryID:         r.registryID,
		epoch:              r.epoch,
		hooks:              r.hooks,
		earliestExpiryNano: math.MaxInt64,
	})
}

func (r *Registry) getRecordLocked(namespace, service, instanceID string) *storedInstance {
	if svcs := r.catalog[namespace]; svcs != nil {
		if insts := svcs[service]; insts != nil {
			return insts[instanceID]
		}
	}
	return nil
}

func (r *Registry) putRecordLocked(rec *storedInstance) {
	ns := rec.inst.Namespace
	svc := rec.inst.Service
	id := rec.inst.InstanceID
	if r.catalog[ns] == nil {
		r.catalog[ns] = make(map[string]map[string]*storedInstance)
	}
	if r.catalog[ns][svc] == nil {
		r.catalog[ns][svc] = make(map[string]*storedInstance)
		r.totalServices++
	}
	if _, exists := r.catalog[ns][svc][id]; !exists {
		r.totalRecords++
	}
	r.catalog[ns][svc][id] = rec
}

func (r *Registry) deleteRecordLocked(namespace, service, instanceID string) bool {
	svcs := r.catalog[namespace]
	if svcs == nil {
		return false
	}
	insts := svcs[service]
	if insts == nil {
		return false
	}
	if _, exists := insts[instanceID]; !exists {
		return false
	}
	delete(insts, instanceID)
	r.totalRecords--
	if len(insts) == 0 {
		delete(svcs, service)
		r.totalServices--
	}
	if len(svcs) == 0 {
		delete(r.catalog, namespace)
	}
	return true
}

func (r *Registry) issueLeaseID() string {
	seq := r.nextLease.Add(1)
	return fmt.Sprintf("lease-%s-%d-%d", r.registryID[:minInt(len(r.registryID), 8)], r.epoch, seq)
}

// StartReaper starts an optional background goroutine that periodically sweeps expired leases
// at interval until ctx is canceled or r.Shutdown is called.
func (r *Registry) StartReaper(ctx context.Context, interval time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = 1 * time.Second
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return newError(CodeClosed, "registry is closed", ErrClosed)
	}
	if r.reaperStop != nil {
		r.reaperStop()
	}
	rCtx, cancel := context.WithCancel(ctx)
	r.reaperStop = cancel
	r.reaperWg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.reaperWg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-rCtx.Done():
				return
			case <-ticker.C:
				r.ExpireStale()
			}
		}
	}()
	return nil
}

// ExpireStale evaluates all active leases against elapsed time, transitions expired instances,
// notifies watchers and hooks, and returns the count of newly expired instances.
func (r *Registry) ExpireStale() int {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0
	}
	now, elapsed := r.nowAndElapsed()
	expiredList, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)
	hooks := r.hooks
	regID := r.registryID
	epoch := r.epoch
	r.mu.Unlock()

	r.finalizePostLockNotifications(expiredList, lagged, hooks, regID, epoch, now)
	return len(expiredList)
}

func (r *Registry) sweepExpiredLocked(now time.Time, elapsed time.Duration) {
	expiredList, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)
	if len(expiredList) > 0 || len(lagged) > 0 {
		hooks := r.hooks
		regID := r.registryID
		epoch := r.epoch
		// Dispatch callbacks asynchronously if called during an internal read/write lock
		// or defer until lock release. Because hooks are lightweight, spawning a short goroutine
		// only when lazy expiry occurs under lock keeps callbacks strictly outside r.mu!
		go r.finalizePostLockNotifications(expiredList, lagged, hooks, regID, epoch, now)
	}
}

func (r *Registry) sweepExpiredWithNotificationsLocked(now time.Time, elapsed time.Duration) ([]historyTransition, []*registryWatcher) {
	var expiredTransitions []historyTransition
	var laggedWatchers []*registryWatcher

	for _, svcs := range r.catalog {
		for _, insts := range svcs {
			for _, rec := range insts {
				if !rec.inst.Expired && r.isRecordExpired(rec, now, elapsed) {
					prevCopy := rec.inst.Clone()
					r.revision++
					rec.inst.Expired = true
					rec.inst.Eligible = false
					rec.inst.UpdatedAt = now
					rec.inst.Revision = r.revision
					r.metrics.expiriesTotal.Add(1)

					if r.store != nil {
						if err := r.store.AppendUpsert(r.registryID, r.epoch, r.revision, rec.inst); err != nil {
							r.metrics.persistenceErrorsTotal.Add(1)
						} else {
							r.metrics.persistenceWritesTotal.Add(1)
						}
					}

					curCopy := rec.inst.Clone()
					ht := historyTransition{
						eventType:  EventExpired,
						reason:     "lease_expired",
						revision:   r.revision,
						namespace:  rec.inst.Namespace,
						service:    rec.inst.Service,
						instanceID: rec.inst.InstanceID,
						current:    &curCopy,
						previous:   &prevCopy,
						observedAt: now,
					}
					r.appendHistoryLocked(ht)
					lagged := r.fanOutTransitionLocked(ht)
					laggedWatchers = append(laggedWatchers, lagged...)
					expiredTransitions = append(expiredTransitions, ht)
				}
			}
		}
	}
	if len(expiredTransitions) > 0 {
		r.rebuildFullSnapshotLocked()
	}
	return expiredTransitions, laggedWatchers
}

func (r *Registry) finalizePostLockNotifications(transitions []historyTransition, lagged []*registryWatcher, hooks Hooks, regID string, epoch uint64, now time.Time) {
	for _, w := range lagged {
		w.triggerLagResync(regID, epoch, w.reg.Revision(), now)
		if hooks.OnWatchLag != nil {
			wID := w.ID()
			ns := w.query.Namespace
			svc := w.query.Service
			safeInvoke(func() { hooks.OnWatchLag(wID, ns, svc, 0) })
		}
	}
	for _, ht := range transitions {
		if ht.eventType == EventExpired && hooks.OnLeaseExpired != nil && ht.current != nil {
			red := ht.current.RedactedClone()
			safeInvoke(func() { hooks.OnLeaseExpired(red) })
		}
		if hooks.OnLifecycleChange != nil {
			var prevRed, curRed *Instance
			if ht.previous != nil {
				p := ht.previous.RedactedClone()
				prevRed = &p
			}
			if ht.current != nil {
				c := ht.current.RedactedClone()
				curRed = &c
			}
			ev := LifecycleTransition{
				Reason:     ht.reason,
				Previous:   prevRed,
				Current:    curRed,
				Revision:   ht.revision,
				RegistryID: regID,
				ObservedAt: ht.observedAt,
			}
			safeInvoke(func() { hooks.OnLifecycleChange(ev) })
		}
	}
}

func (r *Registry) appendHistoryLocked(ht historyTransition) {
	maxHist := r.limits.MaxWatchHistory
	if maxHist <= 0 {
		return
	}
	if len(r.history) >= maxHist {
		// Drop oldest 25% when full to amortize slice shifts and bound memory
		drop := maxHist / 4
		if drop < 1 {
			drop = 1
		}
		copy(r.history, r.history[drop:])
		for i := len(r.history) - drop; i < len(r.history); i++ {
			r.history[i] = historyTransition{}
		}
		r.history = r.history[:len(r.history)-drop]
	}
	r.history = append(r.history, ht)
}

func (r *Registry) oldestHistoryBaseRevisionLocked() uint64 {
	if len(r.history) == 0 {
		return r.revision
	}
	firstRev := r.history[0].revision
	if firstRev > 0 {
		return firstRev - 1
	}
	return 0
}

func (r *Registry) seedWatcherMatchedKeysAtRevisionLocked(w *registryWatcher, sinceRev uint64) {
	// Reconstruct which instances matched w's filter at sinceRev by inspecting current catalog
	// and walking backward from the end of r.history down to sinceRev+1.
	stateAtRev := make(map[string]*Instance)
	for _, svcs := range r.catalog {
		for _, insts := range svcs {
			for _, rec := range insts {
				if !w.matchesScope(rec.inst.Namespace, rec.inst.Service) {
					continue
				}
				cp := rec.inst.Clone()
				key := cp.Namespace + "/" + cp.Service + "/" + cp.InstanceID
				stateAtRev[key] = &cp
			}
		}
	}
	for i := len(r.history) - 1; i >= 0; i-- {
		ht := r.history[i]
		if ht.revision <= sinceRev {
			break
		}
		if !w.matchesScope(ht.namespace, ht.service) {
			continue
		}
		key := ht.namespace + "/" + ht.service + "/" + ht.instanceID
		if ht.previous != nil {
			prevCp := ht.previous.Clone()
			stateAtRev[key] = &prevCp
		} else {
			delete(stateAtRev, key)
		}
	}
	for key, instPtr := range stateAtRev {
		if instPtr != nil && w.matchesInstance(*instPtr) {
			w.matchedKeys[key] = instPtr.Clone()
		}
	}
}

func (r *Registry) collectMatchingSnapshotLocked(w *registryWatcher) []Instance {
	var out []Instance
	for ns, svcs := range r.catalog {
		if w.query.Namespace != "*" && ns != w.query.Namespace {
			continue
		}
		for svc, insts := range svcs {
			if w.query.Service != "" && svc != w.query.Service {
				continue
			}
			for _, rec := range insts {
				if w.matchesInstance(rec.inst) {
					out = append(out, rec.inst.Clone())
				}
			}
		}
	}
	sortInstances(out)
	return out
}

func (r *Registry) fanOutTransitionLocked(ht historyTransition) []*registryWatcher {
	if len(r.watchers) == 0 {
		return nil
	}
	var lagged []*registryWatcher
	for id, w := range r.watchers {
		ev, ok := w.buildEventForTransition(ht, r.registryID, r.epoch)
		if !ok {
			continue
		}
		if w.trySend(ev) {
			r.metrics.watchEventsEmittedTotal.Add(1)
		} else {
			r.metrics.watchLagDropsTotal.Add(1)
			r.metrics.watchResyncsTotal.Add(1)
			delete(r.watchers, id)
			lagged = append(lagged, w)
		}
	}
	return lagged
}

func (r *Registry) removeWatcher(id string) {
	r.mu.Lock()
	delete(r.watchers, id)
	r.mu.Unlock()
}

// ============================================================================
// Core Mutations: Register, Renew, Update, Deregister
// ============================================================================

// Register registers a new service instance, reconciles an idempotent retry, or replaces
// an older generation / expired registration according to ConflictPolicy and ownership rules.
func (r *Registry) Register(ctx context.Context, req RegisterRequest) (RegisterResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RegisterResult{}, err
	}

	inst := req.Instance.Clone()
	if req.TTL > 0 {
		inst.TTL = req.TTL
	}
	if strings.TrimSpace(req.OwnerID) != "" {
		inst.OwnerID = strings.TrimSpace(req.OwnerID)
	}
	if req.Generation > 0 {
		inst.Generation = req.Generation
	}
	if strings.TrimSpace(req.IdempotencyKey) != "" {
		inst.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	}

	norm, err := ValidateAndNormalizeInstance(inst, r.limits)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return RegisterResult{}, err
	}
	policy := req.ConflictPolicy
	if policy == "" {
		policy = ConflictIdempotentOrReplace
	}
	switch policy {
	case ConflictIdempotentOrReplace, ConflictFail, ConflictForceReplace:
	default:
		r.metrics.rejectedValidationTotal.Add(1)
		return RegisterResult{}, newError(CodeInvalidInput, fmt.Sprintf("invalid conflict_policy %q", policy), ErrInvalidInput)
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return RegisterResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}

	now, elapsed := r.nowAndElapsed()
	expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)

	existing := r.getRecordLocked(norm.Namespace, norm.Service, norm.InstanceID)
	var replacedPrev bool
	var prevCopy *Instance

	if existing != nil && !existing.inst.Expired {
		// Active non-expired registration exists: check ownership, idempotency, and generation fencing.
		sameOwner := existing.inst.OwnerID == "" || (norm.OwnerID != "" && norm.OwnerID == existing.inst.OwnerID)
		if !sameOwner && policy != ConflictForceReplace {
			r.metrics.registrationConflictsTotal.Add(1)
			regID, epoch, rev := r.registryID, r.epoch, r.revision
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, &Error{
				Code:       CodeOwnershipConflict,
				Message:    fmt.Sprintf("instance %s/%s/%s is owned by %q, cannot be registered by %q", norm.Namespace, norm.Service, norm.InstanceID, existing.inst.OwnerID, norm.OwnerID),
				RegistryID: regID,
				Epoch:      epoch,
				Revision:   rev,
				Cause:      ErrOwnershipConflict,
			}
		}

		// Generation fencing check: never allow a lower generation to overwrite a higher generation
		if norm.Generation > 0 && norm.Generation < existing.inst.Generation && policy != ConflictForceReplace {
			r.metrics.registrationConflictsTotal.Add(1)
			r.metrics.staleLeaseRejectionsTotal.Add(1)
			regID, epoch, rev := r.registryID, r.epoch, r.revision
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, &Error{
				Code:       CodeStaleGeneration,
				Message:    fmt.Sprintf("stale generation %d < active generation %d for %s/%s/%s", norm.Generation, existing.inst.Generation, norm.Namespace, norm.Service, norm.InstanceID),
				RegistryID: regID,
				Epoch:      epoch,
				Revision:   rev,
				Cause:      ErrStaleGeneration,
			}
		}

		// Check idempotent retry reconciliation (same owner & matching IdempotencyKey or same Generation & identical spec)
		isIdempotentRetry := sameOwner && (
			(norm.IdempotencyKey != "" && norm.IdempotencyKey == existing.inst.IdempotencyKey && (norm.Generation == 0 || norm.Generation == existing.inst.Generation)) ||
				(norm.Generation > 0 && norm.Generation == existing.inst.Generation && sameInstanceSpec(norm, existing.inst)))

		if isIdempotentRetry {
			existing.inst.RenewedAt = now
			existing.inst.ExpiresAt = now.Add(norm.TTL)
			existing.inst.TTL = norm.TTL
			existing.renewedElapsed = elapsed
			r.refreshServiceSnapshotLocked(norm.Namespace, norm.Service)
			r.metrics.idempotentRegistrationsTotal.Add(1)
			res := RegisterResult{
				Instance:         existing.inst.Clone(),
				LeaseID:          existing.inst.LeaseID,
				Generation:       existing.inst.Generation,
				Revision:         existing.inst.Revision,
				RegistryID:       r.registryID,
				Epoch:            r.epoch,
				IdempotentReplay: true,
			}
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return res, nil
		}

		if policy == ConflictFail {
			r.metrics.registrationConflictsTotal.Add(1)
			regID, epoch, rev := r.registryID, r.epoch, r.revision
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, &Error{
				Code:       CodeAlreadyRegistered,
				Message:    fmt.Sprintf("instance %s/%s/%s is already registered at generation %d", norm.Namespace, norm.Service, norm.InstanceID, existing.inst.Generation),
				RegistryID: regID,
				Epoch:      epoch,
				Revision:   rev,
				Cause:      ErrAlreadyRegistered,
			}
		}

		// If caller supplied same generation with modified spec under ConflictIdempotentOrReplace, reject unless higher generation or force replace
		if norm.Generation > 0 && norm.Generation == existing.inst.Generation && policy != ConflictForceReplace {
			r.metrics.registrationConflictsTotal.Add(1)
			regID, epoch, rev := r.registryID, r.epoch, r.revision
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, &Error{
				Code:       CodeAlreadyRegistered,
				Message:    fmt.Sprintf("instance %s/%s/%s generation %d already registered with different spec; increment generation to replace", norm.Namespace, norm.Service, norm.InstanceID, existing.inst.Generation),
				RegistryID: regID,
				Epoch:      epoch,
				Revision:   rev,
				Cause:      ErrAlreadyRegistered,
			}
		}

		// Replace active registration with a strictly higher generation and a brand-new LeaseID
		prev := existing.inst.Clone()
		prevCopy = &prev
		replacedPrev = true
		if norm.Generation <= existing.inst.Generation {
			norm.Generation = existing.inst.Generation + 1
		}
		r.metrics.generationReplacementsTotal.Add(1)
	} else if existing != nil && existing.inst.Expired {
		// Replacing an expired registration: enforce monotonic generation progression
		if norm.Generation > 0 && norm.Generation <= existing.inst.Generation && policy != ConflictForceReplace {
			if norm.OwnerID != "" && existing.inst.OwnerID != "" && norm.OwnerID != existing.inst.OwnerID {
				// Different owner taking over an expired slot or stale generation
			}
			if norm.Generation < existing.inst.Generation {
				r.metrics.staleLeaseRejectionsTotal.Add(1)
				regID, epoch, rev := r.registryID, r.epoch, r.revision
				hooks := r.hooks
				r.mu.Unlock()
				r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
				return RegisterResult{}, &Error{
					Code:       CodeStaleGeneration,
					Message:    fmt.Sprintf("cannot re-register expired instance %s/%s/%s with stale generation %d (previous was %d)", norm.Namespace, norm.Service, norm.InstanceID, norm.Generation, existing.inst.Generation),
					RegistryID: regID,
					Epoch:      epoch,
					Revision:   rev,
					Cause:      ErrStaleGeneration,
				}
			}
		}
		prev := existing.inst.Clone()
		prevCopy = &prev
		replacedPrev = true
		if norm.Generation <= existing.inst.Generation {
			norm.Generation = existing.inst.Generation + 1
		}
		r.metrics.generationReplacementsTotal.Add(1)
	} else {
		// Brand-new instance: check resource saturation limits before inserting
		isNewService := r.catalog[norm.Namespace] == nil || r.catalog[norm.Namespace][norm.Service] == nil
		if isNewService && r.totalServices >= r.limits.MaxServices {
			r.metrics.rejectedOverloadTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, newError(CodeResourceExhausted,
				fmt.Sprintf("max services limit (%d) reached", r.limits.MaxServices),
				ErrResourceExhausted)
		}
		if !isNewService && len(r.catalog[norm.Namespace][norm.Service]) >= r.limits.MaxInstancesPerService {
			r.metrics.rejectedOverloadTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, newError(CodeResourceExhausted,
				fmt.Sprintf("max instances per service limit (%d) reached for %s/%s", r.limits.MaxInstancesPerService, norm.Namespace, norm.Service),
				ErrResourceExhausted)
		}
		if r.totalRecords >= r.limits.MaxTotalInstances {
			r.metrics.rejectedOverloadTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, newError(CodeResourceExhausted,
				fmt.Sprintf("max total instances limit (%d) reached", r.limits.MaxTotalInstances),
				ErrResourceExhausted)
		}
		if norm.Generation == 0 {
			norm.Generation = 1
		}
	}

	r.revision++
	norm.LeaseID = r.issueLeaseID()
	norm.Revision = r.revision
	norm.RegisteredAt = now
	norm.UpdatedAt = now
	norm.RenewedAt = now
	norm.ExpiresAt = now.Add(norm.TTL)
	norm.Expired = false
	norm.Eligible = norm.IsEligible()

	if r.store != nil {
		if err := r.store.AppendUpsert(r.registryID, r.epoch, r.revision, norm); err != nil {
			r.revision--
			r.metrics.persistenceErrorsTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RegisterResult{}, err
		}
		r.metrics.persistenceWritesTotal.Add(1)
		if r.store.ShouldCompact() {
			_ = r.store.SaveSnapshot(r.registryID, r.epoch, r.revision, r.allInstancesLocked(), now)
		}
	}

	rec := &storedInstance{
		inst:           norm.Clone(),
		renewedElapsed: elapsed,
	}
	r.putRecordLocked(rec)
	r.refreshServiceSnapshotLocked(norm.Namespace, norm.Service)
	r.metrics.registrationsTotal.Add(1)

	curCopy := norm.Clone()
	reason := "registered"
	if replacedPrev {
		reason = "replaced_generation"
	}
	ht := historyTransition{
		eventType:  EventRegistered,
		reason:     reason,
		revision:   r.revision,
		namespace:  norm.Namespace,
		service:    norm.Service,
		instanceID: norm.InstanceID,
		current:    &curCopy,
		previous:   prevCopy,
		observedAt: now,
	}
	r.appendHistoryLocked(ht)
	moreLagged := r.fanOutTransitionLocked(ht)
	lagged = append(lagged, moreLagged...)
	expiredTrans = append(expiredTrans, ht)

	res := RegisterResult{
		Instance:         norm.Clone(),
		LeaseID:          norm.LeaseID,
		Generation:       norm.Generation,
		Revision:         r.revision,
		RegistryID:       r.registryID,
		Epoch:            r.epoch,
		ReplacedPrevious: replacedPrev,
	}
	regID, epoch := r.registryID, r.epoch
	hooks := r.hooks
	logger := r.logger
	r.mu.Unlock()

	if logger != nil {
		logger.InfoContext(ctx, "discovery instance registered",
			slog.String("namespace", norm.Namespace),
			slog.String("service", norm.Service),
			slog.String("instance_id", norm.InstanceID),
			slog.Uint64("generation", norm.Generation),
			slog.Uint64("revision", res.Revision),
		)
	}
	r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
	return res, nil
}

// Renew renews the lease of an active owned registration.
// An expired lease CANNOT be revived via Renew; the caller receives ErrLeaseExpired and must re-register.
// Renew updates only lease timestamps and never overwrites Readiness, Liveness, or LifecycleState.
func (r *Registry) Renew(ctx context.Context, req RenewRequest) (RenewResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RenewResult{}, err
	}
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	ns, err := ValidateIdentifier("namespace", ns, 63)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return RenewResult{}, err
	}
	svc, err := ValidateIdentifier("service", req.Service, 127)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return RenewResult{}, err
	}
	instID, err := ValidateInstanceID(req.InstanceID)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return RenewResult{}, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return RenewResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}
	now, elapsed := r.nowAndElapsed()
	expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)

	rec := r.getRecordLocked(ns, svc, instID)
	if rec == nil {
		r.metrics.renewalFailuresTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return RenewResult{}, &Error{
			Code:       CodeNotFound,
			Message:    fmt.Sprintf("instance %s/%s/%s not found", ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrNotFound,
		}
	}

	// Verify ownership, generation, and lease token BEFORE checking expiry so a stale old process
	// receives ErrStaleGeneration / ErrStaleLease if a replacement registration is active.
	if req.OwnerID != "" && rec.inst.OwnerID != "" && req.OwnerID != rec.inst.OwnerID {
		r.metrics.renewalFailuresTotal.Add(1)
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return RenewResult{}, &Error{
			Code:       CodeOwnershipConflict,
			Message:    fmt.Sprintf("instance %s/%s/%s owned by %q, renew attempted by %q", ns, svc, instID, rec.inst.OwnerID, req.OwnerID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrOwnershipConflict,
		}
	}
	if req.Generation > 0 && req.Generation != rec.inst.Generation {
		r.metrics.renewalFailuresTotal.Add(1)
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return RenewResult{}, &Error{
			Code:       CodeStaleGeneration,
			Message:    fmt.Sprintf("renew generation %d does not match active generation %d", req.Generation, rec.inst.Generation),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrStaleGeneration,
		}
	}
	if strings.TrimSpace(req.LeaseID) == "" || req.LeaseID != rec.inst.LeaseID {
		r.metrics.renewalFailuresTotal.Add(1)
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return RenewResult{}, &Error{
			Code:       CodeStaleLease,
			Message:    fmt.Sprintf("renew lease_id %q does not match active lease for %s/%s/%s", req.LeaseID, ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrStaleLease,
		}
	}

	// Never revive an expired lease through an ordinary late renewal!
	if rec.inst.Expired || r.isRecordExpired(rec, now, elapsed) {
		r.metrics.renewalFailuresTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return RenewResult{}, &Error{
			Code:       CodeLeaseExpired,
			Message:    fmt.Sprintf("lease %q for %s/%s/%s expired at %s and cannot be renewed; re-register with a new generation", req.LeaseID, ns, svc, instID, rec.inst.ExpiresAt.Format(time.RFC3339Nano)),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrLeaseExpired,
		}
	}

	ttl := rec.inst.TTL
	if req.TTL > 0 {
		if req.TTL < r.limits.MinTTL || req.TTL > r.limits.MaxTTL {
			r.metrics.rejectedValidationTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return RenewResult{}, newError(CodeInvalidInput,
				fmt.Sprintf("ttl %s is outside allowed bounds [%s, %s]", req.TTL, r.limits.MinTTL, r.limits.MaxTTL),
				ErrInvalidInput)
		}
		ttl = req.TTL
	}

	rec.inst.TTL = ttl
	rec.inst.RenewedAt = now
	rec.inst.ExpiresAt = now.Add(ttl)
	rec.renewedElapsed = elapsed
	r.refreshServiceSnapshotLocked(ns, svc)
	r.metrics.renewalsTotal.Add(1)

	if r.store != nil {
		if err := r.store.AppendUpsert(r.registryID, r.epoch, r.revision, rec.inst); err != nil {
			r.metrics.persistenceErrorsTotal.Add(1)
		} else {
			r.metrics.persistenceWritesTotal.Add(1)
		}
	}

	res := RenewResult{
		Instance:   rec.inst.Clone(),
		LeaseID:    rec.inst.LeaseID,
		Generation: rec.inst.Generation,
		Revision:   r.revision,
		RegistryID: r.registryID,
		Epoch:      r.epoch,
	}
	regID, epoch := r.registryID, r.epoch
	hooks := r.hooks
	r.mu.Unlock()
	r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
	return res, nil
}

// Update modifies readiness, liveness, administrative lifecycle state (active/draining/withdrawn),
// weight, endpoints, or metadata of an active registration.
func (r *Registry) Update(ctx context.Context, req UpdateRequest) (UpdateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UpdateResult{}, err
	}
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	ns, err := ValidateIdentifier("namespace", ns, 63)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return UpdateResult{}, err
	}
	svc, err := ValidateIdentifier("service", req.Service, 127)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return UpdateResult{}, err
	}
	instID, err := ValidateInstanceID(req.InstanceID)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return UpdateResult{}, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return UpdateResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}
	now, elapsed := r.nowAndElapsed()
	expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)

	rec := r.getRecordLocked(ns, svc, instID)
	if rec == nil {
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return UpdateResult{}, &Error{
			Code:       CodeNotFound,
			Message:    fmt.Sprintf("instance %s/%s/%s not found", ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrNotFound,
		}
	}

	if req.OwnerID != "" && rec.inst.OwnerID != "" && req.OwnerID != rec.inst.OwnerID {
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return UpdateResult{}, &Error{
			Code:       CodeOwnershipConflict,
			Message:    fmt.Sprintf("instance %s/%s/%s owned by %q, update attempted by %q", ns, svc, instID, rec.inst.OwnerID, req.OwnerID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrOwnershipConflict,
		}
	}
	if req.Generation > 0 && req.Generation != rec.inst.Generation {
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return UpdateResult{}, &Error{
			Code:       CodeStaleGeneration,
			Message:    fmt.Sprintf("update generation %d does not match active generation %d", req.Generation, rec.inst.Generation),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrStaleGeneration,
		}
	}
	if req.LeaseID != "" && req.LeaseID != rec.inst.LeaseID {
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return UpdateResult{}, &Error{
			Code:       CodeStaleLease,
			Message:    fmt.Sprintf("update lease_id %q does not match active lease for %s/%s/%s", req.LeaseID, ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrStaleLease,
		}
	}
	if rec.inst.Expired || r.isRecordExpired(rec, now, elapsed) {
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return UpdateResult{}, &Error{
			Code:       CodeLeaseExpired,
			Message:    fmt.Sprintf("lease for %s/%s/%s has expired", ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrLeaseExpired,
		}
	}

	candidate := rec.inst.Clone()
	if req.Lifecycle != nil {
		if !(*req.Lifecycle).Valid() {
			r.metrics.rejectedValidationTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return UpdateResult{}, newError(CodeInvalidInput, fmt.Sprintf("invalid lifecycle state %q", *req.Lifecycle), ErrInvalidInput)
		}
		candidate.Lifecycle = *req.Lifecycle
	}
	if req.Readiness != nil {
		if !(*req.Readiness).Valid() {
			r.metrics.rejectedValidationTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return UpdateResult{}, newError(CodeInvalidInput, fmt.Sprintf("invalid readiness status %q", *req.Readiness), ErrInvalidInput)
		}
		candidate.Readiness = *req.Readiness
	}
	if req.Liveness != nil {
		if !(*req.Liveness).Valid() {
			r.metrics.rejectedValidationTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return UpdateResult{}, newError(CodeInvalidInput, fmt.Sprintf("invalid liveness status %q", *req.Liveness), ErrInvalidInput)
		}
		candidate.Liveness = *req.Liveness
	}
	if req.Weight != nil {
		if *req.Weight <= 0 || *req.Weight > 10000 {
			r.metrics.rejectedValidationTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return UpdateResult{}, newError(CodeInvalidInput, fmt.Sprintf("invalid weight %d", *req.Weight), ErrInvalidInput)
		}
		candidate.Weight = *req.Weight
	}
	if len(req.Endpoints) > 0 {
		candidate.Endpoints = req.Endpoints
	}
	if req.Metadata != nil {
		candidate.Metadata = *req.Metadata
	}

	norm, err := ValidateAndNormalizeInstance(candidate, r.limits)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		regID, epoch := r.registryID, r.epoch
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return UpdateResult{}, err
	}

	prevCopy := rec.inst.Clone()
	r.revision++
	norm.LeaseID = rec.inst.LeaseID
	norm.OwnerID = rec.inst.OwnerID
	norm.Generation = rec.inst.Generation
	norm.RegisteredAt = rec.inst.RegisteredAt
	norm.RenewedAt = rec.inst.RenewedAt
	norm.ExpiresAt = rec.inst.ExpiresAt
	norm.UpdatedAt = now
	norm.Revision = r.revision
	norm.Expired = false
	norm.Eligible = norm.IsEligible()

	if r.store != nil {
		if err := r.store.AppendUpsert(r.registryID, r.epoch, r.revision, norm); err != nil {
			r.revision--
			r.metrics.persistenceErrorsTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return UpdateResult{}, err
		}
		r.metrics.persistenceWritesTotal.Add(1)
	}

	rec.inst = norm.Clone()
	r.refreshServiceSnapshotLocked(ns, svc)
	r.metrics.updatesTotal.Add(1)

	evType := EventUpdated
	reason := "updated"
	if prevCopy.Lifecycle != norm.Lifecycle {
		switch norm.Lifecycle {
		case LifecycleDraining:
			evType = EventDraining
			reason = "draining"
		case LifecycleWithdrawn:
			evType = EventWithdrawn
			reason = "withdrawn"
		case LifecycleActive:
			reason = "lifecycle_active"
		}
	} else if prevCopy.Readiness != norm.Readiness {
		reason = "readiness_" + string(norm.Readiness)
	} else if prevCopy.Liveness != norm.Liveness {
		reason = "liveness_" + string(norm.Liveness)
	}

	curCopy := norm.Clone()
	ht := historyTransition{
		eventType:  evType,
		reason:     reason,
		revision:   r.revision,
		namespace:  norm.Namespace,
		service:    norm.Service,
		instanceID: norm.InstanceID,
		current:    &curCopy,
		previous:   &prevCopy,
		observedAt: now,
	}
	r.appendHistoryLocked(ht)
	moreLagged := r.fanOutTransitionLocked(ht)
	lagged = append(lagged, moreLagged...)
	expiredTrans = append(expiredTrans, ht)

	res := UpdateResult{
		Instance:   norm.Clone(),
		Revision:   r.revision,
		RegistryID: r.registryID,
		Epoch:      r.epoch,
	}
	regID, epoch := r.registryID, r.epoch
	hooks := r.hooks
	r.mu.Unlock()
	r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
	return res, nil
}

// SetReadiness is a convenience helper to update an instance's ReadinessStatus.
func (r *Registry) SetReadiness(ctx context.Context, namespace, service, instanceID, leaseID string, readiness ReadinessStatus) (UpdateResult, error) {
	return r.Update(ctx, UpdateRequest{
		Namespace:  namespace,
		Service:    service,
		InstanceID: instanceID,
		LeaseID:    leaseID,
		Readiness:  &readiness,
	})
}

// SetLifecycle is a convenience helper to transition an instance's administrative LifecycleState
// (e.g., LifecycleDraining, LifecycleWithdrawn, or LifecycleActive).
func (r *Registry) SetLifecycle(ctx context.Context, namespace, service, instanceID, leaseID string, state LifecycleState) (UpdateResult, error) {
	return r.Update(ctx, UpdateRequest{
		Namespace:  namespace,
		Service:    service,
		InstanceID: instanceID,
		LeaseID:    leaseID,
		Lifecycle:  &state,
	})
}

// Deregister removes an owned registration from the catalog.
// If LeaseID, OwnerID, or Generation is supplied and does not match the active registration,
// Deregister rejects the request with ErrStaleLease, ErrStaleGeneration, or ErrOwnershipConflict
// so a late deregistration from an old process never removes a replacement registration.
func (r *Registry) Deregister(ctx context.Context, req DeregisterRequest) (DeregisterResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DeregisterResult{}, err
	}
	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	ns, err := ValidateIdentifier("namespace", ns, 63)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return DeregisterResult{}, err
	}
	svc, err := ValidateIdentifier("service", req.Service, 127)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return DeregisterResult{}, err
	}
	instID, err := ValidateInstanceID(req.InstanceID)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		return DeregisterResult{}, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return DeregisterResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}
	now, elapsed := r.nowAndElapsed()
	expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)

	rec := r.getRecordLocked(ns, svc, instID)
	if rec == nil {
		// Idempotent success when already absent
		res := DeregisterResult{
			Removed:    false,
			Revision:   r.revision,
			RegistryID: r.registryID,
			Epoch:      r.epoch,
		}
		regID, epoch := r.registryID, r.epoch
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return res, nil
	}

	if req.OwnerID != "" && rec.inst.OwnerID != "" && req.OwnerID != rec.inst.OwnerID {
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return DeregisterResult{}, &Error{
			Code:       CodeOwnershipConflict,
			Message:    fmt.Sprintf("instance %s/%s/%s owned by %q, deregister attempted by %q", ns, svc, instID, rec.inst.OwnerID, req.OwnerID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrOwnershipConflict,
		}
	}
	if req.Generation > 0 && req.Generation != rec.inst.Generation {
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return DeregisterResult{}, &Error{
			Code:       CodeStaleGeneration,
			Message:    fmt.Sprintf("deregister generation %d does not match active generation %d", req.Generation, rec.inst.Generation),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrStaleGeneration,
		}
	}
	if req.LeaseID != "" && req.LeaseID != rec.inst.LeaseID {
		r.metrics.staleLeaseRejectionsTotal.Add(1)
		regID, epoch, rev := r.registryID, r.epoch, r.revision
		hooks := r.hooks
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
		return DeregisterResult{}, &Error{
			Code:       CodeStaleLease,
			Message:    fmt.Sprintf("deregister lease_id %q does not match active lease for %s/%s/%s", req.LeaseID, ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrStaleLease,
		}
	}

	prevCopy := rec.inst.Clone()
	r.revision++
	if r.store != nil {
		if err := r.store.AppendDelete(r.registryID, r.epoch, r.revision, ns, svc, instID); err != nil {
			r.revision--
			r.metrics.persistenceErrorsTotal.Add(1)
			regID, epoch := r.registryID, r.epoch
			hooks := r.hooks
			r.mu.Unlock()
			r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
			return DeregisterResult{}, err
		}
		r.metrics.persistenceWritesTotal.Add(1)
	}

	r.deleteRecordLocked(ns, svc, instID)
	r.refreshServiceSnapshotLocked(ns, svc)
	r.metrics.deregistrationsTotal.Add(1)

	ht := historyTransition{
		eventType:  EventDeregistered,
		reason:     "deregistered",
		revision:   r.revision,
		namespace:  ns,
		service:    svc,
		instanceID: instID,
		current:    nil,
		previous:   &prevCopy,
		observedAt: now,
	}
	r.appendHistoryLocked(ht)
	moreLagged := r.fanOutTransitionLocked(ht)
	lagged = append(lagged, moreLagged...)
	expiredTrans = append(expiredTrans, ht)

	res := DeregisterResult{
		Removed:    true,
		Revision:   r.revision,
		RegistryID: r.registryID,
		Epoch:      r.epoch,
	}
	regID, epoch := r.registryID, r.epoch
	hooks := r.hooks
	r.mu.Unlock()
	r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
	return res, nil
}

// ============================================================================
// Resolution, Inspection & Listing
// ============================================================================

// Resolve resolves service instances matching query.
// By default (query.IncludeIneligible == false), only eligible instances
// (!Expired && LifecycleActive && ReadinessReady && LivenessHealthy) are returned.
// If no matching instances exist, Resolve returns a valid ResolveResult (with Revision,
// RegistryID, and Freshness populated) alongside ErrNoEligibleEndpoints.
func (r *Registry) Resolve(ctx context.Context, query ResolveQuery) (ResolveResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ResolveResult{}, err
	}
	started := time.Now()
	r.metrics.resolveRequestsTotal.Add(1)

	ns := strings.TrimSpace(query.Namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	ns, err := ValidateIdentifier("namespace", ns, 63)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		r.metrics.resolveErrorsTotal.Add(1)
		return ResolveResult{}, err
	}
	svc, err := ValidateIdentifier("service", query.Service, 127)
	if err != nil {
		r.metrics.rejectedValidationTotal.Add(1)
		r.metrics.resolveErrorsTotal.Add(1)
		return ResolveResult{}, err
	}

	limit := query.Limit
	if limit <= 0 || limit > r.limits.MaxPageSize {
		limit = r.limits.MaxPageSize
	}
	cursor := strings.TrimSpace(query.Cursor)

	snap := r.snap.Load()
	now, elapsed := r.nowAndElapsed()
	var nowTick int64
	if r.customClock {
		nowTick = now.UnixNano()
	} else {
		nowTick = int64(elapsed)
	}
	if snap == nil || (!snap.closed && nowTick >= snap.earliestExpiryNano) {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			r.metrics.resolveErrorsTotal.Add(1)
			return ResolveResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
		}
		now, elapsed = r.nowAndElapsed()
		expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)
		if len(expiredTrans) == 0 {
			r.rebuildFullSnapshotLocked()
		}
		snap = r.snap.Load()
		hooks := r.hooks
		regID := r.registryID
		epoch := r.epoch
		r.mu.Unlock()
		r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
	}
	if snap.closed {
		r.metrics.resolveErrorsTotal.Add(1)
		return ResolveResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}

	var matching []Instance
	totalEligible := 0
	if svcs := snap.byNamespace[ns]; svcs != nil {
		if svcSnap := svcs[svc]; svcSnap != nil {
			totalEligible = svcSnap.totalEligible
			matching = make([]Instance, 0, len(svcSnap.instances))
			for i := range svcSnap.instances {
				inst := svcSnap.instances[i]
				if !query.IncludeIneligible && !inst.Eligible {
					continue
				}
				if !matchesResolveQuery(inst, query) {
					continue
				}
				cp := inst.Clone()
				// If caller filtered by Protocol or EndpointName, filter the returned Endpoints slice to matching ones
				if query.Protocol != "" || query.EndpointName != "" {
					cp.Endpoints = filterEndpoints(cp.Endpoints, query.Protocol, query.EndpointName)
				}
				matching = append(matching, cp)
			}
		}
	}
	rev := snap.revision
	regID := snap.registryID
	epoch := snap.epoch
	hooks := snap.hooks

	totalMatching := len(matching)

	// Apply cursor pagination
	if cursor != "" {
		idx := sort.Search(len(matching), func(i int) bool {
			return matching[i].InstanceID > cursor
		})
		if idx < len(matching) {
			matching = matching[idx:]
		} else {
			matching = nil
		}
	}
	hasMore := false
	nextCursor := ""
	if len(matching) > limit {
		hasMore = true
		nextCursor = matching[limit-1].InstanceID
		matching = matching[:limit]
	}

	res := ResolveResult{
		Namespace:     ns,
		Service:       svc,
		Instances:     matching,
		TotalMatching: totalMatching,
		TotalEligible: totalEligible,
		NextCursor:    nextCursor,
		HasMore:       hasMore,
		Revision:      rev,
		RegistryID:    regID,
		Epoch:         epoch,
		Freshness: FreshnessInfo{
			Source:     SourceAuthoritative,
			ObservedAt: now,
			Stale:      false,
		},
	}

	latency := time.Since(started)
	r.metrics.recordResolveLatency(latency)

	var retErr error
	if len(matching) == 0 {
		r.metrics.resolveEmptyTotal.Add(1)
		retErr = &Error{
			Code:       CodeNoEligibleEndpoints,
			Message:    fmt.Sprintf("no eligible endpoints for service %s/%s", ns, svc),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrNoEligibleEndpoints,
		}
	}
	if hooks.OnResolve != nil {
		safeInvoke(func() { hooks.OnResolve(ns, svc, len(matching), latency, retErr) })
	}
	return res, retErr
}

// Get retrieves a single Instance record by (namespace, service, instanceID), including
// draining, unready, withdrawn, or expired records for diagnostic inspection.
func (r *Registry) Get(ctx context.Context, namespace, service, instanceID string) (Instance, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Instance{}, err
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	ns, err := ValidateIdentifier("namespace", ns, 63)
	if err != nil {
		return Instance{}, err
	}
	svc, err := ValidateIdentifier("service", service, 127)
	if err != nil {
		return Instance{}, err
	}
	instID, err := ValidateInstanceID(instanceID)
	if err != nil {
		return Instance{}, err
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return Instance{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}
	now, elapsed := r.nowAndElapsed()
	expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)
	rec := r.getRecordLocked(ns, svc, instID)
	var out Instance
	found := false
	if rec != nil {
		out = rec.inst.Clone()
		found = true
	}
	regID, epoch, rev := r.registryID, r.epoch, r.revision
	hooks := r.hooks
	r.mu.Unlock()

	r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)
	if !found {
		return Instance{}, &Error{
			Code:       CodeNotFound,
			Message:    fmt.Sprintf("instance %s/%s/%s not found", ns, svc, instID),
			RegistryID: regID,
			Epoch:      epoch,
			Revision:   rev,
			Cause:      ErrNotFound,
		}
	}
	return out, nil
}

// ListServices returns a deterministically ordered, paginated summary of services in the catalog.
func (r *Registry) ListServices(ctx context.Context, query ListServicesQuery) (ListServicesResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ListServicesResult{}, err
	}
	targetNS := strings.TrimSpace(query.Namespace)
	if targetNS != "" && targetNS != "*" {
		var err error
		targetNS, err = ValidateIdentifier("namespace", targetNS, 63)
		if err != nil {
			return ListServicesResult{}, err
		}
	}
	limit := query.Limit
	if limit <= 0 || limit > r.limits.MaxPageSize {
		limit = r.limits.MaxPageSize
	}
	cursor := strings.TrimSpace(query.Cursor)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ListServicesResult{}, newError(CodeClosed, "registry is closed", ErrClosed)
	}
	now, elapsed := r.nowAndElapsed()
	expiredTrans, lagged := r.sweepExpiredWithNotificationsLocked(now, elapsed)

	var summaries []ServiceSummary
	for ns, svcs := range r.catalog {
		if targetNS != "" && targetNS != "*" && ns != targetNS {
			continue
		}
		for svc, insts := range svcs {
			sum := ServiceSummary{
				Namespace: ns,
				Service:   svc,
			}
			verSet := make(map[string]struct{})
			zoneSet := make(map[string]struct{})
			for _, rec := range insts {
				sum.TotalInstances++
				if rec.inst.Eligible {
					sum.EligibleInstances++
				}
				if rec.inst.Lifecycle == LifecycleDraining {
					sum.DrainingInstances++
				}
				if rec.inst.Readiness != ReadinessReady {
					sum.UnreadyInstances++
				}
				if rec.inst.Version != "" {
					verSet[rec.inst.Version] = struct{}{}
				}
				if rec.inst.Zone != "" {
					zoneSet[rec.inst.Zone] = struct{}{}
				}
			}
			if !query.IncludeIneligible && sum.EligibleInstances == 0 {
				continue
			}
			for v := range verSet {
				sum.Versions = append(sum.Versions, v)
			}
			sort.Strings(sum.Versions)
			for z := range zoneSet {
				sum.Zones = append(sum.Zones, z)
			}
			sort.Strings(sum.Zones)
			summaries = append(summaries, sum)
		}
	}
	rev, regID, epoch := r.revision, r.registryID, r.epoch
	hooks := r.hooks
	r.mu.Unlock()

	r.finalizePostLockNotifications(expiredTrans, lagged, hooks, regID, epoch, now)

	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].Namespace != summaries[j].Namespace {
			return summaries[i].Namespace < summaries[j].Namespace
		}
		return summaries[i].Service < summaries[j].Service
	})

	if cursor != "" {
		idx := sort.Search(len(summaries), func(i int) bool {
			key := summaries[i].Namespace + "/" + summaries[i].Service
			return key > cursor
		})
		if idx < len(summaries) {
			summaries = summaries[idx:]
		} else {
			summaries = nil
		}
	}
	hasMore := false
	nextCursor := ""
	if len(summaries) > limit {
		hasMore = true
		last := summaries[limit-1]
		nextCursor = last.Namespace + "/" + last.Service
		summaries = summaries[:limit]
	}

	return ListServicesResult{
		Services:   summaries,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Revision:   rev,
		RegistryID: regID,
		Epoch:      epoch,
	}, nil
}

// MetricsSnapshot returns a point-in-time snapshot of Registry gauges and counters.
func (r *Registry) MetricsSnapshot() MetricsSnapshot {
	r.mu.RLock()
	activeSvcs := r.totalServices
	activeInsts := r.totalRecords
	eligible := 0
	draining := 0
	unready := 0
	withdrawn := 0
	expired := 0
	for _, svcs := range r.catalog {
		for _, insts := range svcs {
			for _, rec := range insts {
				if rec.inst.Expired {
					expired++
				} else if rec.inst.Eligible {
					eligible++
				}
				if rec.inst.Lifecycle == LifecycleDraining {
					draining++
				} else if rec.inst.Lifecycle == LifecycleWithdrawn {
					withdrawn++
				}
				if rec.inst.Readiness != ReadinessReady {
					unready++
				}
			}
		}
	}
	watchers := len(r.watchers)
	histLen := len(r.history)
	regID := r.registryID
	epoch := r.epoch
	rev := r.revision
	r.mu.RUnlock()

	return MetricsSnapshot{
		RegistryID:                   regID,
		Epoch:                        epoch,
		Revision:                     rev,
		ActiveServices:               activeSvcs,
		ActiveInstances:              activeInsts,
		EligibleInstances:            eligible,
		DrainingInstances:            draining,
		UnreadyInstances:             unready,
		WithdrawnInstances:           withdrawn,
		ExpiredInstances:             expired,
		ActiveWatchers:               watchers,
		RetainedWatchEvents:          histLen,
		RegistrationsTotal:           r.metrics.registrationsTotal.Load(),
		IdempotentRegistrationsTotal: r.metrics.idempotentRegistrationsTotal.Load(),
		RegistrationConflictsTotal:   r.metrics.registrationConflictsTotal.Load(),
		GenerationReplacementsTotal:  r.metrics.generationReplacementsTotal.Load(),
		RenewalsTotal:                r.metrics.renewalsTotal.Load(),
		RenewalFailuresTotal:         r.metrics.renewalFailuresTotal.Load(),
		StaleLeaseRejectionsTotal:    r.metrics.staleLeaseRejectionsTotal.Load(),
		UpdatesTotal:                 r.metrics.updatesTotal.Load(),
		DeregistrationsTotal:         r.metrics.deregistrationsTotal.Load(),
		ExpiriesTotal:                r.metrics.expiriesTotal.Load(),
		ResolveRequestsTotal:         r.metrics.resolveRequestsTotal.Load(),
		ResolveEmptyTotal:            r.metrics.resolveEmptyTotal.Load(),
		ResolveErrorsTotal:           r.metrics.resolveErrorsTotal.Load(),
		ResolveLatencyMicrosTotal:    r.metrics.resolveLatencyMicrosTotal.Load(),
		ResolveLatencyMaxMicros:      r.metrics.resolveLatencyMaxMicros.Load(),
		WatchSubscriptionsTotal:      r.metrics.watchSubscriptionsTotal.Load(),
		WatchEventsEmittedTotal:      r.metrics.watchEventsEmittedTotal.Load(),
		WatchLagDropsTotal:           r.metrics.watchLagDropsTotal.Load(),
		WatchResyncsTotal:            r.metrics.watchResyncsTotal.Load(),
		AuthFailuresTotal:            r.metrics.authFailuresTotal.Load(),
		AuthzDenialsTotal:            r.metrics.authzDenialsTotal.Load(),
		RejectedOverloadTotal:        r.metrics.rejectedOverloadTotal.Load(),
		RejectedValidationTotal:      r.metrics.rejectedValidationTotal.Load(),
		ProbesTotal:                  r.metrics.probesTotal.Load(),
		ProbeFailuresTotal:           r.metrics.probeFailuresTotal.Load(),
		ProbeBlockedSSRFTotal:        r.metrics.probeBlockedSSRFTotal.Load(),
		PersistenceWritesTotal:       r.metrics.persistenceWritesTotal.Load(),
		PersistenceErrorsTotal:       r.metrics.persistenceErrorsTotal.Load(),
		PersistenceRecoveriesTotal:   r.metrics.persistenceRecoveriesTotal.Load(),
	}
}

// Shutdown cleanly stops the background reaper (if started), closes all active watchers,
// flushes and closes the optional FileStore, and marks the Registry closed.
// It is idempotent and respects ctx's deadline.
func (r *Registry) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.publishClosedSnapshotLocked()
	reaperStop := r.reaperStop
	r.reaperStop = nil

	watchers := make([]*registryWatcher, 0, len(r.watchers))
	for id, w := range r.watchers {
		watchers = append(watchers, w)
		delete(r.watchers, id)
	}
	store := r.store
	now, _ := r.nowAndElapsed()
	var snapInstances []Instance
	if store != nil {
		snapInstances = r.allInstancesLocked()
	}
	regID, epoch, rev := r.registryID, r.epoch, r.revision
	r.mu.Unlock()

	if reaperStop != nil {
		reaperStop()
	}
	for _, w := range watchers {
		_ = w.closeWithErr(ErrClosed)
	}

	var storeErr error
	if store != nil {
		_ = store.SaveSnapshot(regID, epoch, rev, snapInstances, now)
		storeErr = store.Close()
	}

	done := make(chan struct{})
	go func() {
		r.reaperWg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return storeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close cleanly shuts down the Registry using a background context.
func (r *Registry) Close() error {
	return r.Shutdown(context.Background())
}

func (r *Registry) allInstancesLocked() []Instance {
	var out []Instance
	for _, svcs := range r.catalog {
		for _, insts := range svcs {
			for _, rec := range insts {
				out = append(out, rec.inst.Clone())
			}
		}
	}
	sortInstances(out)
	return out
}

func matchesResolveQuery(inst Instance, q ResolveQuery) bool {
	if q.Version != "" && inst.Version != q.Version {
		return false
	}
	if q.Zone != "" && !strings.EqualFold(inst.Zone, q.Zone) {
		return false
	}
	if q.Region != "" && !strings.EqualFold(inst.Region, q.Region) {
		return false
	}
	for _, reqKey := range q.RequiredMetaKeys {
		if inst.Metadata == nil {
			return false
		}
		if _, ok := inst.Metadata[reqKey]; !ok {
			return false
		}
	}
	for k, v := range q.Metadata {
		if inst.Metadata == nil || inst.Metadata[k] != v {
			return false
		}
	}
	if q.Protocol != "" || q.EndpointName != "" {
		if len(filterEndpoints(inst.Endpoints, q.Protocol, q.EndpointName)) == 0 {
			return false
		}
	}
	return true
}

func filterEndpoints(eps []Endpoint, protocol, name string) []Endpoint {
	p := strings.ToLower(strings.TrimSpace(protocol))
	n := strings.ToLower(strings.TrimSpace(name))
	var out []Endpoint
	for _, ep := range eps {
		if p != "" && ep.Protocol != p {
			continue
		}
		if n != "" && ep.Name != n {
			continue
		}
		out = append(out, ep.Clone())
	}
	return out
}

func sortInstances(list []Instance) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Namespace != list[j].Namespace {
			return list[i].Namespace < list[j].Namespace
		}
		if list[i].Service != list[j].Service {
			return list[i].Service < list[j].Service
		}
		return list[i].InstanceID < list[j].InstanceID
	})
}

func sameInstanceSpec(a, b Instance) bool {
	if a.Namespace != b.Namespace || a.Service != b.Service || a.InstanceID != b.InstanceID ||
		a.Version != b.Version || a.Zone != b.Zone || a.Region != b.Region || a.Weight != b.Weight ||
		a.Lifecycle != b.Lifecycle || a.Readiness != b.Readiness || a.Liveness != b.Liveness ||
		len(a.Endpoints) != len(b.Endpoints) || len(a.Metadata) != len(b.Metadata) {
		return false
	}
	for i := range a.Endpoints {
		if a.Endpoints[i].Name != b.Endpoints[i].Name ||
			a.Endpoints[i].Protocol != b.Endpoints[i].Protocol ||
			a.Endpoints[i].Address != b.Endpoints[i].Address ||
			a.Endpoints[i].Weight != b.Endpoints[i].Weight {
			return false
		}
	}
	for k, v := range a.Metadata {
		if b.Metadata[k] != v {
			return false
		}
	}
	return true
}

func randomHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("reg-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
