package discovery

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func newManualClock(t0 time.Time) *manualClock {
	return &manualClock{now: t0.UTC()}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

func testInstance(ns, svc, id, addr string) Instance {
	return Instance{
		Namespace:  ns,
		Service:    svc,
		InstanceID: id,
		Version:    "v1.0.0",
		Zone:       "us-east-1a",
		Region:     "us-east-1",
		Weight:     100,
		Endpoints: []Endpoint{
			{
				Name:     "http",
				Protocol: "http",
				Address:  addr,
				Weight:   100,
				Metadata: map[string]string{"tls": "false"},
			},
		},
		Metadata: map[string]string{
			"tier": "backend",
			"env":  "prod",
		},
	}
}

// 1. Test Registration Precision, Normalization, Caller-Safe Clones, Ownership,
// Generation Fencing, Stale Heartbeats, Late Deregistration, and Ambiguous Retries.
func TestRegistrationOwnershipGenerationFencingAndIdempotency(t *testing.T) {
	ctx := context.Background()
	clk := newManualClock(time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC))
	reg, err := NewRegistry(RegistryConfig{
		RegistryID: "reg-test-01",
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Shutdown(ctx)

	// A. Reject unspecified wildcard listener address (0.0.0.0 / ::) as advertised endpoint
	badWildcard := testInstance("prod", "orders", "ord-1", "http://0.0.0.0:8080")
	if _, err := reg.Register(ctx, RegisterRequest{Instance: badWildcard}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for 0.0.0.0 advertised address, got %v", err)
	}

	// B. Reject sensitive metadata keys by default
	badSecretMeta := testInstance("prod", "orders", "ord-1", "http://10.0.1.10:8080")
	badSecretMeta.Metadata["db_password"] = "hunter2"
	if _, err := reg.Register(ctx, RegisterRequest{Instance: badSecretMeta}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for sensitive metadata key, got %v", err)
	}

	// C. Initial registration by process A (owner-A, generation 1, idempotency key "req-1")
	inst1 := testInstance("PROD", "Orders", "ord-1", "http://10.0.1.10:8080/")
	res1, err := reg.Register(ctx, RegisterRequest{
		Instance:       inst1,
		TTL:            10 * time.Second,
		OwnerID:        "owner-A",
		Generation:     1,
		IdempotencyKey: "req-1",
	})
	if err != nil {
		t.Fatalf("Register gen 1: %v", err)
	}
	if res1.Instance.Namespace != "prod" || res1.Instance.Service != "orders" {
		t.Fatalf("expected normalized namespace/service prod/orders, got %s/%s", res1.Instance.Namespace, res1.Instance.Service)
	}
	if res1.Instance.Addr() != "http://10.0.1.10:8080" {
		t.Fatalf("expected normalized address without trailing slash, got %q", res1.Instance.Addr())
	}
	if res1.Generation != 1 || res1.LeaseID == "" || res1.IdempotentReplay {
		t.Fatalf("unexpected initial register result: %+v", res1)
	}

	// D. Caller-safe deep copy verification: mutating returned Instance, Endpoints, or Metadata
	// must NEVER mutate internal registry state.
	res1.Instance.Metadata["tier"] = "MUTATED"
	res1.Instance.Endpoints[0].Address = "http://99.99.99.99:9999"
	res1.Instance.Endpoints[0].Metadata["tls"] = "MUTATED"

	resolved, err := reg.Resolve(ctx, ResolveQuery{Namespace: "prod", Service: "orders"})
	if err != nil || len(resolved.Instances) != 1 {
		t.Fatalf("Resolve after caller mutation: err=%v count=%d", err, len(resolved.Instances))
	}
	if resolved.Instances[0].Metadata["tier"] != "backend" ||
		resolved.Instances[0].Endpoints[0].Address != "http://10.0.1.10:8080" ||
		resolved.Instances[0].Endpoints[0].Metadata["tls"] != "false" {
		t.Fatalf("internal registry state was mutated by caller: %+v", resolved.Instances[0])
	}
	// Mutating ResolveResult slice/maps must also not affect subsequent resolves
	resolved.Instances[0].Metadata["tier"] = "MUTATED_AGAIN"
	gotInst, err := reg.Get(ctx, "prod", "orders", "ord-1")
	if err != nil || gotInst.Metadata["tier"] != "backend" {
		t.Fatalf("Get after ResolveResult mutation: err=%v meta=%v", err, gotInst.Metadata)
	}

	// E. Ambiguous timeout retry: repeating Register with same OwnerID, Generation 1, and IdempotencyKey
	// refreshes the lease and returns IdempotentReplay=true with the SAME LeaseID and Revision!
	clk.Advance(3 * time.Second)
	retryRes, err := reg.Register(ctx, RegisterRequest{
		Instance:       inst1,
		TTL:            10 * time.Second,
		OwnerID:        "owner-A",
		Generation:     1,
		IdempotencyKey: "req-1",
	})
	if err != nil {
		t.Fatalf("Idempotent retry failed: %v", err)
	}
	if !retryRes.IdempotentReplay || retryRes.LeaseID != res1.LeaseID || retryRes.Revision != res1.Revision {
		t.Fatalf("expected idempotent replay with same LeaseID and Revision, got %+v vs %+v", retryRes, res1)
	}

	// F. Ownership conflict: a different owner ("owner-B") attempting to register/overwrite active "ord-1"
	_, err = reg.Register(ctx, RegisterRequest{
		Instance:   inst1,
		TTL:        10 * time.Second,
		OwnerID:    "owner-B",
		Generation: 2,
	})
	if !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("expected ErrOwnershipConflict from owner-B, got %v", err)
	}

	// G. ConflictFail policy rejects duplicate registration when spec/key differs
	_, err = reg.Register(ctx, RegisterRequest{
		Instance:       inst1,
		TTL:            10 * time.Second,
		OwnerID:        "owner-A",
		Generation:     2,
		IdempotencyKey: "req-2",
		ConflictPolicy: ConflictFail,
	})
	if !errors.Is(err, ErrAlreadyRegistered) {
		t.Fatalf("expected ErrAlreadyRegistered with ConflictFail, got %v", err)
	}

	// H. Replacement registration by newer generation (Generation 2 from owner-A)
	inst2 := testInstance("prod", "orders", "ord-1", "http://10.0.1.11:8080")
	res2, err := reg.Register(ctx, RegisterRequest{
		Instance:   inst2,
		TTL:        10 * time.Second,
		OwnerID:    "owner-A",
		Generation: 2,
	})
	if err != nil {
		t.Fatalf("Register gen 2 replacement: %v", err)
	}
	if !res2.ReplacedPrevious || res2.Generation != 2 || res2.LeaseID == res1.LeaseID {
		t.Fatalf("expected generation 2 with new LeaseID, got %+v", res2)
	}

	// I. Delayed operations from old process (Generation 1 / old LeaseID) MUST be rejected
	// and MUST NOT modify or remove the replacement registration!
	// 1. Delayed re-register from generation 1
	if _, err := reg.Register(ctx, RegisterRequest{
		Instance:   inst1,
		OwnerID:    "owner-A",
		Generation: 1,
	}); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("expected ErrStaleGeneration on delayed register gen 1, got %v", err)
	}
	// 2. Delayed heartbeat/renew with old LeaseID or Generation 1
	if _, err := reg.Renew(ctx, RenewRequest{
		Namespace:  "prod",
		Service:    "orders",
		InstanceID: "ord-1",
		LeaseID:    res1.LeaseID,
		OwnerID:    "owner-A",
		Generation: 1,
	}); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("expected ErrStaleGeneration on delayed renew gen 1, got %v", err)
	}
	if _, err := reg.Renew(ctx, RenewRequest{
		Namespace:  "prod",
		Service:    "orders",
		InstanceID: "ord-1",
		LeaseID:    res1.LeaseID,
		OwnerID:    "owner-A",
	}); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("expected ErrStaleLease on delayed renew old leaseID, got %v", err)
	}
	// 3. Delayed update from old process
	unready := ReadinessUnready
	if _, err := reg.Update(ctx, UpdateRequest{
		Namespace:  "prod",
		Service:    "orders",
		InstanceID: "ord-1",
		LeaseID:    res1.LeaseID,
		Generation: 1,
		Readiness:  &unready,
	}); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("expected ErrStaleGeneration on delayed update gen 1, got %v", err)
	}
	// 4. Late deregistration from old process (Generation 1 / old LeaseID)
	if _, err := reg.Deregister(ctx, DeregisterRequest{
		Namespace:  "prod",
		Service:    "orders",
		InstanceID: "ord-1",
		LeaseID:    res1.LeaseID,
		OwnerID:    "owner-A",
		Generation: 1,
	}); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("expected ErrStaleGeneration on late deregister gen 1, got %v", err)
	}
	if _, err := reg.Deregister(ctx, DeregisterRequest{
		Namespace:  "prod",
		Service:    "orders",
		InstanceID: "ord-1",
		LeaseID:    res1.LeaseID,
		OwnerID:    "owner-A",
	}); !errors.Is(err, ErrStaleLease) {
		t.Fatalf("expected ErrStaleLease on late deregister old leaseID, got %v", err)
	}

	// Verify Generation 2 replacement is still intact and eligible!
	cur, err := reg.Resolve(ctx, ResolveQuery{Namespace: "prod", Service: "orders"})
	if err != nil || len(cur.Instances) != 1 || cur.Instances[0].Generation != 2 || cur.Instances[0].Addr() != "http://10.0.1.11:8080" {
		t.Fatalf("replacement registration corrupted after old-process requests: err=%v res=%+v", err, cur)
	}
}

// 2. Test Leases, Expiry Boundaries, No Revival via Late Renewal, and Orthogonal Lifecycle/Readiness/Draining.
func TestLeasesExpiryReadinessDrainingAndLifecycle(t *testing.T) {
	ctx := context.Background()
	clk := newManualClock(time.Date(2026, 11, 5, 13, 0, 0, 0, time.UTC))

	var expiredEvents []Instance
	var transitions []LifecycleTransition
	var hookMu sync.Mutex

	reg, err := NewRegistry(RegistryConfig{
		Clock: clk.Now,
		Hooks: Hooks{
			OnLeaseExpired: func(inst Instance) {
				hookMu.Lock()
				expiredEvents = append(expiredEvents, inst)
				hookMu.Unlock()
			},
			OnLifecycleChange: func(ev LifecycleTransition) {
				hookMu.Lock()
				transitions = append(transitions, ev)
				hookMu.Unlock()
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Shutdown(ctx)

	// Register instance with InitialReadiness = ReadinessUnready (warming up)
	inst := testInstance("default", "payments", "pay-1", "http://10.0.2.10:8080")
	inst.Readiness = ReadinessUnready
	regRes, err := reg.Register(ctx, RegisterRequest{
		Instance: inst,
		TTL:      10 * time.Second,
		OwnerID:  "pay-worker-1",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	// Because Readiness == ReadinessUnready, it must NOT be returned as an eligible endpoint
	res, err := reg.Resolve(ctx, ResolveQuery{Service: "payments"})
	if !errors.Is(err, ErrNoEligibleEndpoints) || len(res.Instances) != 0 {
		t.Fatalf("expected ErrNoEligibleEndpoints while unready, got err=%v count=%d", err, len(res.Instances))
	}

	// Renewing the lease while unready MUST NOT automatically mark the endpoint Ready!
	clk.Advance(4 * time.Second)
	renewRes, err := reg.Renew(ctx, RenewRequest{
		Service:    "payments",
		InstanceID: "pay-1",
		LeaseID:    regRes.LeaseID,
		OwnerID:    "pay-worker-1",
	})
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewRes.Instance.Readiness != ReadinessUnready || renewRes.Instance.Eligible {
		t.Fatalf("Renew must not flip ReadinessUnready to Ready: %+v", renewRes.Instance)
	}

	// Explicitly report ReadinessReady -> now eligible!
	if _, err := reg.SetReadiness(ctx, "default", "payments", "pay-1", regRes.LeaseID, ReadinessReady); err != nil {
		t.Fatalf("SetReadiness Ready: %v", err)
	}
	res, err = reg.Resolve(ctx, ResolveQuery{Service: "payments"})
	if err != nil || len(res.Instances) != 1 || !res.Instances[0].Eligible {
		t.Fatalf("expected 1 eligible endpoint after ReadinessReady, got err=%v res=%+v", err, res)
	}

	// Transition to LifecycleDraining -> immediately ineligible for normal resolution,
	// but visible via IncludeIneligible=true for diagnostic / in-flight connection tracking!
	if _, err := reg.SetLifecycle(ctx, "default", "payments", "pay-1", regRes.LeaseID, LifecycleDraining); err != nil {
		t.Fatalf("SetLifecycle Draining: %v", err)
	}
	if _, err := reg.Resolve(ctx, ResolveQuery{Service: "payments"}); !errors.Is(err, ErrNoEligibleEndpoints) {
		t.Fatalf("expected draining endpoint to be excluded from normal Resolve, got %v", err)
	}
	diagRes, err := reg.Resolve(ctx, ResolveQuery{Service: "payments", IncludeIneligible: true})
	if err != nil || len(diagRes.Instances) != 1 || diagRes.Instances[0].Lifecycle != LifecycleDraining || diagRes.Instances[0].Readiness != ReadinessReady {
		t.Fatalf("expected draining instance visible in diagnostic Resolve with preserved ReadinessReady, got err=%v res=%+v", err, diagRes)
	}

	// Transition to LifecycleWithdrawn and back to LifecycleActive
	if _, err := reg.SetLifecycle(ctx, "default", "payments", "pay-1", regRes.LeaseID, LifecycleWithdrawn); err != nil {
		t.Fatalf("SetLifecycle Withdrawn: %v", err)
	}
	if _, err := reg.SetLifecycle(ctx, "default", "payments", "pay-1", regRes.LeaseID, LifecycleActive); err != nil {
		t.Fatalf("SetLifecycle Active: %v", err)
	}
	res, err = reg.Resolve(ctx, ResolveQuery{Service: "payments"})
	if err != nil || len(res.Instances) != 1 {
		t.Fatalf("expected endpoint eligible again after LifecycleActive, got err=%v", err)
	}

	// Advance clock past lease TTL (10s from last renew) WITHOUT running a background reaper yet
	clk.Advance(10 * time.Second)

	// Late renewal on an expired lease MUST fail with ErrLeaseExpired and NEVER revive the lease!
	_, err = reg.Renew(ctx, RenewRequest{
		Service:    "payments",
		InstanceID: "pay-1",
		LeaseID:    regRes.LeaseID,
		OwnerID:    "pay-worker-1",
	})
	if !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("expected ErrLeaseExpired on late renewal, got %v", err)
	}

	// Normal resolve must not return the expired instance
	if _, err := reg.Resolve(ctx, ResolveQuery{Service: "payments"}); !errors.Is(err, ErrNoEligibleEndpoints) {
		t.Fatalf("expected ErrNoEligibleEndpoints after lease expiry, got %v", err)
	}

	hookMu.Lock()
	expCount := len(expiredEvents)
	transCount := len(transitions)
	hookMu.Unlock()
	if expCount != 1 || transCount < 4 {
		t.Fatalf("expected 1 OnLeaseExpired hook and >=4 lifecycle transitions, got exp=%d trans=%d", expCount, transCount)
	}
}

// 3. Test Watch Observation: Gap-Free Snapshot + Deltas, Filtered Removals, Replay,
// History Exhaustion, Slow Consumer Eviction, and Registry Restart Resynchronization.
func TestWatchGapFreeFilteredRemovalsSlowConsumerAndResync(t *testing.T) {
	ctx := context.Background()
	clk := newManualClock(time.Date(2026, 11, 5, 14, 0, 0, 0, time.UTC))

	limits := DefaultLimits()
	limits.WatcherBufferSize = 4
	limits.MaxWatchHistory = 8

	reg, err := NewRegistry(RegistryConfig{
		RegistryID: "reg-watch-01",
		Limits:     limits,
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Shutdown(ctx)

	// Register 1 eligible instance before starting watcher
	inst1 := testInstance("default", "catalog", "cat-1", "http://10.0.3.1:8080")
	r1, err := reg.Register(ctx, RegisterRequest{Instance: inst1, OwnerID: "owner-1"})
	if err != nil {
		t.Fatalf("Register cat-1: %v", err)
	}

	// Start a filtered watcher (EligibilityOnly: true, Zone: "us-east-1a") from SinceRevision: 0
	wCtx, wCancel := context.WithCancel(ctx)
	defer wCancel()
	watcher, err := reg.Watch(wCtx, WatchQuery{
		Service:         "catalog",
		Zone:            "us-east-1a",
		EligibilityOnly: true,
	})
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	// 1. First event must be EventSnapshot at r1.Revision with cat-1
	evSnap := <-watcher.Events()
	if evSnap.Type != EventSnapshot || evSnap.Revision != r1.Revision || len(evSnap.Instances) != 1 || evSnap.Instances[0].InstanceID != "cat-1" {
		t.Fatalf("unexpected initial snapshot event: %+v", evSnap)
	}

	// 2. Register cat-2 in a different zone ("eu-west-1a") -> filtered watcher must NOT receive it
	inst2 := testInstance("default", "catalog", "cat-2", "http://10.0.3.2:8080")
	inst2.Zone = "eu-west-1a"
	if _, err := reg.Register(ctx, RegisterRequest{Instance: inst2, OwnerID: "owner-2"}); err != nil {
		t.Fatalf("Register cat-2: %v", err)
	}

	// 3. Transition cat-1 to LifecycleDraining -> filtered watcher (EligibilityOnly: true)
	// MUST receive EventRemovedFromFilter with reason "draining" so it removes cat-1 from its active pool!
	if _, err := reg.SetLifecycle(ctx, "default", "catalog", "cat-1", r1.LeaseID, LifecycleDraining); err != nil {
		t.Fatalf("SetLifecycle Draining: %v", err)
	}
	evDrain := <-watcher.Events()
	if evDrain.Type != EventRemovedFromFilter || evDrain.Reason != "draining" || evDrain.InstanceID != "cat-1" {
		t.Fatalf("expected EventRemovedFromFilter (reason=draining) for cat-1, got %+v", evDrain)
	}

	// 4. Transition cat-1 back to LifecycleActive -> filtered watcher receives EventUpdated (re-entering eligible set)
	if _, err := reg.SetLifecycle(ctx, "default", "catalog", "cat-1", r1.LeaseID, LifecycleActive); err != nil {
		t.Fatalf("SetLifecycle Active: %v", err)
	}
	evActive := <-watcher.Events()
	if evActive.Type != EventUpdated || evActive.InstanceID != "cat-1" || !evActive.Instance.Eligible {
		t.Fatalf("expected EventUpdated (eligible=true) for cat-1, got %+v", evActive)
	}

	// 5. Test cursor replay from r1.Revision
	replayWatcher, err := reg.Watch(ctx, WatchQuery{
		Service:         "catalog",
		Zone:            "us-east-1a",
		EligibilityOnly: true,
		SinceRevision:   r1.Revision,
		RegistryID:      reg.RegistryID(),
		Epoch:           reg.Epoch(),
	})
	if err != nil {
		t.Fatalf("Watch replay: %v", err)
	}
	defer replayWatcher.Close()
	repEv1 := <-replayWatcher.Events()
	repEv2 := <-replayWatcher.Events()
	if repEv1.Type != EventRemovedFromFilter || repEv2.Type != EventUpdated {
		t.Fatalf("unexpected replayed events: %+v, %+v", repEv1, repEv2)
	}

	// 6. Test slow consumer lag protection: do not read from watcher while performing > WatcherBufferSize mutations
	for i := 0; i < 10; i++ {
		w := 100 + i
		_, _ = reg.Update(ctx, UpdateRequest{
			Service:    "catalog",
			InstanceID: "cat-1",
			LeaseID:    r1.LeaseID,
			Weight:     &w,
		})
	}
	// Drain watcher channel; it must end with EventResyncRequired and ErrWatchLagged
	var sawLagResync bool
	for ev := range watcher.Events() {
		if ev.Type == EventResyncRequired && ev.Reason == "slow_consumer_lag" {
			sawLagResync = true
		}
	}
	if !sawLagResync || !errors.Is(watcher.Err(), ErrWatchLagged) {
		t.Fatalf("expected slow consumer to receive EventResyncRequired and ErrWatchLagged, saw=%v err=%v", sawLagResync, watcher.Err())
	}

	// 7. Test history exhaustion -> EventResyncRequired + ErrCursorExpired
	expiredCursorWatcher, err := reg.Watch(ctx, WatchQuery{
		Service:       "catalog",
		SinceRevision: 1, // aged out of MaxWatchHistory=8 after 14+ revisions
		RegistryID:    reg.RegistryID(),
	})
	if err != nil {
		t.Fatalf("Watch with expired cursor: %v", err)
	}
	resyncEv := <-expiredCursorWatcher.Events()
	if resyncEv.Type != EventResyncRequired || resyncEv.Reason != "cursor_expired" || !errors.Is(expiredCursorWatcher.Err(), ErrCursorExpired) {
		t.Fatalf("expected EventResyncRequired (cursor_expired) and ErrCursorExpired, got ev=%+v err=%v", resyncEv, expiredCursorWatcher.Err())
	}

	// 8. Test registry restart detection (mismatched RegistryID) -> EventResyncRequired + ErrRegistryRestarted
	restartedWatcher, err := reg.Watch(ctx, WatchQuery{
		Service:       "catalog",
		SinceRevision: reg.Revision(),
		RegistryID:    "old-registry-id-before-crash",
	})
	if err != nil {
		t.Fatalf("Watch with old RegistryID: %v", err)
	}
	restartEv := <-restartedWatcher.Events()
	if restartEv.Type != EventResyncRequired || restartEv.Reason != "registry_restarted" || !errors.Is(restartedWatcher.Err(), ErrRegistryRestarted) {
		t.Fatalf("expected EventResyncRequired (registry_restarted) and ErrRegistryRestarted, got ev=%+v err=%v", restartEv, restartedWatcher.Err())
	}
}

// 4. Test CachingResolver: Fresh Hits, Authoritative Empty vs Error, Opt-In Stale-On-Error, and Stale Expiration.
type togglableResolver struct {
	mu      sync.Mutex
	inner   Resolver
	failErr error
}

func (tr *togglableResolver) SetFail(err error) {
	tr.mu.Lock()
	tr.failErr = err
	tr.mu.Unlock()
}

func (tr *togglableResolver) Resolve(ctx context.Context, q ResolveQuery) (ResolveResult, error) {
	tr.mu.Lock()
	err := tr.failErr
	tr.mu.Unlock()
	if err != nil {
		return ResolveResult{}, err
	}
	return tr.inner.Resolve(ctx, q)
}

func TestCachingResolverFreshnessAuthoritativeEmptyAndBoundedStale(t *testing.T) {
	ctx := context.Background()
	clk := newManualClock(time.Date(2026, 11, 5, 15, 0, 0, 0, time.UTC))

	reg, _ := NewRegistry(RegistryConfig{Clock: clk.Now})
	defer reg.Shutdown(ctx)

	inst := testInstance("default", "search", "srch-1", "http://10.0.4.10:8080")
	regRes, err := reg.Register(ctx, RegisterRequest{Instance: inst, TTL: 60 * time.Second})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	upstream := &togglableResolver{inner: reg}
	cacheRes, err := NewCachingResolver(upstream, CacheConfig{
		MaxEntries:        4,
		TTL:               5 * time.Second,
		NegativeTTL:       2 * time.Second,
		AllowStaleOnError: true,
		MaxStaleTTL:       10 * time.Second,
		Clock:             clk.Now,
	})
	if err != nil {
		t.Fatalf("NewCachingResolver: %v", err)
	}

	// 1. Initial lookup -> SourceAuthoritative
	r1, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "search"})
	if err != nil || r1.Freshness.Source != SourceAuthoritative || r1.Freshness.Stale {
		t.Fatalf("expected SourceAuthoritative on cache miss, got err=%v freshness=%+v", err, r1.Freshness)
	}

	// 2. Lookup within 5s TTL -> SourceCacheFresh
	clk.Advance(2 * time.Second)
	r2, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "search"})
	if err != nil || r2.Freshness.Source != SourceCacheFresh || r2.Freshness.Stale {
		t.Fatalf("expected SourceCacheFresh on hit, got err=%v freshness=%+v", err, r2.Freshness)
	}

	// 3. Advance past 5s TTL while upstream fails with ErrAuthorityUnavailable ->
	// Because AllowStaleOnError=true and within MaxStaleTTL (10s), serves SourceCacheStale with Stale=true!
	clk.Advance(4 * time.Second) // t = +6s (1s past TTL, 9s remaining in MaxStaleTTL)
	upstream.SetFail(newError(CodeAuthorityUnavailable, "upstream connection refused", ErrAuthorityUnavailable))
	r3, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "search"})
	if err != nil || r3.Freshness.Source != SourceCacheStale || !r3.Freshness.Stale || r3.Freshness.RefreshError == "" {
		t.Fatalf("expected bounded stale fallback with SourceCacheStale, got err=%v freshness=%+v", err, r3.Freshness)
	}

	// 4. Advance past TTL + MaxStaleTTL (5s + 10s = 15s) while upstream is still down ->
	// MUST NOT keep endpoints discoverable indefinitely; must return ErrStaleDataExpired!
	clk.Advance(10 * time.Second) // t = +16s
	if _, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "search"}); !errors.Is(err, ErrStaleDataExpired) {
		t.Fatalf("expected ErrStaleDataExpired once MaxStaleTTL elapsed, got %v", err)
	}

	// 5. Recover upstream, refresh cache, then deregister instance so upstream returns authoritative empty (ErrNoEligibleEndpoints).
	// CachingResolver must NEVER serve stale cached endpoints when the authority authoritatively reports 0 eligible instances!
	upstream.SetFail(nil)
	if _, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "search"}); err != nil {
		t.Fatalf("Resolve after upstream recovery: %v", err)
	}
	if _, err := reg.Deregister(ctx, DeregisterRequest{Service: "search", InstanceID: "srch-1", LeaseID: regRes.LeaseID}); err != nil {
		t.Fatalf("Deregister: %v", err)
	}
	clk.Advance(6 * time.Second) // expire fresh cache TTL so it refreshes from upstream
	emptyRes, err := cacheRes.Resolve(ctx, ResolveQuery{Service: "search"})
	if !errors.Is(err, ErrNoEligibleEndpoints) || len(emptyRes.Instances) != 0 || emptyRes.Freshness.Stale {
		t.Fatalf("expected authoritative empty ErrNoEligibleEndpoints (not stale fallback), got err=%v res=%+v", err, emptyRes)
	}
}

// 5. Test Persistence: WAL Sync, Crash Recovery from Corrupt/Truncated WAL Tail, Epoch Increment,
// and Post-Restart Eligibility Protection (Persisted records do NOT become eligible merely because they were loaded).
func TestPersistenceWALCrashRecoveryAndRestoreEligibility(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	t0 := time.Date(2026, 11, 5, 16, 0, 0, 0, time.UTC)
	clk := newManualClock(t0)

	pCfg := DefaultPersistenceConfig(tmpDir)
	pCfg.SnapshotIntervalOps = 10
	pCfg.MarkUnreadyOnRestore = true
	pCfg.RecoveryLeaseCap = 15 * time.Second

	fs1, err := NewFileStore(pCfg)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	reg1, err := NewRegistry(RegistryConfig{
		RegistryID:  "reg-persist-01",
		Persistence: fs1,
		Clock:       clk.Now,
	})
	if err != nil {
		t.Fatalf("NewRegistry 1: %v", err)
	}

	// Register two instances: one with 60s TTL, one with 5s TTL
	instLong := testInstance("prod", "billing", "bill-1", "http://10.0.5.1:8080")
	rLong, err := reg1.Register(ctx, RegisterRequest{Instance: instLong, TTL: 60 * time.Second, OwnerID: "bill-owner"})
	if err != nil {
		t.Fatalf("Register bill-1: %v", err)
	}
	instShort := testInstance("prod", "billing", "bill-2", "http://10.0.5.2:8080")
	if _, err := reg1.Register(ctx, RegisterRequest{Instance: instShort, TTL: 5 * time.Second, OwnerID: "bill-owner"}); err != nil {
		t.Fatalf("Register bill-2: %v", err)
	}

	// Simulate an unclean crash without calling reg1.Shutdown, and append corrupt partial bytes to the tail of wal.log
	_ = fs1.Close()
	walPath := filepath.Join(tmpDir, "wal.log")
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open wal for corruption injection: %v", err)
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x00, 0x42, 0xde, 0xad, 0xbe}) // partial 7-byte broken frame
	_ = f.Close()

	// Advance clock by 6 seconds so bill-2 (5s TTL) is expired on restore, while bill-1 (60s TTL) is not expired
	clk.Advance(6 * time.Second)

	fs2, err := NewFileStore(pCfg)
	if err != nil {
		t.Fatalf("NewFileStore 2: %v", err)
	}
	reg2, err := NewRegistry(RegistryConfig{
		Persistence: fs2,
		Clock:       clk.Now,
	})
	if err != nil {
		t.Fatalf("NewRegistry 2 recovery: %v", err)
	}
	defer reg2.Shutdown(ctx)

	rep := reg2.RecoveryReport()
	if !rep.CorruptTailTruncated || rep.TruncatedBytes != 7 {
		t.Fatalf("expected CorruptTailTruncated=true with 7 bytes truncated, got %+v", rep)
	}
	if reg2.RegistryID() != "reg-persist-01" || reg2.Epoch() != 2 {
		t.Fatalf("expected RegistryID='reg-persist-01' and Epoch=2 after restart, got id=%q epoch=%d", reg2.RegistryID(), reg2.Epoch())
	}
	if rep.ExpiredOnRestore != 1 || rep.MarkedUnreadyCount != 1 {
		t.Fatalf("expected 1 expired and 1 marked unready on restore, got %+v", rep)
	}

	// Crucial requirement check: Persisted records must NOT become eligible merely because they were loaded!
	if _, err := reg2.Resolve(ctx, ResolveQuery{Namespace: "prod", Service: "billing"}); !errors.Is(err, ErrNoEligibleEndpoints) {
		t.Fatalf("persisted records must not be eligible before post-recovery readiness confirmation, got %v", err)
	}

	// Verify bill-1 has its remaining lease capped by RecoveryLeaseCap (15s) and Readiness == ReadinessUnknown
	bill1, err := reg2.Get(ctx, "prod", "billing", "bill-1")
	if err != nil {
		t.Fatalf("Get bill-1 after recovery: %v", err)
	}
	if bill1.Readiness != ReadinessUnknown || bill1.Eligible || bill1.ExpiresAt.Sub(clk.Now()) > 15*time.Second {
		t.Fatalf("unexpected restored bill-1 state: %+v", bill1)
	}

	// Once the owning service confirms readiness after recovery, bill-1 becomes eligible again!
	if _, err := reg2.SetReadiness(ctx, "prod", "billing", "bill-1", rLong.LeaseID, ReadinessReady); err != nil {
		t.Fatalf("SetReadiness after recovery: %v", err)
	}
	resAfterConfirm, err := reg2.Resolve(ctx, ResolveQuery{Namespace: "prod", Service: "billing"})
	if err != nil || len(resAfterConfirm.Instances) != 1 || resAfterConfirm.Instances[0].InstanceID != "bill-1" {
		t.Fatalf("expected bill-1 eligible after readiness confirmation, got err=%v res=%+v", err, resAfterConfirm)
	}
}

// 6. Test Network Control Plane, Authentication (Token, HMAC + Replay Nonce, mTLS),
// Operation-Level Authorization, Agent Auto-Re-Registration, and Safe Ownership Shutdown.
func TestNetworkControlPlaneSecurityAndAgentLifecycle(t *testing.T) {
	ctx := context.Background()
	reg, err := NewRegistry(RegistryConfig{RegistryID: "reg-net-01"})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Shutdown(ctx)

	hmacSecret := []byte("rawgo-discovery-hmac-secret-key-2026")
	hmacAuth, err := NewHMACAuthenticator(HMACAuthenticatorConfig{
		Principals: []HMACPrincipalSpec{
			{
				Principal: Principal{
					ID:                "orders-registrar",
					Roles:             []string{RoleRegistrar},
					AllowedNamespaces: []string{"prod"},
					AllowedServices:   []string{"orders*"},
				},
				Secret: hmacSecret,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewHMACAuthenticator: %v", err)
	}

	tokenAuth, err := NewTokenAuthenticator(map[string]Principal{
		"reader-token-secret-123": {
			ID:                "orders-reader",
			Roles:             []string{RoleReader},
			AllowedNamespaces: []string{"prod"},
			AllowedServices:   []string{"orders*"},
		},
		"admin-token-secret-999": {
			ID:                "cluster-admin",
			Roles:             []string{RoleAdmin, RoleDiagnostics},
			AllowedNamespaces: []string{"*"},
			AllowedServices:   []string{"*"},
		},
	})
	if err != nil {
		t.Fatalf("NewTokenAuthenticator: %v", err)
	}

	srvHandler, err := NewServer(ServerConfig{
		Registry:      reg,
		Authenticator: ChainAuthenticator{Authenticators: []Authenticator{hmacAuth, tokenAuth}},
		Authorizer:    NewScopedAuthorizer(),
		RequireAuth:   true,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ts := httptest.NewServer(srvHandler)
	defer ts.Close()

	// 1. Unauthenticated client must fail with ErrUnauthorized
	unauthClient, _ := NewClient(ClientConfig{BaseURL: ts.URL})
	if _, err := unauthClient.Resolve(ctx, ResolveQuery{Namespace: "prod", Service: "orders"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for unauthenticated client, got %v", err)
	}

	// 2. Reader client can Resolve and Watch "prod/orders", but is forbidden from Register, IncludeIneligible diagnostics, or other namespaces
	readerClient, _ := NewClient(ClientConfig{
		BaseURL:     ts.URL,
		BearerToken: "reader-token-secret-123",
	})
	if _, err := readerClient.Register(ctx, RegisterRequest{
		Instance: testInstance("prod", "orders", "ord-1", "http://10.0.1.1:8080"),
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when reader attempts Register, got %v", err)
	}
	if _, err := readerClient.Resolve(ctx, ResolveQuery{
		Namespace:         "prod",
		Service:           "orders",
		IncludeIneligible: true,
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when reader requests IncludeIneligible diagnostics, got %v", err)
	}
	if _, err := readerClient.Resolve(ctx, ResolveQuery{
		Namespace: "staging",
		Service:   "orders",
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when reader queries unauthorized namespace staging, got %v", err)
	}

	// 3. HMAC Registrar client can register, renew, update, and drain "prod/orders",
	// and cannot register in "prod/payments"
	registrarClient, err := NewClient(ClientConfig{
		BaseURL:       ts.URL,
		HMACPrincipal: "orders-registrar",
		HMACSecret:    hmacSecret,
	})
	if err != nil {
		t.Fatalf("NewClient registrar: %v", err)
	}
	if _, err := registrarClient.Register(ctx, RegisterRequest{
		Instance: testInstance("prod", "payments", "pay-1", "http://10.0.1.9:8080"),
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when orders-registrar registers payments service, got %v", err)
	}

	// 4. Start network Watch via readerClient before registering via Agent
	watchCtx, watchCancel := context.WithCancel(ctx)
	defer watchCancel()
	netWatcher, err := readerClient.Watch(watchCtx, WatchQuery{
		Namespace:       "prod",
		Service:         "orders",
		EligibilityOnly: true,
	})
	if err != nil {
		t.Fatalf("readerClient.Watch: %v", err)
	}
	snapEv := <-netWatcher.Events()
	if snapEv.Type != EventSnapshot || len(snapEv.Instances) != 0 {
		t.Fatalf("expected empty initial network watch snapshot, got %+v", snapEv)
	}

	// 5. Use Agent with registrarClient to manage owned registration lifecycle
	agent, err := NewAgent(AgentConfig{
		Catalog:              registrarClient,
		OwnerID:              "orders-registrar",
		RenewInterval:        40 * time.Millisecond,
		DrainDuration:        30 * time.Millisecond,
		DeregisterOnShutdown: true,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}

	handle, err := agent.Register(ctx, RegisterRequest{
		Instance: testInstance("prod", "orders", "ord-net-1", "http://10.0.10.1:8080"),
		TTL:      2 * time.Second,
	})
	if err != nil {
		t.Fatalf("agent.Register: %v", err)
	}

	// Network watcher must receive EventRegistered
	regEv := <-netWatcher.Events()
	if regEv.Type != EventRegistered || regEv.InstanceID != "ord-net-1" {
		t.Fatalf("expected network watch EventRegistered for ord-net-1, got %+v", regEv)
	}

	// Also register a second instance owned by admin so we can verify Agent.Shutdown
	// NEVER withdraws registrations it does not own!
	adminClient, _ := NewClient(ClientConfig{
		BaseURL:     ts.URL,
		BearerToken: "admin-token-secret-999",
	})
	if _, err := adminClient.Register(ctx, RegisterRequest{
		Instance: testInstance("prod", "orders", "ord-admin-2", "http://10.0.10.2:8080"),
		OwnerID:  "cluster-admin",
		TTL:      30 * time.Second,
	}); err != nil {
		t.Fatalf("adminClient.Register: %v", err)
	}
	_ = <-netWatcher.Events() // consume EventRegistered for ord-admin-2

	// Shut down agent gracefully -> must drain ord-net-1 (emitting EventRemovedFromFilter to EligibilityOnly watcher)
	// and deregister ord-net-1, while leaving ord-admin-2 untouched!
	if err := agent.Shutdown(ctx); err != nil {
		t.Fatalf("agent.Shutdown: %v", err)
	}
	_ = handle

	evAfterShutdown := <-netWatcher.Events()
	if evAfterShutdown.InstanceID != "ord-net-1" || (evAfterShutdown.Type != EventRemovedFromFilter && evAfterShutdown.Type != EventDeregistered) {
		t.Fatalf("expected ord-net-1 removal event on agent shutdown, got %+v", evAfterShutdown)
	}

	// Verify ord-admin-2 is still active and eligible!
	remRes, err := readerClient.Resolve(ctx, ResolveQuery{Namespace: "prod", Service: "orders"})
	if err != nil || len(remRes.Instances) != 1 || remRes.Instances[0].InstanceID != "ord-admin-2" {
		t.Fatalf("expected non-owned ord-admin-2 to remain intact after agent shutdown, got err=%v res=%+v", err, remRes)
	}

	// Verify adminClient can fetch MetricsSnapshot
	mSnap, err := adminClient.Metrics(ctx)
	if err != nil || mSnap.RegistrationsTotal < 2 || mSnap.AuthFailuresTotal < 1 || mSnap.AuthzDenialsTotal < 3 {
		t.Fatalf("unexpected MetricsSnapshot: err=%v snap=%+v", err, mSnap)
	}
}

// 7. Test Active Prober: Anti-Flapping Thresholds, SSRF Protection, Redirect Blocking,
// Blocked Infrastructure Ports, and DNS Rebinding Defense.
func TestProberAntiFlappingAndSSRFDefense(t *testing.T) {
	ctx := context.Background()

	// Start a controlled local HTTP target that can toggle 200 OK / 503 / 302 Redirect
	var targetStatus atomic.Int32
	targetStatus.Store(http.StatusOK)

	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := int(targetStatus.Load())
		if code == http.StatusFound {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
			return
		}
		w.WriteHeader(code)
	}))
	defer probeSrv.Close()

	u, _ := url.Parse(probeSrv.URL)
	host, portStr, _ := net.SplitHostPort(u.Host)

	reg, _ := NewRegistry()
	defer reg.Shutdown(ctx)

	inst := testInstance("default", "api", "api-1", fmt.Sprintf("http://%s:%s", host, portStr))
	inst.Probe = &ProbeTarget{
		Type:         "http",
		HTTPPath:     "/readyz",
		TargetStatus: "readiness",
	}
	if _, err := reg.Register(ctx, RegisterRequest{Instance: inst, TTL: 60 * time.Second}); err != nil {
		t.Fatalf("Register api-1: %v", err)
	}

	prober := NewProber(reg, ProbeConfig{
		Interval:          50 * time.Millisecond,
		Timeout:           1 * time.Second,
		MaxConcurrency:    4,
		FailureThreshold:  3,
		SuccessThreshold:  2,
		DestinationPolicy: LocalDevDestinationPolicy(),
	})
	defer prober.Shutdown(ctx)

	// 1. Make target return 503: 1st and 2nd failures must NOT flip readiness yet (FailureThreshold = 3)
	targetStatus.Store(http.StatusServiceUnavailable)
	prober.ProbeOnce(ctx)
	prober.ProbeOnce(ctx)
	cur, _ := reg.Get(ctx, "default", "api", "api-1")
	if cur.Readiness != ReadinessReady {
		t.Fatalf("anti-flapping violated: instance marked unready before 3 consecutive failures: %+v", cur)
	}

	// 3rd consecutive failure -> transitions to ReadinessUnready!
	prober.ProbeOnce(ctx)
	cur, _ = reg.Get(ctx, "default", "api", "api-1")
	if cur.Readiness != ReadinessUnready || cur.Eligible {
		t.Fatalf("expected ReadinessUnready after 3 consecutive failures, got %+v", cur)
	}

	// 2. Make target return 302 redirect to 169.254.169.254: prober must NOT follow redirect and must treat 302 as failure!
	targetStatus.Store(http.StatusFound)
	prober.ProbeOnce(ctx)
	prober.ProbeOnce(ctx)
	cur, _ = reg.Get(ctx, "default", "api", "api-1")
	if cur.Readiness != ReadinessUnready {
		t.Fatalf("expected 302 redirect to be treated as probe failure, got %+v", cur)
	}

	// 3. Make target return 200 OK: 1st success must NOT flip back yet (SuccessThreshold = 2)
	targetStatus.Store(http.StatusOK)
	prober.ProbeOnce(ctx)
	cur, _ = reg.Get(ctx, "default", "api", "api-1")
	if cur.Readiness != ReadinessUnready {
		t.Fatalf("anti-flapping violated: instance marked ready after only 1 success (threshold=2)")
	}
	// 2nd consecutive success -> transitions back to ReadinessReady!
	prober.ProbeOnce(ctx)
	cur, _ = reg.Get(ctx, "default", "api", "api-1")
	if cur.Readiness != ReadinessReady || !cur.Eligible {
		t.Fatalf("expected ReadinessReady after 2 consecutive successes, got %+v", cur)
	}

	// 4. Test SSRF & DNS Rebinding protection directly on DestinationPolicy:
	// - Cloud metadata 169.254.169.254 blocked even when AllowPrivateNetworks=true and AllowLoopback=true
	pol := LocalDevDestinationPolicy()
	if _, err := pol.ValidateHostPortAndResolve(ctx, "169.254.169.254", 80); !errors.Is(err, ErrProbeBlocked) {
		t.Fatalf("expected 169.254.169.254 to be blocked by DestinationPolicy, got %v", err)
	}
	// - Blocked infrastructure port (e.g. Redis 6379 or SSH 22)
	if _, err := pol.ValidateHostPortAndResolve(ctx, "127.0.0.1", 6379); !errors.Is(err, ErrProbeBlocked) {
		t.Fatalf("expected port 6379 to be blocked by default DestinationPolicy, got %v", err)
	}
	// - DNS rebinding attack where hostname resolves to [10.0.0.1, 169.254.169.254]
	rebindPol := DefaultDestinationPolicy()
	rebindPol.LookupIP = func(_ context.Context, _, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.10"), net.ParseIP("169.254.169.254")}, nil
	}
	if _, err := rebindPol.ValidateHostPortAndResolve(ctx, "evil-rebind.internal", 8080); !errors.Is(err, ErrProbeBlocked) {
		t.Fatalf("expected dual-record DNS rebinding to 169.254.169.254 to be blocked, got %v", err)
	}
}

// 8. Test mTLS Authentication and Repeated Start/Watch/Cancel/Stop Resource Cleanup.
func TestMTLSAuthenticationAndRepeatedLifecycleCleanup(t *testing.T) {
	ctx := context.Background()

	// Generate ephemeral self-signed client certificate for mTLS test
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "spiffe-Inventory-Service"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}

	mtlsAuth := &MTLSAuthenticator{
		RequireVerifiedChains: true,
		PrincipalMapper: func(cn string, _ []string, _ []string) (Principal, bool) {
			if cn == "spiffe-Inventory-Service" {
				return Principal{
					ID:                cn,
					Roles:             []string{RoleRegistrar, RoleReader},
					AllowedNamespaces: []string{"default"},
					AllowedServices:   []string{"inventory"},
				}, true
			}
			return Principal{}, false
		},
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/register", nil)
	req.TLS = &tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{leaf},
		VerifiedChains:   [][]*x509.Certificate{{leaf}},
	}
	p, err := mtlsAuth.Authenticate(ctx, req, nil)
	if err != nil || p.ID != "spiffe-Inventory-Service" {
		t.Fatalf("MTLSAuthenticator failed: err=%v p=%+v", err, p)
	}

	// Verify repeated StartReaper / Watch / Agent / Prober / Shutdown cycles do not leak goroutines
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	for cycle := 0; cycle < 15; cycle++ {
		r, err := NewRegistry()
		if err != nil {
			t.Fatalf("cycle %d NewRegistry: %v", cycle, err)
		}
		_ = r.StartReaper(ctx, 20*time.Millisecond)
		pr := NewProber(r, ProbeConfig{
			Interval:          25 * time.Millisecond,
			Timeout:           100 * time.Millisecond,
			DestinationPolicy: LocalDevDestinationPolicy(),
		})
		_ = pr.Start(ctx)

		wCtx, wCancel := context.WithCancel(ctx)
		w, err := r.Watch(wCtx, WatchQuery{Service: "svc"})
		if err != nil {
			t.Fatalf("cycle %d Watch: %v", cycle, err)
		}
		ag, _ := NewAgent(AgentConfig{
			Catalog:              r,
			OwnerID:              "cycle-owner",
			RenewInterval:        20 * time.Millisecond,
			DeregisterOnShutdown: true,
		})
		_, err = ag.Register(ctx, RegisterRequest{
			Instance: testInstance("default", "svc", "inst-1", "http://127.0.0.1:18080"),
			TTL:      2 * time.Second,
		})
		if err != nil {
			t.Fatalf("cycle %d Register: %v", cycle, err)
		}
		wCancel()
		_ = w.Close()
		_ = ag.Shutdown(ctx)
		_ = pr.Shutdown(ctx)
		_ = r.Shutdown(ctx)
	}

	time.Sleep(40 * time.Millisecond)
	runtime.GC()
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+4 {
		t.Fatalf("potential goroutine leak after 15 lifecycle cycles: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

// 9. Test Resource Saturation Limits and Pagination
func TestResourceSaturationAndCatalogPagination(t *testing.T) {
	ctx := context.Background()
	limits := DefaultLimits()
	limits.MaxServices = 3
	limits.MaxInstancesPerService = 4
	limits.MaxTotalInstances = 6
	limits.MaxWatchers = 2

	reg, err := NewRegistry(RegistryConfig{Limits: limits})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Shutdown(ctx)

	// Fill 4 instances in svc-a
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("inst-%d", i)
		addr := fmt.Sprintf("http://10.0.0.%d:8080", i)
		if _, err := reg.Register(ctx, RegisterRequest{Instance: testInstance("default", "svc-a", id, addr)}); err != nil {
			t.Fatalf("register svc-a/%s: %v", id, err)
		}
	}
	// 5th instance in svc-a must hit MaxInstancesPerService (4)
	if _, err := reg.Register(ctx, RegisterRequest{Instance: testInstance("default", "svc-a", "inst-5", "http://10.0.0.5:8080")}); !errors.Is(err, ErrResourceExhausted) {
		t.Fatalf("expected ErrResourceExhausted for MaxInstancesPerService, got %v", err)
	}

	// Register 1 instance in svc-b and 1 in svc-c (total instances = 6 = MaxTotalInstances, total services = 3 = MaxServices)
	if _, err := reg.Register(ctx, RegisterRequest{Instance: testInstance("default", "svc-b", "inst-1", "http://10.0.1.1:8080")}); err != nil {
		t.Fatalf("register svc-b: %v", err)
	}
	if _, err := reg.Register(ctx, RegisterRequest{Instance: testInstance("default", "svc-c", "inst-1", "http://10.0.2.1:8080")}); err != nil {
		t.Fatalf("register svc-c: %v", err)
	}

	// 4th service must hit MaxServices
	if _, err := reg.Register(ctx, RegisterRequest{Instance: testInstance("default", "svc-d", "inst-1", "http://10.0.3.1:8080")}); !errors.Is(err, ErrResourceExhausted) {
		t.Fatalf("expected ErrResourceExhausted for MaxServices, got %v", err)
	}
	// 7th total instance in existing svc-b must hit MaxTotalInstances
	if _, err := reg.Register(ctx, RegisterRequest{Instance: testInstance("default", "svc-b", "inst-2", "http://10.0.1.2:8080")}); !errors.Is(err, ErrResourceExhausted) {
		t.Fatalf("expected ErrResourceExhausted for MaxTotalInstances, got %v", err)
	}

	// Test cursor pagination on Resolve (4 instances in svc-a, page size 2)
	p1, err := reg.Resolve(ctx, ResolveQuery{Service: "svc-a", Limit: 2})
	if err != nil || len(p1.Instances) != 2 || !p1.HasMore || p1.NextCursor == "" {
		t.Fatalf("Resolve page 1 failed: err=%v p1=%+v", err, p1)
	}
	p2, err := reg.Resolve(ctx, ResolveQuery{Service: "svc-a", Limit: 2, Cursor: p1.NextCursor})
	if err != nil || len(p2.Instances) != 2 || p2.HasMore {
		t.Fatalf("Resolve page 2 failed: err=%v p2=%+v", err, p2)
	}
	if p1.Instances[0].InstanceID != "inst-1" || p1.Instances[1].InstanceID != "inst-2" ||
		p2.Instances[0].InstanceID != "inst-3" || p2.Instances[1].InstanceID != "inst-4" {
		t.Fatalf("unexpected pagination order: p1=%+v p2=%+v", p1.Instances, p2.Instances)
	}

	// Test MaxWatchers limit (2)
	w1, err := reg.Watch(ctx, WatchQuery{Service: "svc-a"})
	if err != nil {
		t.Fatalf("Watch 1: %v", err)
	}
	defer w1.Close()
	w2, err := reg.Watch(ctx, WatchQuery{Service: "svc-a"})
	if err != nil {
		t.Fatalf("Watch 2: %v", err)
	}
	defer w2.Close()
	if _, err := reg.Watch(ctx, WatchQuery{Service: "svc-a"}); !errors.Is(err, ErrResourceExhausted) {
		t.Fatalf("expected ErrResourceExhausted when exceeding MaxWatchers, got %v", err)
	}
}

// 10. Test Agent Auto Re-Registration When Authority Restarts or Lease Expires While Preserving Draining/Readiness State
func TestAgentAutoReRegistrationPreservesDrainingState(t *testing.T) {
	ctx := context.Background()
	clk := newManualClock(time.Date(2026, 11, 5, 17, 0, 0, 0, time.UTC))
	reg, _ := NewRegistry(RegistryConfig{Clock: clk.Now})
	defer reg.Shutdown(ctx)

	var reRegCount atomic.Int32
	var lastGen atomic.Uint64

	ag, err := NewAgent(AgentConfig{
		Catalog:              reg,
		OwnerID:              "worker-node-1",
		RenewInterval:        10 * time.Hour, // we will trigger stepRenewOrReconcile deterministically
		DeregisterOnShutdown: true,
		OnReRegistered: func(_ Instance, newGen uint64) {
			reRegCount.Add(1)
			lastGen.Store(newGen)
		},
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	defer ag.Shutdown(ctx)

	handle, err := ag.Register(ctx, RegisterRequest{
		Instance: testInstance("default", "worker", "wrk-1", "http://10.0.9.1:8080"),
		TTL:      10 * time.Second,
	})
	if err != nil {
		t.Fatalf("ag.Register: %v", err)
	}

	// Put handle into LifecycleDraining
	if _, err := handle.Drain(ctx); err != nil {
		t.Fatalf("handle.Drain: %v", err)
	}

	// Advance clock by 15s so the lease expires on the registry
	clk.Advance(15 * time.Second)

	// Trigger deterministic renewal step -> sees ErrLeaseExpired -> automatically re-registers with Generation 2
	// AND preserves LifecycleDraining!
	handle.stepRenewOrReconcile(ctx)

	if reRegCount.Load() != 1 || lastGen.Load() != 2 || handle.Generation() != 2 {
		t.Fatalf("expected auto re-registration at generation 2, got count=%d gen=%d", reRegCount.Load(), handle.Generation())
	}

	got, err := reg.Get(ctx, "default", "worker", "wrk-1")
	if err != nil {
		t.Fatalf("reg.Get after re-register: %v", err)
	}
	if got.Expired || got.Generation != 2 || got.Lifecycle != LifecycleDraining || got.Eligible {
		t.Fatalf("expected re-registered instance to preserve LifecycleDraining and Eligible=false, got %+v", got)
	}
	if !strings.HasPrefix(got.LeaseID, "lease-") {
		t.Fatalf("expected valid new lease ID, got %q", got.LeaseID)
	}
}

type countingSlowResolver struct {
	calls atomic.Int64
	gate  chan struct{}
	inner Resolver
}

func (r *countingSlowResolver) Resolve(ctx context.Context, q ResolveQuery) (ResolveResult, error) {
	r.calls.Add(1)
	select {
	case <-r.gate:
	case <-ctx.Done():
		return ResolveResult{}, ctx.Err()
	}
	return r.inner.Resolve(ctx, q)
}

func TestCachingResolverSingleflightCoalescingAndCLI(t *testing.T) {
	ctx := context.Background()
	reg, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Close()

	if _, err := reg.Register(ctx, RegisterRequest{
		Instance: testInstance("default", "coalesce-svc", "c-1", "http://10.0.5.1:8080"),
		TTL:      time.Minute,
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	upstream := &countingSlowResolver{
		gate:  make(chan struct{}),
		inner: reg,
	}
	cacheRes, err := NewCachingResolver(upstream, DefaultCacheConfig())
	if err != nil {
		t.Fatalf("NewCachingResolver: %v", err)
	}

	const callers = 16
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, rerr := cacheRes.Resolve(ctx, ResolveQuery{Service: "coalesce-svc"})
			if rerr != nil {
				errs <- rerr
				return
			}
			if len(res.Instances) != 1 || res.Instances[0].InstanceID != "c-1" {
				errs <- fmt.Errorf("unexpected coalesced result: %+v", res)
			}
		}()
	}

	// Wait until the single upstream call is in flight, then release the gate.
	deadline := time.Now().Add(time.Second)
	for upstream.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(15 * time.Millisecond)
	close(upstream.gate)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent CachingResolver error: %v", e)
	}
	if gotCalls := upstream.calls.Load(); gotCalls != 1 {
		t.Fatalf("expected singleflight to coalesce %d concurrent misses into 1 upstream call, got %d", callers, gotCalls)
	}

	var out, errBuf bytes.Buffer
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("discovery.RunCLI(self-test --json) code=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected compact ok:true in JSON output, got %s", out.String())
	}
}
