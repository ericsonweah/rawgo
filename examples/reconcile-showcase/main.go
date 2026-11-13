package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

// MinimalReport summarizes the minimal standalone convergence + drift recovery demonstration.
type MinimalReport struct {
	InitialConvergedRevision string
	DriftedObservedValue     int
	RepairedRevision         string
	TotalAttempts            uint64
	CleanShutdown            bool
}

// RunMinimalExample demonstrates an ordinary Go application using rawgo-reconcile
// directly without MVC to converge desired state, detect out-of-band drift, and shut down cleanly.
func RunMinimalExample(ctx context.Context) (MinimalReport, error) {
	var mu sync.Mutex
	desiredReplicas := 3
	desiredRev := "rev-1"
	observedReplicas := 0
	observedRev := "none"

	key := reconcile.NewKey("prod", "WorkerPool", "billing-workers")

	cfg := reconcile.DefaultConfig(func(ctx context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		mu.Lock()
		dRep := desiredReplicas
		dRev := desiredRev
		oRep := observedReplicas
		oRev := observedRev
		mu.Unlock()

		if oRep == dRep && oRev == dRev {
			return reconcile.Converged(oRev,
				reconcile.WithDesiredRevision(dRev),
				reconcile.WithNote("worker pool matches desired replicas"),
			), nil
		}

		// Apply bounded idempotent state convergence step
		mu.Lock()
		observedReplicas = dRep
		observedRev = dRev
		mu.Unlock()

		return reconcile.Progressed(0, "scaled worker pool to desired replica count",
			reconcile.WithDesiredRevision(dRev),
		), nil
	})
	cfg.Name = "minimal-worker-pool-reconciler"
	cfg.MaxWorkers = 2
	cfg.MinAttemptInterval = time.Millisecond
	cfg.Resync = reconcile.ResyncConfig{
		PageSize: 16,
		Enumerator: reconcile.KeyEnumeratorFunc(func(ctx context.Context, cursor string, limit int) (reconcile.KeyPage, error) {
			return reconcile.KeyPage{Keys: []reconcile.Key{key}}, nil
		}),
	}

	eng, err := reconcile.NewEngine(cfg)
	if err != nil {
		return MinimalReport{}, err
	}
	if err := eng.Start(ctx); err != nil {
		return MinimalReport{}, err
	}

	// 1. Trigger initial convergence
	if _, err := eng.Trigger(ctx, key,
		reconcile.WithTriggerDesiredRevision("rev-1"),
		reconcile.WithReason("initial_boot"),
	); err != nil {
		_, _ = eng.Shutdown(ctx)
		return MinimalReport{}, err
	}
	if err := waitUntilConverged(ctx, eng, key, "rev-1"); err != nil {
		_, _ = eng.Shutdown(ctx)
		return MinimalReport{}, err
	}

	// 2. Simulate out-of-band external drift (an instance terminated externally)
	mu.Lock()
	observedReplicas = 1
	observedRev = "drifted-out-of-band"
	driftedVal := observedReplicas
	mu.Unlock()

	// 3. Run drift-detection resynchronization and wait for repair
	if _, err := eng.RunResync(ctx); err != nil {
		_, _ = eng.Shutdown(ctx)
		return MinimalReport{}, err
	}
	if err := waitUntilObservedMatches(ctx, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return observedReplicas == 3 && observedRev == "rev-1"
	}); err != nil {
		_, _ = eng.Shutdown(ctx)
		return MinimalReport{}, err
	}

	st := eng.Stats()
	shRep, shErr := eng.Shutdown(ctx)
	if shErr != nil {
		return MinimalReport{}, shErr
	}

	return MinimalReport{
		InitialConvergedRevision: "rev-1",
		DriftedObservedValue:     driftedVal,
		RepairedRevision:         "rev-1",
		TotalAttempts:            st.AttemptsStarted,
		CleanShutdown:            shRep.CompletedCleanly,
	}, nil
}

// ScenarioReport summarizes the multi-resource edge routing & certificate workflow.
type ScenarioReport struct {
	CertConverged             bool
	RouteBlockedThenWoken     bool
	UncertainHealedIdempotent bool
	TotalCloudMutations       int32
	CoalescedTriggers         uint64
	DriftRepaired             bool
	PermanentFailureHalted    bool
	RecoveredOnNewRevision    bool
	DeletedAndRecreated       bool
	StaleIncarnationFenced    bool
	CleanShutdown             bool
}

type routeDesired struct {
	Incarnation string
	Revision    string
	CertName    string
	Host        string
	Weight      int
	Deleting    bool
	InvalidSpec bool
}

type routeObserved struct {
	Exists       bool
	Incarnation  string
	Revision     string
	Host         string
	Weight       int
	ExternalID   string
	LastOpID     string
	FinalizerSet bool
}

// RunEdgeRoutingScenario exercises realistic multi-resource reconciliation:
//   - Blocked prerequisite (IngressRoute waits on TLSCertificate) & automatic dependent wakeup
//   - External side-effect timeout -> PhaseUncertain -> EffectVerifier healing without duplicate cloud mutation
//   - Trigger coalescing and desired-state update during an active attempt
//   - Out-of-band drift detection and repair via RunResync
//   - Permanent failure halting retries on bad config + automatic recovery on new revision
//   - Finalizer-aware deletion + recreation under a new incarnation UID + fencing of retired incarnation
func RunEdgeRoutingScenario(ctx context.Context) (ScenarioReport, error) {
	var rep ScenarioReport

	tmpDir, err := os.MkdirTemp("", "rawgo-reconcile-showcase-*")
	if err != nil {
		return rep, err
	}
	defer os.RemoveAll(tmpDir)

	ledger, err := reconcile.OpenFileEffectLedger(reconcile.FileEffectLedgerOptions{
		Path:                filepath.Join(tmpDir, "effects.ndjson"),
		CompactionThreshold: 64,
	})
	if err != nil {
		return rep, err
	}

	certKey := reconcile.NewKey("prod", "TLSCertificate", "edge-tls")
	routeKey := reconcile.NewKey("prod", "IngressRoute", "checkout-route")

	var mu sync.Mutex
	certReady := false
	certRev := "cert-v1"

	desiredRoute := routeDesired{
		Incarnation: "uid-route-1",
		Revision:    "rev-1",
		CertName:    "edge-tls",
		Host:        "checkout.rawgo.local",
		Weight:      100,
	}
	var observedRoute routeObserved
	var cloudMutations atomic.Int32
	failFirstProvisionWithTimeout := true

	var blockedObserved atomic.Bool

	cfg := reconcile.DefaultConfig(func(ctx context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		switch attempt.Key.Kind {
		case "TLSCertificate":
			mu.Lock()
			ready := certReady
			rev := certRev
			mu.Unlock()
			if !ready {
				mu.Lock()
				certReady = true
				mu.Unlock()
				return reconcile.Progressed(0, "issued TLS certificate from CA",
					reconcile.WithDesiredRevision(rev),
				), nil
			}
			return reconcile.Converged(rev,
				reconcile.WithDesiredRevision(rev),
				reconcile.WithNote("TLS certificate active"),
			), nil

		case "IngressRoute":
			mu.Lock()
			d := desiredRoute
			o := observedRoute
			cReady := certReady
			mu.Unlock()

			if err := attempt.VerifyIncarnation(d.Incarnation); err != nil {
				return reconcile.Result{}, err
			}

			// Handle deletion with finalizer cleanup
			if d.Deleting {
				if o.Exists && o.FinalizerSet {
					mu.Lock()
					observedRoute = routeObserved{}
					mu.Unlock()
					return reconcile.Progressed(0, "removed cloud load balancer attachment finalizer",
						reconcile.WithDesiredRevision(d.Revision),
						reconcile.WithResultIncarnation(d.Incarnation),
					), nil
				}
				return reconcile.ConvergedAbsent(
					reconcile.WithDesiredRevision(d.Revision),
					reconcile.WithResultIncarnation(d.Incarnation),
					reconcile.WithNote("ingress route deleted and finalizers cleared"),
				), nil
			}

			if d.InvalidSpec {
				return reconcile.PermanentError(
					errors.New("invalid route weight: must be between 1 and 100"),
					reconcile.WithDesiredRevision(d.Revision),
					reconcile.WithResultIncarnation(d.Incarnation),
				), nil
			}

			// Check prerequisite TLS certificate
			if !cReady {
				blockedObserved.Store(true)
				return attempt.WaitOnPrerequisite(certKey, "waiting for TLSCertificate prod/TLSCertificate/edge-tls", 0), nil
			}

			// Check if already converged
			if o.Exists && o.Incarnation == d.Incarnation && o.Revision == d.Revision && o.Host == d.Host && o.Weight == d.Weight {
				return reconcile.Converged(o.Revision,
					reconcile.WithDesiredRevision(d.Revision),
					reconcile.WithResultIncarnation(d.Incarnation),
					reconcile.WithNote("ingress route converged"),
				), nil
			}

			// Guard the external cloud mutation with Attempt.BeginEffect
			guard, err := attempt.BeginEffect(reconcile.EffectIntent{
				Step:            "provision_cloud_route",
				Description:     "upsert cloud ingress route",
				Incarnation:     d.Incarnation,
				DesiredRevision: d.Revision,
			})
			if err != nil {
				return reconcile.Result{}, err
			}
			opID := guard.Record().OperationID

			mu.Lock()
			shouldTimeoutAfterApply := failFirstProvisionWithTimeout
			if failFirstProvisionWithTimeout {
				failFirstProvisionWithTimeout = false
			}
			// External cloud provider applies the mutation idempotently by opID (or repairs drifted fields)
			if observedRoute.LastOpID != opID || observedRoute.Weight != d.Weight || observedRoute.Host != d.Host || observedRoute.Revision != d.Revision {
				if observedRoute.LastOpID != opID {
					cloudMutations.Add(1)
				}
				observedRoute = routeObserved{
					Exists:       true,
					Incarnation:  d.Incarnation,
					Revision:     d.Revision,
					Host:         d.Host,
					Weight:       d.Weight,
					ExternalID:   "cloud-rt-" + d.Incarnation,
					LastOpID:     opID,
					FinalizerSet: true,
				}
			}
			extID := observedRoute.ExternalID
			mu.Unlock()

			if shouldTimeoutAfterApply {
				// Simulate network timeout after the external system already applied the mutation!
				_ = guard.FailUncertain(errors.New("rpc timeout waiting for cloud load balancer response"))
				return reconcile.Result{}, errors.New("rpc timeout waiting for cloud load balancer response")
			}

			if err := guard.Commit(extID, map[string]string{"op_id": opID}); err != nil {
				return reconcile.Result{}, err
			}
			return reconcile.Progressed(0, "applied cloud ingress route",
				reconcile.WithDesiredRevision(d.Revision),
				reconcile.WithResultIncarnation(d.Incarnation),
			), nil
		default:
			return reconcile.PermanentError(fmt.Errorf("unknown kind %q", attempt.Key.Kind)), nil
		}
	})

	cfg.Name = "edge-routing-controller"
	cfg.MaxWorkers = 4
	cfg.MinAttemptInterval = time.Millisecond
	cfg.UncertainRecheckInterval = 5 * time.Millisecond
	cfg.EffectLedger = ledger
	cfg.EffectVerifier = func(ctx context.Context, key reconcile.Key, uncertain reconcile.EffectRecord) (reconcile.EffectResolution, string, map[string]string, error) {
		mu.Lock()
		defer mu.Unlock()
		if observedRoute.Exists && observedRoute.LastOpID == uncertain.OperationID {
			rep.UncertainHealedIdempotent = true
			return reconcile.ResolutionConfirmedApplied, observedRoute.ExternalID, map[string]string{"verified_op": uncertain.OperationID}, nil
		}
		return reconcile.ResolutionConfirmedAbsent, "", nil, nil
	}
	cfg.Resync = reconcile.ResyncConfig{
		PageSize: 16,
		Enumerator: reconcile.KeyEnumeratorFunc(func(ctx context.Context, cursor string, limit int) (reconcile.KeyPage, error) {
			return reconcile.KeyPage{Keys: []reconcile.Key{certKey, routeKey}}, nil
		}),
	}

	eng, err := reconcile.NewEngine(cfg)
	if err != nil {
		return rep, err
	}
	if err := eng.Start(ctx); err != nil {
		return rep, err
	}

	// Step 1: Trigger IngressRoute BEFORE TLSCertificate is ready -> enters PhaseBlocked
	if _, err := eng.Trigger(ctx, routeKey,
		reconcile.WithTriggerIncarnation("uid-route-1"),
		reconcile.WithTriggerDesiredRevision("rev-1"),
		reconcile.WithReason("route_created"),
	); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	if err := waitUntilPhase(ctx, eng, routeKey, reconcile.PhaseBlocked); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}

	// Step 2: Trigger TLSCertificate -> converges -> automatically wakes blocked IngressRoute!
	// IngressRoute's first provision call times out -> enters PhaseUncertain -> EffectVerifier heals it -> converges!
	if _, err := eng.Trigger(ctx, certKey,
		reconcile.WithTriggerDesiredRevision("cert-v1"),
		reconcile.WithReason("cert_created"),
	); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	if err := waitUntilConverged(ctx, eng, certKey, "cert-v1"); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	rep.CertConverged = true

	if err := waitUntilConverged(ctx, eng, routeKey, "rev-1"); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	rep.RouteBlockedThenWoken = blockedObserved.Load()
	rep.TotalCloudMutations = cloudMutations.Load()

	// Step 3: Burst redundant triggers + desired revision update to rev-2
	mu.Lock()
	desiredRoute.Revision = "rev-2"
	desiredRoute.Weight = 80
	mu.Unlock()
	for i := 0; i < 8; i++ {
		_, _ = eng.Trigger(ctx, routeKey,
			reconcile.WithTriggerIncarnation("uid-route-1"),
			reconcile.WithTriggerDesiredRevision("rev-2"),
			reconcile.WithReason("burst_update"),
		)
	}
	if err := waitUntilConverged(ctx, eng, routeKey, "rev-2"); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}

	// Step 4: Simulate out-of-band drift on the cloud route and repair via RunResync
	mu.Lock()
	observedRoute.Weight = 10 // drifted out of band!
	mu.Unlock()
	if _, err := eng.RunResync(ctx); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	if err := waitUntilObservedMatches(ctx, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return observedRoute.Weight == 80 && observedRoute.Revision == "rev-2"
	}); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	rep.DriftRepaired = true

	// Step 5: Push invalid revision rev-3-bad -> halts in PhaseFailedPermanent; recover via rev-4
	mu.Lock()
	desiredRoute.Revision = "rev-3-bad"
	desiredRoute.InvalidSpec = true
	mu.Unlock()
	_, _ = eng.Trigger(ctx, routeKey,
		reconcile.WithTriggerIncarnation("uid-route-1"),
		reconcile.WithTriggerDesiredRevision("rev-3-bad"),
	)
	if err := waitUntilPhase(ctx, eng, routeKey, reconcile.PhaseFailedPermanent); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	rep.PermanentFailureHalted = true

	mu.Lock()
	desiredRoute.Revision = "rev-4"
	desiredRoute.InvalidSpec = false
	desiredRoute.Weight = 100
	mu.Unlock()
	_, _ = eng.Trigger(ctx, routeKey,
		reconcile.WithTriggerIncarnation("uid-route-1"),
		reconcile.WithTriggerDesiredRevision("rev-4"),
	)
	if err := waitUntilConverged(ctx, eng, routeKey, "rev-4"); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	rep.RecoveredOnNewRevision = true

	// Step 6: Delete uid-route-1 (finalizer cleanup -> ConvergedAbsent), recreate as uid-route-2,
	// and verify stale trigger for uid-route-1 is fenced with ErrIncarnationMismatch.
	mu.Lock()
	desiredRoute.Deleting = true
	desiredRoute.Revision = "rev-5-del"
	mu.Unlock()
	_, _ = eng.Trigger(ctx, routeKey,
		reconcile.WithTriggerIncarnation("uid-route-1"),
		reconcile.WithTriggerDesiredRevision("rev-5-del"),
	)
	if err := waitUntilPhase(ctx, eng, routeKey, reconcile.PhaseConvergedAbsent); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}

	mu.Lock()
	desiredRoute = routeDesired{
		Incarnation: "uid-route-2",
		Revision:    "rev-1",
		CertName:    "edge-tls",
		Host:        "checkout-v2.rawgo.local",
		Weight:      100,
	}
	mu.Unlock()
	_, _ = eng.Trigger(ctx, routeKey,
		reconcile.WithTriggerIncarnation("uid-route-2"),
		reconcile.WithTriggerDesiredRevision("rev-1"),
	)
	if err := waitUntilConverged(ctx, eng, routeKey, "rev-1"); err != nil {
		_, _ = eng.Shutdown(ctx)
		return rep, err
	}
	rep.DeletedAndRecreated = true

	_, staleErr := eng.Trigger(ctx, routeKey,
		reconcile.WithTriggerIncarnation("uid-route-1"),
		reconcile.WithTriggerDesiredRevision("rev-stale"),
	)
	rep.StaleIncarnationFenced = errors.Is(staleErr, reconcile.ErrIncarnationMismatch)

	st := eng.Stats()
	rep.CoalescedTriggers = st.TriggersCoalesced

	shRep, shErr := eng.Shutdown(ctx)
	if shErr != nil {
		return rep, shErr
	}
	rep.CleanShutdown = shRep.CompletedCleanly
	return rep, nil
}

func waitUntilConverged(ctx context.Context, eng *reconcile.Engine, key reconcile.Key, expectedRev string) error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := eng.InspectKey(key); ok {
			if st.Phase == reconcile.PhaseConverged && st.ObservedRevision == expectedRev && !st.Active && !st.Dirty {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	st, _ := eng.InspectKey(key)
	return fmt.Errorf("timeout waiting for %s to converge to %q (last status: phase=%s obs=%q err=%q)",
		key, expectedRev, st.Phase, st.ObservedRevision, st.LastError)
}

func waitUntilPhase(ctx context.Context, eng *reconcile.Engine, key reconcile.Key, phase reconcile.Phase) error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := eng.InspectKey(key); ok && st.Phase == phase && !st.Active {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	st, _ := eng.InspectKey(key)
	return fmt.Errorf("timeout waiting for %s to reach phase %s (current=%s)", key, phase, st.Phase)
}

func waitUntilObservedMatches(ctx context.Context, cond func() bool) error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	return errors.New("timeout waiting for observed state condition")
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	minRep, err := RunMinimalExample(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "minimal example failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("[minimal] converged=%s drifted=%d repaired=%s attempts=%d clean_shutdown=%v\n",
		minRep.InitialConvergedRevision, minRep.DriftedObservedValue, minRep.RepairedRevision, minRep.TotalAttempts, minRep.CleanShutdown)

	scenRep, err := RunEdgeRoutingScenario(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "edge routing scenario failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("[scenario] cert_converged=%v blocked_then_woken=%v uncertain_healed=%v drift_repaired=%v perm_halted=%v recovered_new_rev=%v recreated=%v stale_fenced=%v clean_shutdown=%v\n",
		scenRep.CertConverged,
		scenRep.RouteBlockedThenWoken,
		scenRep.UncertainHealedIdempotent,
		scenRep.DriftRepaired,
		scenRep.PermanentFailureHalted,
		scenRep.RecoveredOnNewRevision,
		scenRep.DeletedAndRecreated,
		scenRep.StaleIncarnationFenced,
		scenRep.CleanShutdown,
	)
}
