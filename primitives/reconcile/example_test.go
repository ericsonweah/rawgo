package reconcile_test

import (
	"context"
	"fmt"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func ExampleEngine_basicConvergenceAndDriftRecovery() {
	ctx := context.Background()

	var mu sync.Mutex
	desired := map[reconcile.Key]int{
		reconcile.NewKey("prod", "worker-pool", "billing"): 3,
	}
	observed := map[reconcile.Key]int{
		reconcile.NewKey("prod", "worker-pool", "billing"): 1,
	}

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:               "pool-scaler",
		MaxWorkers:         2,
		MinAttemptInterval: 0,
		Resync: reconcile.ResyncConfig{
			Enumerator: reconcile.KeyEnumeratorFunc(func(_ context.Context, _ string, _ int) (reconcile.KeyPage, error) {
				return reconcile.KeyPage{
					Keys: []reconcile.Key{reconcile.NewKey("prod", "worker-pool", "billing")},
				}, nil
			}),
		},
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			mu.Lock()
			want := desired[attempt.Key]
			got := observed[attempt.Key]
			if got != want {
				observed[attempt.Key] = want
				mu.Unlock()
				return reconcile.Progressed(0, fmt.Sprintf("scaled_%d_to_%d", got, want)), nil
			}
			mu.Unlock()
			return reconcile.Converged(fmt.Sprintf("replicas=%d", got)), nil
		},
	})
	if err != nil {
		panic(err)
	}
	if err := eng.Start(ctx); err != nil {
		panic(err)
	}

	key := reconcile.NewKey("prod", "worker-pool", "billing")
	_, _ = eng.ReconcileSync(ctx, key)
	// Wait for post-actuation verification attempt
	sum, _ := eng.ReconcileSync(ctx, key)
	fmt.Printf("initial: outcome=%s observed=%s\n", sum.Outcome, sum.ObservedRevision)

	// Introduce out-of-band external drift and rediscover it via RunResync
	mu.Lock()
	observed[key] = 0
	mu.Unlock()

	_, _ = eng.RunResync(ctx)
	_, _ = eng.ReconcileSync(ctx, key)
	sumAfterDrift, _ := eng.ReconcileSync(ctx, key)
	fmt.Printf("after_resync: outcome=%s observed=%s\n", sumAfterDrift.Outcome, sumAfterDrift.ObservedRevision)

	rep, _ := eng.Shutdown(ctx)
	fmt.Printf("shutdown_clean=%v\n", rep.CompletedCleanly)

	// Output:
	// initial: outcome=converged observed=replicas=3
	// after_resync: outcome=converged observed=replicas=3
	// shutdown_clean=true
}

func ExampleAttempt_BeginEffect_uncertaintyResolution() {
	ctx := context.Background()
	key := reconcile.NewKey("prod", "dns", "api.rawgo.local")

	var providerRecordID string
	var providerWriteCalls int

	eng, err := reconcile.NewEngine(reconcile.Config{
		Name:       "dns-reconciler",
		MaxWorkers: 1,
		EffectVerifier: func(_ context.Context, _ reconcile.Key, eff reconcile.EffectRecord) (reconcile.EffectResolution, string, map[string]string, error) {
			if eff.Step == "create-a-record" && providerRecordID != "" {
				return reconcile.ResolutionConfirmedApplied, providerRecordID, nil, nil
			}
			return reconcile.ResolutionConfirmedAbsent, "", nil, nil
		},
		Handler: func(_ context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
			opID := reconcile.DeriveOperationID(attempt.Key, "inc-1", "rev-1", "create-a-record")
			if done, ok := attempt.CompletedEffect(opID); ok && done.Status.IsConfirmedCompleted() {
				return reconcile.Converged(done.ExternalRef), nil
			}

			guard, err := attempt.BeginEffect(reconcile.EffectIntent{
				OperationID:     opID,
				Step:            "create-a-record",
				Incarnation:     "inc-1",
				DesiredRevision: "rev-1",
			})
			if err != nil {
				return reconcile.Result{}, err
			}

			providerWriteCalls++
			providerRecordID = "dns_rec_42"
			// Simulate network timeout after provider created record before guard.Commit
			_ = guard.FailUncertain(context.DeadlineExceeded)
			return reconcile.UncertainOutcome(opID, "create-a-record", context.DeadlineExceeded), nil
		},
	})
	if err != nil {
		panic(err)
	}
	if err := eng.Start(ctx); err != nil {
		panic(err)
	}
	defer eng.Shutdown(ctx)

	// 1st attempt leaves the side effect in PhaseUncertain
	sum1, _ := eng.ReconcileSync(ctx, key)
	// 2nd attempt runs EffectVerifier, discovers dns_rec_42 was created, and converges without a second write!
	sum2, _ := eng.ReconcileSync(ctx, key, reconcile.WithResetBackoff(true))

	fmt.Printf("attempt1=%s attempt2=%sobserved=%s provider_writes=%d\n",
		sum1.Phase, sum2.Phase, sum2.ObservedRevision, providerWriteCalls)

	// Output:
	// attempt1=uncertain attempt2=convergedobserved=dns_rec_42 provider_writes=1
}
