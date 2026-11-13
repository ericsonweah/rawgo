package reconcile_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func TestKeyValidationParsingAndOperationIDDerivation(t *testing.T) {
	k1, err := reconcile.ParseKey("prod/database/orders-primary")
	if err != nil {
		t.Fatalf("ParseKey 3-part failed: %v", err)
	}
	if k1.Namespace != "prod" || k1.Kind != "database" || k1.Name != "orders-primary" || k1.String() != "prod/database/orders-primary" {
		t.Fatalf("unexpected 3-part key: %+v", k1)
	}

	k2, err := reconcile.ParseKey("database/orders")
	if err != nil || k2.Kind != "database" || k2.Name != "orders" {
		t.Fatalf("ParseKey 2-part failed: %+v (%v)", k2, err)
	}

	k3, err := reconcile.ParseKey("orders")
	if err != nil || k3.Name != "orders" || k3 != reconcile.SimpleKey("orders") {
		t.Fatalf("ParseKey 1-part failed: %+v (%v)", k3, err)
	}

	for _, invalid := range []string{"", "   ", "/orders", "prod//orders", "a/b/c/d", "prod/db/bad\nname"} {
		if _, err := reconcile.ParseKey(invalid); !errors.Is(err, reconcile.ErrInvalidKey) {
			t.Fatalf("expected ErrInvalidKey for %q, got %v", invalid, err)
		}
	}

	if !strings.HasPrefix(k1.RedactedHash(), "key_") || strings.Contains(k1.RedactedHash(), "orders") {
		t.Fatalf("expected non-reversible RedactedHash, got %q", k1.RedactedHash())
	}

	// Deterministic operation ID derivation
	opA1 := reconcile.DeriveOperationID(k1, "inc-1", "rev-1", "provision-instance")
	opA2 := reconcile.DeriveOperationID(k1, "inc-1", "rev-1", "provision-instance")
	opNewInc := reconcile.DeriveOperationID(k1, "inc-2", "rev-1", "provision-instance")
	opNewRev := reconcile.DeriveOperationID(k1, "inc-1", "rev-2", "provision-instance")
	if opA1 != opA2 {
		t.Fatalf("expected deterministic OperationID, got %q vs %q", opA1, opA2)
	}
	if opA1 == opNewInc || opA1 == opNewRev {
		t.Fatalf("expected distinct OperationID on incarnation or revision change: %q / %q / %q", opA1, opNewInc, opNewRev)
	}

	// CAS & fencing condition verification
	if err := reconcile.VerifyConditions(reconcile.CASCondition{
		ExpectedIncarnation: "inc-1",
		ActualIncarnation:   "inc-2",
	}); !errors.Is(err, reconcile.ErrIncarnationMismatch) {
		t.Fatalf("expected ErrIncarnationMismatch, got %v", err)
	}
	if err := reconcile.VerifyConditions(reconcile.CASCondition{
		ExpectedVersion: "v1",
		ActualVersion:   "v2",
	}); !errors.Is(err, reconcile.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	if err := reconcile.VerifyConditions(reconcile.CASCondition{
		MinFencingToken:     10,
		AttemptFencingToken: 9,
	}); !errors.Is(err, reconcile.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict for stale fencing token, got %v", err)
	}
}

func TestUnspecifiedOutcomeRejectedAndConditionalConvergence(t *testing.T) {
	ctx := context.Background()

	// 1. A handler returning zero Result{}, nil must NOT claim convergence
	engBad, err := reconcile.NewEngine(reconcile.Config{
		Name:       "unspecified-check",
		MaxWorkers: 1,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Result{}, nil
		},
		Retry: reconcile.RetryPolicy{
			InitialBackoff:         time.Hour,
			MaxBackoff:             time.Hour,
			Multiplier:             2.0,
			MaxAttemptsPerRevision: 2,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := engBad.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer engBad.Shutdown(ctx)

	sum, err := engBad.ReconcileSync(ctx, reconcile.SimpleKey("res-1"))
	if err != nil {
		t.Fatal(err)
	}
	if sum.Outcome == reconcile.OutcomeConverged {
		t.Fatalf("empty Result{} with nil error must never claim convergence")
	}
	if !strings.Contains(sum.ErrorText, reconcile.ErrUnspecifiedOutcome.Error()) {
		t.Fatalf("expected ErrUnspecifiedOutcome in error text, got %q", sum.ErrorText)
	}

	// 2. TypedControllerSpec with normalization, tolerated drift, and post-mutation verification
	type DBSpec struct {
		EngineVersion string
		StorageGB     int
		Region        string
	}
	type DBObserved struct {
		EngineVersion   string
		StorageGB       int
		Region          string
		AutoMinorPatch  string // tolerated drift
		ProviderVersion string
	}

	var mu sync.Mutex
	desiredMap := map[reconcile.Key]reconcile.DesiredState[DBSpec]{
		reconcile.SimpleKey("orders-db"): {
			Lifecycle:   reconcile.DesiredPresent,
			Incarnation: "uid-100",
			Revision:    "rev-1",
			Spec:        DBSpec{EngineVersion: "16", StorageGB: 100, Region: ""}, // Region defaulted by Normalize
		},
	}
	observedMap := map[reconcile.Key]reconcile.ObservedState[DBObserved]{}
	var actuateCount atomic.Int32

	handler, err := reconcile.NewTypedHandler(reconcile.TypedControllerSpec[DBSpec, DBObserved]{
		LoadDesired: func(_ context.Context, key reconcile.Key) (reconcile.DesiredState[DBSpec], error) {
			mu.Lock()
			defer mu.Unlock()
			return desiredMap[key], nil
		},
		ObserveActual: func(_ context.Context, key reconcile.Key) (reconcile.ObservedState[DBObserved], error) {
			mu.Lock()
			defer mu.Unlock()
			return observedMap[key], nil
		},
		Normalize: func(s DBSpec) DBSpec {
			if s.Region == "" {
				s.Region = "us-east-1"
			}
			return s
		},
		Compare: func(des DBSpec, obs DBObserved) reconcile.DriftReport {
			var diffs []string
			if des.EngineVersion != obs.EngineVersion {
				diffs = append(diffs, "engine_version")
			}
			if des.StorageGB != obs.StorageGB {
				diffs = append(diffs, "storage_gb")
			}
			if des.Region != obs.Region {
				diffs = append(diffs, "region")
			}
			var tolerated []string
			if obs.AutoMinorPatch != "" {
				tolerated = append(tolerated, "auto_minor_patch="+obs.AutoMinorPatch)
			}
			return reconcile.DriftReport{
				Converged:      len(diffs) == 0,
				Diffs:          diffs,
				ToleratedDrift: tolerated,
			}
		},
		Actuate: func(_ context.Context, attempt *reconcile.Attempt, des reconcile.DesiredState[DBSpec], _ reconcile.ObservedState[DBObserved], _ reconcile.DriftReport) (reconcile.ActuationResult[DBObserved], error) {
			actuateCount.Add(1)
			guard, err := attempt.BeginEffect(reconcile.EffectIntent{
				Step: "apply-db",
			})
			if err != nil {
				return reconcile.ActuationResult[DBObserved]{}, err
			}
			mu.Lock()
			observedMap[attempt.Key] = reconcile.ObservedState[DBObserved]{
				Exists:      true,
				Incarnation: des.Incarnation,
				Version:     "etag-v1",
				State: DBObserved{
					EngineVersion:   "16",
					StorageGB:       100,
					Region:          "us-east-1",
					AutoMinorPatch:  "16.4",
					ProviderVersion: "etag-v1",
				},
			}
			mu.Unlock()
			_ = guard.Commit("db-instance-1", nil)
			// Return VerifiedObserved == nil so a second independent observation is required before Converged!
			return reconcile.ActuationResult[DBObserved]{
				Action: reconcile.ActionCreated,
				Note:   "created_db_awaiting_verification",
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "typed-db-controller",
		Handler:            handler,
		MaxWorkers:         2,
		MinAttemptInterval: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	if _, err := eng.Trigger(ctx, reconcile.SimpleKey("orders-db")); err != nil {
		t.Fatal(err)
	}

	// Wait for convergence (Attempt 1 creates & returns Progressed; Attempt 2 observes & returns Converged)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, ok := eng.InspectKey(reconcile.SimpleKey("orders-db"))
		if ok && st.Phase == reconcile.PhaseConverged {
			if st.AttemptCount != 2 {
				t.Fatalf("expected 2 attempts (1st actuate->progressed, 2nd verify->converged), got %d", st.AttemptCount)
			}
			if actuateCount.Load() != 1 {
				t.Fatalf("expected exactly 1 actuation mutation, got %d", actuateCount.Load())
			}
			if !strings.Contains(st.LastNote, "auto_minor_patch=16.4") {
				t.Fatalf("expected tolerated drift note, got %q", st.LastNote)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for orders-db to converge")
}

func TestDuplicateTriggerCoalescingAndSingleFlightPerKey(t *testing.T) {
	ctx := context.Background()
	key := reconcile.NewKey("prod", "service", "checkout")

	attempt1Started := make(chan struct{})
	releaseAttempt1 := make(chan struct{})
	allDone := make(chan struct{})

	var activeForKey atomic.Int32
	var maxActiveForKey atomic.Int32
	var attemptsRun atomic.Int32
	var latestDesiredRev atomic.Value
	latestDesiredRev.Store("rev-1")

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "single-flight-test",
		MaxWorkers:         4,
		MinAttemptInterval: 0,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			cur := activeForKey.Add(1)
			for {
				prev := maxActiveForKey.Load()
				if cur <= prev || maxActiveForKey.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer activeForKey.Add(-1)

			n := attemptsRun.Add(1)
			if n == 1 {
				close(attempt1Started)
				<-releaseAttempt1
			}
			rev := latestDesiredRev.Load().(string)
			if n >= 2 {
				select {
				case <-allDone:
				default:
					close(allDone)
				}
			}
			return reconcile.Converged(rev, reconcile.WithDesiredRevision(rev)), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// Trigger initial attempt
	if _, err := eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-1")); err != nil {
		t.Fatal(err)
	}
	<-attempt1Started

	// While attempt 1 is active, fire 200 concurrent triggers for the same key and update desired revision to rev-2
	latestDesiredRev.Store("rev-2")
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rev := "rev-1"
			if idx == 199 {
				rev = "rev-2"
			}
			_, _ = eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision(rev), reconcile.WithReason("burst_update"))
		}(i)
	}
	wg.Wait()

	// Release attempt 1; the dirty bit set during attempt 1 must schedule exactly 1 follow-up attempt!
	close(releaseAttempt1)
	select {
	case <-allDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for follow-up attempt after trigger-during-active-attempt")
	}

	// Wait briefly for attempt 2 to complete and settle
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st, ok := eng.InspectKey(key)
		if ok && !st.Active && st.Phase == reconcile.PhaseConverged && st.ObservedRevision == "rev-2" {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	if maxActiveForKey.Load() != 1 {
		t.Fatalf("per-key serialization violated: maxActiveForKey = %d, want 1", maxActiveForKey.Load())
	}
	if got := attemptsRun.Load(); got != 2 {
		t.Fatalf("expected 201 triggers (1 initial + 200 during active) to coalesce into 2 attempts, got %d", got)
	}
	stats := eng.Stats()
	if stats.TriggersCoalesced < 199 {
		t.Fatalf("expected >= 199 coalesced triggers, got %d", stats.TriggersCoalesced)
	}
}

func TestMultiKeyBoundedConcurrencyAndFairness(t *testing.T) {
	ctx := context.Background()
	hotKey := reconcile.SimpleKey("hot-key")
	var hotAttempts atomic.Int32
	var healthyConverged atomic.Int32
	healthyDone := make(chan struct{})
	const numHealthy = 20

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "fairness-test",
		MaxWorkers:         4,
		MinAttemptInterval: 15 * time.Millisecond,
		MaxImmediateBurst:  1,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			if attempt.Key == hotKey {
				if hotAttempts.Add(1) < 10 {
					return reconcile.Progressed(0, "continuing_work"), nil
				}
				return reconcile.Converged("hot-done"), nil
			}
			if healthyConverged.Add(1) == numHealthy {
				close(healthyDone)
			}
			return reconcile.Converged("ok"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// Start hot key that repeatedly requests immediate requeue
	_, _ = eng.Trigger(ctx, hotKey)
	for i := 0; i < numHealthy; i++ {
		_, _ = eng.Trigger(ctx, reconcile.SimpleKey(fmt.Sprintf("healthy-%02d", i)))
	}

	select {
	case <-healthyDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("healthy keys were starved by hot key (healthyConverged=%d/%d)", healthyConverged.Load(), numHealthy)
	}
}

func TestOverloadPoliciesAndBoundedIdleKeyEvictionUnderHighChurn(t *testing.T) {
	ctx := context.Background()

	// 1. OverloadReject when MaxTrackedKeys is reached with non-evictable pending keys
	var rejectedCount atomic.Int32
	engReject, err := reconcile.NewEngine(reconcile.Config{
		Name:            "overload-reject",
		MaxWorkers:      1,
		MaxTrackedKeys:  4,
		MaxPendingQueue: 4,
		OverloadPolicy:  reconcile.OverloadReject,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Converged("v1"), nil
		},
		Hooks: reconcile.Hooks{
			OnAdmissionRejected: func(_ reconcile.Key, _ error) {
				rejectedCount.Add(1)
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Do not start workers yet so all 4 keys remain in PhasePending
	for i := 0; i < 4; i++ {
		if _, err := engReject.Trigger(ctx, reconcile.SimpleKey(fmt.Sprintf("k-%d", i))); err != nil {
			t.Fatalf("trigger %d failed: %v", i, err)
		}
	}
	if _, err := engReject.Trigger(ctx, reconcile.SimpleKey("k-overflow")); !errors.Is(err, reconcile.ErrMaxKeysExceeded) {
		t.Fatalf("expected ErrMaxKeysExceeded on 5th pending key, got %v", err)
	}
	if rejectedCount.Load() != 1 {
		t.Fatalf("expected OnAdmissionRejected hook to fire once, got %d", rejectedCount.Load())
	}
	_, _ = engReject.Shutdown(ctx)

	// 2. High-cardinality churn with bounded metadata eviction (500 keys through MaxTrackedKeys=64)
	engChurn, err := reconcile.NewEngine(reconcile.Config{
		Name:            "churn-eviction",
		MaxWorkers:      4,
		MaxTrackedKeys:  64,
		MaxIdleKeys:     32,
		MaxPendingQueue: 128,
		OverloadPolicy:  reconcile.OverloadEvictIdle,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.Converged("v1"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := engChurn.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer engChurn.Shutdown(ctx)

	for i := 0; i < 500; i++ {
		key := reconcile.SimpleKey(fmt.Sprintf("ephemeral-key-%04d", i))
		if _, err := engChurn.ReconcileSync(ctx, key); err != nil {
			t.Fatalf("churn key %d failed: %v", i, err)
		}
		st := engChurn.Stats()
		if st.TrackedKeys > 64 {
			t.Fatalf("TrackedKeys %d exceeded MaxTrackedKeys 64 at iteration %d", st.TrackedKeys, i)
		}
	}
	if engChurn.Stats().IdleKeysEvicted < 436 {
		t.Fatalf("expected >= 436 idle keys evicted, got %d", engChurn.Stats().IdleKeysEvicted)
	}
}

func TestDeletionRecreationIncarnationFencingAndObsoleteTimers(t *testing.T) {
	ctx := context.Background()
	clock := reconcile.NewManualClock(time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC))
	key := reconcile.NewKey("prod", "cache", "session-cluster")

	inc1Started := make(chan struct{})
	releaseInc1 := make(chan struct{})
	var inc2Converged atomic.Bool

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "incarnation-fencing",
		MaxWorkers:         2,
		Clock:              clock,
		MinAttemptInterval: 0,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			if attempt.KnownIncarnation == "inc-1" {
				close(inc1Started)
				<-releaseInc1
				// Old attempt from inc-1 tries to claim convergence or schedule a delayed recheck
				return reconcile.Converged("stale-obs-from-inc-1", reconcile.WithResultIncarnation("inc-1")), nil
			}
			if attempt.KnownIncarnation == "inc-2" {
				if err := attempt.VerifyIncarnation("inc-2"); err != nil {
					return reconcile.Result{}, err
				}
				inc2Converged.Store(true)
				return reconcile.Converged("obs-inc-2", reconcile.WithResultIncarnation("inc-2"), reconcile.WithDesiredRevision("rev-20")), nil
			}
			return reconcile.ConvergedAbsent(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// Start attempt for inc-1
	if _, err := eng.Trigger(ctx, key, reconcile.WithTriggerIncarnation("inc-1"), reconcile.WithTriggerDesiredRevision("rev-10")); err != nil {
		t.Fatal(err)
	}
	<-inc1Started

	// While inc-1 is in flight, resource is deleted and recreated with inc-2!
	if _, err := eng.Trigger(ctx, key, reconcile.WithTriggerIncarnation("inc-2"), reconcile.WithTriggerDesiredRevision("rev-20")); err != nil {
		t.Fatal(err)
	}

	// Unblock inc-1; its stale convergence claim must be rejected and inc-2 must immediately run and converge!
	close(releaseInc1)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if inc2Converged.Load() {
			break
		}
		clock.Advance(10 * time.Millisecond)
		time.Sleep(2 * time.Millisecond)
	}
	if !inc2Converged.Load() {
		t.Fatal("expected inc-2 to run and converge after inc-1 finished")
	}

	st, ok := eng.InspectKey(key)
	if !ok {
		t.Fatal("expected key status")
	}
	if st.Incarnation != "inc-2" || st.ObservedRevision != "obs-inc-2" {
		t.Fatalf("expected key to hold inc-2 / obs-inc-2, got incarnation=%q observed=%q", st.Incarnation, st.ObservedRevision)
	}

	// Attempting to trigger the retired inc-1 must be rejected with ErrIncarnationMismatch!
	if _, err := eng.Trigger(ctx, key, reconcile.WithTriggerIncarnation("inc-1")); !errors.Is(err, reconcile.ErrIncarnationMismatch) {
		t.Fatalf("expected ErrIncarnationMismatch when triggering retired incarnation inc-1, got %v", err)
	}
}

func TestRetryClassificationBackoffExhaustionBudgetAndNewRevisionRecovery(t *testing.T) {
	ctx := context.Background()
	clock := reconcile.NewManualClock(time.Date(2026, 11, 6, 1, 0, 0, 0, time.UTC))
	key := reconcile.SimpleKey("flaky-gateway")

	var mode atomic.Value // "transient", "permanent", "recheck", "converge"
	mode.Store("transient")

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:       "retry-policy-test",
		MaxWorkers: 1,
		Clock:      clock,
		Retry: reconcile.RetryPolicy{
			InitialBackoff:         100 * time.Millisecond,
			MaxBackoff:             400 * time.Millisecond,
			Multiplier:             2.0,
			JitterFactor:           0.0, // deterministic exact backoff
			MaxAttemptsPerRevision: 3,
		},
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			switch mode.Load().(string) {
			case "transient":
				return reconcile.TransientError(errors.New("upstream 503 unavailable token=secret_tok_999")), nil
			case "permanent":
				return reconcile.PermanentError(errors.New("invalid CIDR specification")), nil
			case "recheck":
				return reconcile.RecheckAfter(50*time.Millisecond, "polling_cert_issuance"), nil
			default:
				return reconcile.Converged("obs-" + attempt.KnownDesiredRevision), nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// 1. Trigger rev-1 in transient failure mode: should fail 3 times (at t=0, t=+100ms, t=+300ms) and transition to PhaseExhausted
	_, _ = eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-1"))

	waitForAttempts := func(want int) reconcile.KeyStatus {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			st, ok := eng.InspectKey(key)
			if ok && !st.Active && st.AttemptCount >= want {
				return st
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for AttemptCount=%d", want)
		return reconcile.KeyStatus{}
	}

	st1 := waitForAttempts(1)
	if st1.Phase != reconcile.PhaseRetrying || st1.ConsecutiveFailures != 1 {
		t.Fatalf("after attempt 1: phase=%s failures=%d", st1.Phase, st1.ConsecutiveFailures)
	}
	// Verify diagnostic secret redaction
	if strings.Contains(st1.LastError, "secret_tok_999") || !strings.Contains(st1.LastError, "[REDACTED]") {
		t.Fatalf("expected inline token secret to be redacted in LastError, got %q", st1.LastError)
	}

	// Same-revision trigger during retry backoff must coalesce into existing backoff without bypassing timer
	rec, err := eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-1"))
	if err != nil || !rec.Coalesced || !rec.ScheduledDelayed {
		t.Fatalf("expected same-revision trigger during backoff to coalesce into delayed timer, got %+v (%v)", rec, err)
	}

	// Advance clock by 100ms -> Attempt 2 runs
	clock.Advance(100 * time.Millisecond)
	st2 := waitForAttempts(2)
	if st2.Phase != reconcile.PhaseRetrying || st2.ConsecutiveFailures != 2 {
		t.Fatalf("after attempt 2: phase=%s failures=%d", st2.Phase, st2.ConsecutiveFailures)
	}

	// Advance clock by 200ms -> Attempt 3 runs and hits MaxAttemptsPerRevision=3 -> PhaseExhausted!
	clock.Advance(200 * time.Millisecond)
	st3 := waitForAttempts(3)
	if st3.Phase != reconcile.PhaseExhausted || st3.ConsecutiveFailures != 3 {
		t.Fatalf("expected PhaseExhausted after 3 attempts, got phase=%s failures=%d", st3.Phase, st3.ConsecutiveFailures)
	}

	// Duplicate trigger with the same failing revision "rev-1" must be suppressed (not spin forever)
	supRec, err := eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-1"))
	if err != nil || !supRec.SuppressedByTerminalRevision {
		t.Fatalf("expected exhausted revision trigger to be suppressed, got %+v (%v)", supRec, err)
	}

	// 2. Submitting a NEW DesiredRevision ("rev-2") immediately recovers from PhaseExhausted!
	mode.Store("recheck")
	if _, err := eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-2")); err != nil {
		t.Fatal(err)
	}
	st4 := waitForAttempts(4)
	if st4.Phase != reconcile.PhaseDelayed || st4.ConsecutiveFailures != 0 {
		t.Fatalf("expected RecheckAfter to reset ConsecutiveFailures=0 and enter PhaseDelayed, got phase=%s failures=%d", st4.Phase, st4.ConsecutiveFailures)
	}

	// Advance clock by 50ms -> Attempt 5 runs and converges!
	mode.Store("converge")
	clock.Advance(50 * time.Millisecond)
	st5 := waitForAttempts(5)
	if st5.Phase != reconcile.PhaseConverged || st5.ObservedRevision != "obs-rev-2" {
		t.Fatalf("expected PhaseConverged at obs-rev-2, got phase=%s obs=%s", st5.Phase, st5.ObservedRevision)
	}

	// 3. Permanent failure on rev-3 stops immediately after 1 attempt, and recovers on rev-4
	mode.Store("permanent")
	_, _ = eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-3"))
	st6 := waitForAttempts(6)
	if st6.Phase != reconcile.PhaseFailedPermanent {
		t.Fatalf("expected PhaseFailedPermanent on permanent error, got %s", st6.Phase)
	}
	mode.Store("converge")
	_, _ = eng.Trigger(ctx, key, reconcile.WithTriggerDesiredRevision("rev-4"))
	st7 := waitForAttempts(7)
	if st7.Phase != reconcile.PhaseConverged || st7.ObservedRevision != "obs-rev-4" {
		t.Fatalf("expected recovery to PhaseConverged on rev-4, got phase=%s obs=%s", st7.Phase, st7.ObservedRevision)
	}
}

func TestBlockedPrerequisitesAndAutomaticDependentRetrigger(t *testing.T) {
	ctx := context.Background()
	vpcKey := reconcile.NewKey("prod", "network", "vpc-main")
	subnetKey := reconcile.NewKey("prod", "network", "subnet-app")

	var vpcReady atomic.Bool
	subnetConverged := make(chan struct{})

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:       "prerequisite-test",
		MaxWorkers: 2,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			if attempt.Key == vpcKey {
				vpcReady.Store(true)
				return reconcile.Converged("vpc-v1"), nil
			}
			if !vpcReady.Load() {
				return attempt.WaitOnPrerequisite(vpcKey, "waiting_for_vpc_main", 0), nil
			}
			close(subnetConverged)
			return reconcile.Converged("subnet-v1"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// Trigger subnet first while VPC is not ready -> transitions to PhaseBlocked with 0 failures
	sum, err := eng.ReconcileSync(ctx, subnetKey)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Phase != reconcile.PhaseBlocked || sum.Outcome != reconcile.OutcomeBlocked {
		t.Fatalf("expected subnet to be PhaseBlocked, got %+v", sum)
	}

	// Now trigger VPC -> when VPC converges, subnet is automatically retriggered and converges!
	if _, err := eng.Trigger(ctx, vpcKey); err != nil {
		t.Fatal(err)
	}
	select {
	case <-subnetConverged:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for blocked dependent subnetKey to be automatically retriggered when vpcKey converged")
	}
}

func TestUncooperativeCallbackAndShutdownPolicies(t *testing.T) {
	ctx := context.Background()
	stuckKey := reconcile.SimpleKey("stuck-resource")
	healthyKey := reconcile.SimpleKey("healthy-resource")

	callbackEntered := make(chan struct{})
	releaseStuckCallback := make(chan struct{})
	var stuckKeyConcurrency atomic.Int32
	var maxStuckKeyConcurrency atomic.Int32

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:           "uncooperative-test",
		MaxWorkers:     2,
		AttemptTimeout: 30 * time.Millisecond,
		ShutdownPolicy: reconcile.ShutdownCancelInFlight,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			if attempt.Key == stuckKey {
				cur := stuckKeyConcurrency.Add(1)
				for {
					prev := maxStuckKeyConcurrency.Load()
					if cur <= prev || maxStuckKeyConcurrency.CompareAndSwap(prev, cur) {
						break
					}
				}
				defer stuckKeyConcurrency.Add(-1)

				select {
				case <-callbackEntered:
				default:
					close(callbackEntered)
				}
				// Uncooperative callback: deliberately ignores ctx.Done() until releaseStuckCallback closes!
				<-releaseStuckCallback
				return reconcile.Converged("finally-done"), nil
			}
			return reconcile.Converged("healthy-ok"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.Trigger(ctx, stuckKey); err != nil {
		t.Fatal(err)
	}
	<-callbackEntered

	// Wait for AttemptTimeout (30ms) to elapse while callback is still blocked
	time.Sleep(50 * time.Millisecond)

	// Triggering stuckKey again while the uncooperative callback is still running MUST NOT
	// start a second concurrent callback for stuckKey!
	for i := 0; i < 10; i++ {
		_, _ = eng.Trigger(ctx, stuckKey, reconcile.WithReason("duplicate_while_stuck"))
	}

	// Healthy key can still run on Worker 2!
	hSum, err := eng.ReconcileSync(ctx, healthyKey)
	if err != nil || hSum.Outcome != reconcile.OutcomeConverged {
		t.Fatalf("expected healthyKey to converge on remaining worker, got %+v (%v)", hSum, err)
	}

	// Inspect stuckKey: must report Active=true and Stuck=true
	st, ok := eng.InspectKey(stuckKey)
	if !ok || !st.Active || !st.Stuck {
		t.Fatalf("expected stuckKey to report Active=true Stuck=true, got %+v", st)
	}
	if maxStuckKeyConcurrency.Load() != 1 {
		t.Fatalf("uncooperative callback caused concurrent execution for same key: %d", maxStuckKeyConcurrency.Load())
	}

	// Call Shutdown with a short deadline while stuckKey is still uncooperative
	shutCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	rep, shutErr := eng.Shutdown(shutCtx)
	if !errors.Is(shutErr, reconcile.ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout when uncooperative callback outlives shutdown deadline, got %v", shutErr)
	}
	if rep == nil || rep.CompletedCleanly || rep.InFlightAtExit != 1 || len(rep.StuckKeys) != 1 || rep.StuckKeys[0] != stuckKey {
		t.Fatalf("unexpected ShutdownReport for stuck callback: %+v", rep)
	}

	// Now unblock the stuck callback so the goroutine exits cleanly after test
	close(releaseStuckCallback)
}

func TestPanicRecoveryAndUncertainExternalEffectCrashRecovery(t *testing.T) {
	ctx := context.Background()
	ledgerPath := filepath.Join(t.TempDir(), "effects.wal")

	ledger1, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
		Path:                ledgerPath,
		CompactionThreshold: 4,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify single-writer lock rejects second open on the same path
	if _, lockErr := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{Path: ledgerPath}); !errors.Is(lockErr, reconcile.ErrLedgerLocked) {
		t.Fatalf("expected ErrLedgerLocked on second open, got %v", lockErr)
	}

	keyPanic := reconcile.SimpleKey("panic-resource")
	keyCrash := reconcile.SimpleKey("payment-webhook-endpoint")

	var externalMutations atomic.Int32
	var createdEndpointID atomic.Value

	eng1, err := reconcile.NewEngine(reconcile.Config{
		Name:         "crash-and-panic-engine",
		MaxWorkers:   2,
		EffectLedger: ledger1,
		PanicPolicy:  reconcile.PanicFailPermanent,
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			if attempt.Key == keyPanic {
				panic("unexpected nil pointer in user handler")
			}
			// Begin non-idempotent external mutation
			_, err := attempt.BeginEffect(reconcile.EffectIntent{
				Step:            "register-webhook",
				Incarnation:     "inc-1",
				DesiredRevision: "rev-1",
			})
			if err != nil {
				return reconcile.Result{}, err
			}
			// Simulate external mutation succeeding, followed by an interruption/timeout BEFORE guard.Commit!
			externalMutations.Add(1)
			createdEndpointID.Store("wh_ext_9001")
			return reconcile.Result{}, context.DeadlineExceeded
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng1.Start(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Verify panic recovery captures PanicError, keeps worker alive, and marks PhaseFailedPermanent
	pSum, err := eng1.ReconcileSync(ctx, keyPanic)
	if err != nil {
		t.Fatal(err)
	}
	if pSum.Phase != reconcile.PhaseFailedPermanent || eng1.Stats().PanicsRecovered != 1 {
		t.Fatalf("expected PhaseFailedPermanent and PanicsRecovered=1, got phase=%s panics=%d", pSum.Phase, eng1.Stats().PanicsRecovered)
	}

	// 2. Run keyCrash which leaves the external effect uncommitted -> transitions to PhaseUncertain!
	cSum, err := eng1.ReconcileSync(ctx, keyCrash, reconcile.WithTriggerIncarnation("inc-1"), reconcile.WithTriggerDesiredRevision("rev-1"))
	if err != nil {
		t.Fatal(err)
	}
	if cSum.Phase != reconcile.PhaseUncertain || cSum.Outcome != reconcile.OutcomeUncertain {
		t.Fatalf("expected PhaseUncertain when attempt fails before EffectGuard.Commit, got %+v", cSum)
	}
	if externalMutations.Load() != 1 {
		t.Fatalf("expected 1 external mutation call, got %d", externalMutations.Load())
	}

	// Shut down eng1 (closing ledger1) and simulate process restart with a fresh Engine & reopened FileEffectLedger!
	_, _ = eng1.Shutdown(ctx)

	ledger2, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
		Path: ledgerPath,
	})
	if err != nil {
		t.Fatalf("reopen FileEffectLedger failed: %v", err)
	}

	eng2, err := reconcile.NewEngine(reconcile.Config{
		Name:         "restarted-engine",
		MaxWorkers:   2,
		EffectLedger: ledger2,
		EffectVerifier: func(_ context.Context, key reconcile.Key, effect reconcile.EffectRecord) (reconcile.EffectResolution, string, map[string]string, error) {
			if key == keyCrash && effect.Step == "register-webhook" {
				if id, ok := createdEndpointID.Load().(string); ok && id != "" {
					return reconcile.ResolutionConfirmedApplied, id, map[string]string{"verified": "true"}, nil
				}
			}
			return reconcile.ResolutionStillUncertain, "", nil, nil
		},
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			opID := reconcile.DeriveOperationID(attempt.Key, "inc-1", "rev-1", "register-webhook")
			if comp, ok := attempt.CompletedEffect(opID); ok && comp.Status.IsConfirmedCompleted() {
				// Effect was already confirmed completed by recovery verification — do NOT mutate again!
				return reconcile.Converged(comp.ExternalRef, reconcile.WithDesiredRevision("rev-1"), reconcile.WithResultIncarnation("inc-1")), nil
			}
			// If it wasn't completed, it would call BeginEffect here
			guard, err := attempt.BeginEffect(reconcile.EffectIntent{
				OperationID:     opID,
				Step:            "register-webhook",
				Incarnation:     "inc-1",
				DesiredRevision: "rev-1",
			})
			if err != nil {
				return reconcile.Result{}, err
			}
			externalMutations.Add(1)
			_ = guard.Commit("wh_ext_duplicate", nil)
			return reconcile.Converged("wh_ext_duplicate"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng2.Shutdown(ctx)

	recRep, err := eng2.Recover(ctx)
	if err != nil {
		t.Fatalf("Recover failed: %v", err)
	}
	if recRep.UncertainEffectsRecovered != 1 {
		t.Fatalf("expected 1 uncertain effect recovered from disk, got %+v", recRep)
	}

	// Wait for recovered keyCrash to be verified and converge without re-running externalMutations
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, ok := eng2.InspectKey(keyCrash)
		if ok && st.Phase == reconcile.PhaseConverged && st.ObservedRevision == "wh_ext_9001" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	stFinal, ok := eng2.InspectKey(keyCrash)
	if !ok || stFinal.Phase != reconcile.PhaseConverged || stFinal.ObservedRevision != "wh_ext_9001" {
		t.Fatalf("expected keyCrash to converge to wh_ext_9001 after recovery verification, got %+v", stFinal)
	}
	if externalMutations.Load() != 1 {
		t.Fatalf("external side effect was replayed after uncertain recovery: externalMutations = %d, want 1", externalMutations.Load())
	}
}

func TestSourceDisconnectionMissedNotificationCatchupAndPeriodicResync(t *testing.T) {
	ctx := context.Background()
	src := reconcile.NewChannelSource("cluster-watch", 64)

	var mu sync.Mutex
	desired := map[reconcile.Key]string{
		reconcile.SimpleKey("node-1"): "v1",
		reconcile.SimpleKey("node-2"): "v1",
	}
	observed := map[reconcile.Key]string{
		reconcile.SimpleKey("node-1"): "v1",
		reconcile.SimpleKey("node-2"): "v1",
	}

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:       "drift-and-source-recovery",
		MaxWorkers: 2,
		Resync: reconcile.ResyncConfig{
			PageSize:         1,
			MaxKeysPerResync: 10,
			Enumerator: reconcile.KeyEnumeratorFunc(func(_ context.Context, cursor string, _ int) (reconcile.KeyPage, error) {
				switch cursor {
				case "":
					return reconcile.KeyPage{Keys: []reconcile.Key{reconcile.SimpleKey("node-1")}, NextCursor: "page2"}, nil
				case "page2":
					return reconcile.KeyPage{Keys: []reconcile.Key{reconcile.SimpleKey("node-2")}, NextCursor: ""}, nil
				default:
					return reconcile.KeyPage{}, nil
				}
			}),
		},
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			mu.Lock()
			des := desired[attempt.Key]
			obs := observed[attempt.Key]
			if obs != des {
				observed[attempt.Key] = des
				mu.Unlock()
				return reconcile.Progressed(0, "healed_drift"), nil
			}
			mu.Unlock()
			return reconcile.Converged(obs, reconcile.WithDesiredRevision(des)), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.RegisterSource(src); err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// Introduce out-of-band drift on node-2 and simulate a source disconnection (so notification was missed)
	mu.Lock()
	observed[reconcile.SimpleKey("node-2")] = "corrupted-drift-value"
	desired[reconcile.SimpleKey("node-1")] = "v2"
	mu.Unlock()

	src.SimulateDisconnect(errors.New("watch stream EOF"))

	// Wait for source to reconnect and trigger automatic catch-up resync that heals both node-1 and node-2
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok1 := observed[reconcile.SimpleKey("node-1")] == "v2"
		ok2 := observed[reconcile.SimpleKey("node-2")] == "v1"
		mu.Unlock()
		if ok1 && ok2 && eng.Stats().ResyncRuns >= 1 {
			statuses := eng.SourceStatuses()
			if len(statuses) != 1 || statuses[0].DisconnectCount < 1 {
				t.Fatalf("expected source disconnect to be recorded in SourceStatuses, got %+v", statuses)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for catch-up resync after source disconnect (resyncRuns=%d)", eng.Stats().ResyncRuns)
}

func TestExternalConsumerStandaloneReconcileImport(t *testing.T) {
	primDir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	extDir := t.TempDir()

	goMod := fmt.Sprintf(`module example.com/external-reconcile-consumer

go 1.27

require github.com/ericsonweah/rawgo/primitives/reconcile v0.1.0

replace github.com/ericsonweah/rawgo/primitives/reconcile => %s
`, primDir)

	mainTest := `package main

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func TestExternalConsumerReconcile(t *testing.T) {
	ctx := context.Background()
	eng, err := reconcile.NewEngine(reconcile.DefaultConfig(func(_ context.Context, a *reconcile.Attempt) (reconcile.Result, error) {
		return reconcile.Converged("rev-1"), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	sum, err := eng.ReconcileSync(ctx, reconcile.NewKey("acme", "dns", "api.acme.test"))
	if err != nil {
		t.Fatal(err)
	}
	if sum.Outcome != reconcile.OutcomeConverged || sum.ObservedRevision != "rev-1" {
		t.Fatalf("unexpected summary: %+v", sum)
	}
}
`
	if err := os.WriteFile(filepath.Join(extDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "consumer_test.go"), []byte(mainTest), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-v", "./...")
	cmd.Dir = extDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external consumer test failed: %v\n%s", err, string(out))
	}
}

func TestRetryBudgetSlidingWindowAndShutdownDrainPolicies(t *testing.T) {
	ctx := context.Background()
	clock := reconcile.NewManualClock(time.Date(2026, 11, 6, 4, 0, 0, 0, time.UTC))

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:       "retry-budget-engine",
		MaxWorkers: 1,
		Clock:      clock,
		Retry: reconcile.RetryPolicy{
			InitialBackoff:         10 * time.Millisecond,
			MaxBackoff:             100 * time.Millisecond,
			Multiplier:             2.0,
			MaxAttemptsPerRevision: 10,
			Budget: &reconcile.RetryBudgetConfig{
				Window:              time.Minute,
				MaxRetriesPerWindow: 2, // Only 2 retries permitted per 1-minute window
			},
		},
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			return reconcile.TransientError(errors.New("downstream outage")), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	// Key 1 consumes the 2 retries in the window, then on its 3rd failure exhausts the retry budget!
	k := reconcile.SimpleKey("budget-key")
	_, _ = eng.Trigger(ctx, k)

	waitAttempt := func(want int) reconcile.KeyStatus {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			st, ok := eng.InspectKey(k)
			if ok && !st.Active && st.AttemptCount >= want {
				return st
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for AttemptCount=%d", want)
		return reconcile.KeyStatus{}
	}

	_ = waitAttempt(1) // consumes retry budget token 1/2
	clock.Advance(10 * time.Millisecond)
	_ = waitAttempt(2) // consumes retry budget token 2/2
	clock.Advance(20 * time.Millisecond)
	st3 := waitAttempt(3) // 3rd failure exceeds MaxRetriesPerWindow=2 -> PhaseExhausted!
	if st3.Phase != reconcile.PhaseExhausted || eng.Stats().RetryBudgetExhaustions != 1 {
		t.Fatalf("expected PhaseExhausted due to RetryBudgetExhaustions=1, got phase=%s budgetExhaustions=%d",
			st3.Phase, eng.Stats().RetryBudgetExhaustions)
	}

	// Test ShutdownDrainPending: enqueue 5 items while worker is paused, then call ShutdownWithPolicy(ShutdownDrainPending)
	gate := make(chan struct{})
	var drained atomic.Int32
	engDrain, err := reconcile.NewEngine(reconcile.Config{
		Name:           "drain-pending-engine",
		MaxWorkers:     1,
		ShutdownPolicy: reconcile.ShutdownDrainPending,
		Handler: func(_ context.Context, _ *reconcile.Attempt) (reconcile.Result, error) {
			<-gate
			drained.Add(1)
			return reconcile.Converged("ok"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := engDrain.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		_, _ = engDrain.Trigger(ctx, reconcile.SimpleKey(fmt.Sprintf("drain-%d", i)))
	}
	close(gate)
	rep, err := engDrain.ShutdownWithPolicy(ctx, reconcile.ShutdownDrainPending)
	if err != nil {
		t.Fatalf("ShutdownDrainPending failed: %v", err)
	}
	if !rep.CompletedCleanly || drained.Load() != 4 {
		t.Fatalf("expected all 4 pending items to drain cleanly, got drained=%d rep=%+v", drained.Load(), rep)
	}
}

func TestFileEffectLedgerCorruptionMatrixAndStaleObservationWatermarks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ledgerFile := filepath.Join(dir, "corrupt_check.wal")

	// 1. Write a valid record, then append an uncommitted torn EOF line (no newline / partial JSON)
	l1, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{Path: ledgerFile})
	if err != nil {
		t.Fatal(err)
	}
	rec := reconcile.EffectRecord{
		Key:         reconcile.SimpleKey("res-a"),
		OperationID: "op-1",
		Step:        "step-1",
		StartedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}
	if err := l1.RecordBegin(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := l1.Close(); err != nil {
		t.Fatal(err)
	}

	// Append torn uncommitted tail at EOF
	f, err := os.OpenFile(ledgerFile, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`{"v":1,"seq":99,"op":"record"`))
	_ = f.Close()

	// Reopening with default StrictTornTail=false must truncate the torn tail and preserve rec
	l2, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{Path: ledgerFile})
	if err != nil {
		t.Fatalf("expected torn EOF tail to be truncated cleanly on open, got %v", err)
	}
	if _, ok := l2.GetActiveOrUncertain(reconcile.SimpleKey("res-a")); !ok {
		t.Fatal("expected committed record res-a to survive torn EOF truncation")
	}
	_ = l2.Close()

	// Corrupt interior line (followed by newline and another line) -> must fail closed with ErrCorruptLedger!
	raw, err := os.ReadFile(ledgerFile)
	if err != nil {
		t.Fatal(err)
	}
	corrupted := append([]byte(`{"v":1,"seq":1,"op":"record","crc":12345}`+"\n"), raw...)
	if err := os.WriteFile(ledgerFile, corrupted, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{Path: ledgerFile}); !errors.Is(err, reconcile.ErrCorruptLedger) {
		t.Fatalf("expected ErrCorruptLedger on interior CRC corruption, got %v", err)
	}

	// 2. Verify stale observation watermark rejection in NewTypedHandler
	clock := reconcile.NewManualClock(time.Date(2026, 11, 6, 5, 0, 0, 0, time.UTC))
	var obsWatermark atomic.Uint64
	obsWatermark.Store(5) // Stale (< MinObservationWatermark=10) on first attempt

	handler, err := reconcile.NewTypedHandler(reconcile.TypedControllerSpec[string, string]{
		LoadDesired: func(_ context.Context, _ reconcile.Key) (reconcile.DesiredState[string], error) {
			return reconcile.DesiredState[string]{
				Lifecycle:               reconcile.DesiredPresent,
				Revision:                "rev-10",
				MinObservationWatermark: 10,
				Spec:                    "ready",
			}, nil
		},
		ObserveActual: func(_ context.Context, _ reconcile.Key) (reconcile.ObservedState[string], error) {
			wm := obsWatermark.Load()
			obsWatermark.Store(10) // Next observation is fresh!
			return reconcile.ObservedState[string]{
				Exists:     true,
				Version:    "v10",
				ObservedAt: clock.Now(),
				Watermark:  wm,
				State:      "ready",
			}, nil
		},
		Compare: func(des, obs string) reconcile.DriftReport {
			return reconcile.DriftReport{Converged: des == obs}
		},
		Actuate: func(_ context.Context, _ *reconcile.Attempt, _ reconcile.DesiredState[string], _ reconcile.ObservedState[string], _ reconcile.DriftReport) (reconcile.ActuationResult[string], error) {
			return reconcile.ActuationResult[string]{Action: reconcile.ActionNone}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:                    "stale-obs-engine",
		MaxWorkers:              1,
		Clock:                   clock,
		MinAttemptInterval:      0,
		MaxObservationStaleness: time.Minute,
		Handler:                 handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer eng.Shutdown(ctx)

	_, _ = eng.Trigger(ctx, reconcile.SimpleKey("watermark-res"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		clock.Advance(5 * time.Millisecond)
		st, ok := eng.InspectKey(reconcile.SimpleKey("watermark-res"))
		if ok && st.Phase == reconcile.PhaseConverged {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if eng.Stats().StaleObservationsRejected != 1 {
		t.Fatalf("expected StaleObservationsRejected=1, got %d", eng.Stats().StaleObservationsRejected)
	}
}

func TestSagaOrchestratorForwardReverseCompensationPivotPointOfNoReturnIdempotencyAndReplay(t *testing.T) {
	ctx := context.Background()
	orch := reconcile.NewSagaOrchestrator(reconcile.NewMemorySagaStore())

	var (
		orderCalls       atomic.Int32
		paymentCalls     atomic.Int32
		inventoryCalls   atomic.Int32
		captureCalls     atomic.Int32
		fulfillmentCalls atomic.Int32

		failInventoryForward  atomic.Bool
		failPaymentCompensate atomic.Bool
		failPostPivot         atomic.Bool
	)

	var compOrderMu sync.Mutex
	var compSequence []string

	def := reconcile.NewSaga("checkout_order").
		WithDescription("Distributed checkout saga with compensatable pre-pivot steps, pivot capture, and post-pivot fulfillment").
		AddStep(reconcile.SagaStep{
			Name:        "create_order",
			Description: "Create pending order record",
			Forward: func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				orderCalls.Add(1)
				return map[string]any{
					"order_id": "ord_" + sc.GetString("cart_id"),
				}, nil
			},
			Compensate: func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				compOrderMu.Lock()
				compSequence = append(compSequence, "create_order")
				compOrderMu.Unlock()
				return map[string]any{
					"canceled_order_id": sc.GetString("order_id"),
				}, nil
			},
		}).
		AddStep(reconcile.SagaStep{
			Name:        "authorize_payment",
			Description: "Place temporary hold on customer card",
			Forward: func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				paymentCalls.Add(1)
				return map[string]any{
					"auth_id": "auth_" + sc.GetString("order_id"),
				}, nil
			},
			Compensate: func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				if failPaymentCompensate.Load() {
					return nil, errors.New("payment gateway void endpoint temporarily unavailable")
				}
				compOrderMu.Lock()
				compSequence = append(compSequence, "authorize_payment")
				compOrderMu.Unlock()
				return map[string]any{
					"voided_auth_id": sc.GetString("auth_id"),
				}, nil
			},
		}).
		AddStep(reconcile.SagaStep{
			Name:        "reserve_inventory",
			Description: "Reserve warehouse stock",
			Forward: func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				inventoryCalls.Add(1)
				if failInventoryForward.Load() {
					return nil, errors.New("insufficient inventory for SKU")
				}
				return map[string]any{
					"reservation_id": "rsv_" + sc.GetString("order_id"),
				}, nil
			},
			Compensate: func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
				compOrderMu.Lock()
				compSequence = append(compSequence, "reserve_inventory")
				compOrderMu.Unlock()
				return map[string]any{
					"released_reservation_id": sc.GetString("reservation_id"),
				}, nil
			},
		}).
		PivotStep("capture_payment", func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			captureCalls.Add(1)
			return map[string]any{
				"capture_id": "cap_" + sc.GetString("auth_id"),
			}, nil
		}).
		PostPivotStep("dispatch_fulfillment", func(_ context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			fulfillmentCalls.Add(1)
			if failPostPivot.Load() {
				return nil, errors.New("warehouse fulfillment queue timeout")
			}
			return map[string]any{
				"shipment_id": "shp_" + sc.GetString("order_id"),
			}, nil
		}, 1)

	if err := orch.RegisterSaga(def); err != nil {
		t.Fatalf("RegisterSaga: %v", err)
	}

	// 1. Happy path + idempotent duplicate execution by SagaID
	exec1, err := orch.Execute(ctx, "checkout_order", map[string]any{"cart_id": "101"}, reconcile.WithSagaID("saga_happy_101"), reconcile.WithSagaTenantID("tenant_acme"))
	if err != nil {
		t.Fatalf("Execute happy path failed: %v", err)
	}
	if exec1.Status != reconcile.SagaStatusCompleted || !exec1.PivotPassed {
		t.Fatalf("expected completed saga with PivotPassed=true, got %+v", exec1)
	}
	if exec1.State["shipment_id"] != "shp_ord_101" {
		t.Fatalf("expected shipment_id=shp_ord_101 in saga state, got %+v", exec1.State)
	}

	// Re-calling Execute with the same SagaID must return the completed execution idempotently without re-running steps!
	exec1Dup, err := orch.Execute(ctx, "checkout_order", map[string]any{"cart_id": "101"}, reconcile.WithSagaID("saga_happy_101"))
	if err != nil {
		t.Fatalf("Execute duplicate SagaID failed: %v", err)
	}
	if exec1Dup.SagaID != "saga_happy_101" || orderCalls.Load() != 1 || captureCalls.Load() != 1 {
		t.Fatalf("expected idempotent hit without re-running steps, got orderCalls=%d captureCalls=%d", orderCalls.Load(), captureCalls.Load())
	}

	// 2. Pre-pivot failure at step 3 ("reserve_inventory") + transient compensation failure + replay to SagaStatusCompensated
	failInventoryForward.Store(true)
	failPaymentCompensate.Store(true)
	compOrderMu.Lock()
	compSequence = nil
	compOrderMu.Unlock()

	exec2, err := orch.Execute(ctx, "checkout_order", map[string]any{"cart_id": "202"}, reconcile.WithSagaID("saga_comp_202"))
	if err == nil || !errors.Is(err, reconcile.ErrSagaCompensationFailed) {
		t.Fatalf("expected ErrSagaCompensationFailed when authorize_payment compensation fails, got err=%v status=%s", err, exec2.Status)
	}
	if exec2.Status != reconcile.SagaStatusCompensationFailed {
		t.Fatalf("expected SagaStatusCompensationFailed, got %s", exec2.Status)
	}

	// Recover payment void endpoint and replay/resume compensation!
	failPaymentCompensate.Store(false)
	exec2Replayed, err := orch.Replay(ctx, "saga_comp_202")
	if err != nil {
		t.Fatalf("Replay compensation failed: %v", err)
	}
	if exec2Replayed.Status != reconcile.SagaStatusCompensated {
		t.Fatalf("expected SagaStatusCompensated after replay, got %s", exec2Replayed.Status)
	}
	compOrderMu.Lock()
	gotCompSeq := append([]string(nil), compSequence...)
	compOrderMu.Unlock()
	if len(gotCompSeq) != 2 || gotCompSeq[0] != "authorize_payment" || gotCompSeq[1] != "create_order" {
		t.Fatalf("expected strict reverse-order compensation [authorize_payment, create_order], got %v", gotCompSeq)
	}

	// 3. Post-pivot failure ("dispatch_fulfillment") -> refuses backward compensation (ErrSagaPivotPassed) and resumes forward without re-running pre-pivot or pivot steps!
	failInventoryForward.Store(false)
	failPostPivot.Store(true)
	beforeCaptureCalls := captureCalls.Load()
	beforeOrderCalls := orderCalls.Load()

	exec3, err := orch.Execute(ctx, "checkout_order", map[string]any{"cart_id": "303"}, reconcile.WithSagaID("saga_pivot_303"))
	if !errors.Is(err, reconcile.ErrSagaPostPivotFailed) {
		t.Fatalf("expected ErrSagaPostPivotFailed on post-pivot failure, got %v", err)
	}
	if exec3.Status != reconcile.SagaStatusFailedPostPivot || !exec3.PivotPassed {
		t.Fatalf("expected SagaStatusFailedPostPivot with PivotPassed=true, got %+v", exec3)
	}
	if captureCalls.Load() != beforeCaptureCalls+1 || orderCalls.Load() != beforeOrderCalls+1 {
		t.Fatalf("expected capture and order steps to run once before post-pivot failure")
	}

	// Attempting backward compensation after pivot passed must return ErrSagaPivotPassed!
	if _, compErr := orch.Compensate(ctx, "saga_pivot_303", "manual rollback attempt"); !errors.Is(compErr, reconcile.ErrSagaPivotPassed) {
		t.Fatalf("expected ErrSagaPivotPassed when compensating post-pivot saga, got %v", compErr)
	}

	// Recover fulfillment queue and Resume forward! Pre-pivot and pivot steps must NOT re-execute!
	failPostPivot.Store(false)
	exec3Resumed, err := orch.Resume(ctx, "saga_pivot_303")
	if err != nil {
		t.Fatalf("Resume post-pivot saga failed: %v", err)
	}
	if exec3Resumed.Status != reconcile.SagaStatusCompleted {
		t.Fatalf("expected SagaStatusCompleted after post-pivot resume, got %s", exec3Resumed.Status)
	}
	if captureCalls.Load() != beforeCaptureCalls+1 || orderCalls.Load() != beforeOrderCalls+1 {
		t.Fatalf("expected pre-pivot and pivot steps NOT to re-execute during post-pivot resume, got captureCalls=%d orderCalls=%d",
			captureCalls.Load()-beforeCaptureCalls, orderCalls.Load()-beforeOrderCalls)
	}
	if exec3Resumed.State["shipment_id"] != "shp_ord_303" {
		t.Fatalf("expected shipment_id=shp_ord_303 after resume, got %+v", exec3Resumed.State)
	}
}


