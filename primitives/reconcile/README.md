# rawgo-reconcile (`github.com/ericsonweah/rawgo/primitives/reconcile`) — `v0.3.0`

`rawgo-reconcile` (`reconcile.Version == "0.3.0"`) is RawGo's standalone, 100% zero-third-party-dependency state-convergence control loop, durable WAL-backed saga coordinator, Merkle anti-entropy drift-detection engine, and Kubernetes-style desired-state `ResourceStore` & `DesiredStateController` runtime (`ResourceVersion` CAS, `Generation` vs. `ObservedGeneration`, lifecycle `Finalizers`, `OwnerReference` cascading garbage collection, and deduplicating `RateLimitingWorkQueue[K]`).

## What's New in `v0.3.0`

- **Kubernetes-Style `ResourceObject` & `ResourceStore` (`NewResourceStore`)**: Optimistic `ResourceVersion` CAS (`ErrConflictResourceVersion`), `Generation` vs. `Status.ObservedGeneration`, and lifecycle `Finalizers` (`DeletionTimestamp` retention until `len(Finalizers) == 0`).
- **Cascading `OwnerReference` Garbage Collection (`RunGarbageCollector`)**: `PropagationBackground`, `PropagationForeground`, multi-owner reference retention, and `PropagationOrphan`.
- **Deduplicating `RateLimitingWorkQueue[K comparable]` & `DesiredStateController`**: Strict `dirty` / `processing` two-set serialization (`maxConcurrentWorkersPerKey == 1`) with bounded exponential backoff (`AddRateLimited`, `Forget`, `NumRequeues`).

## Distinction Within the RawGo Ecosystem

Reconciliation is distinct from background job execution, cron scheduling, event dispatch, and generic retry wrappers:

| Capability | Purpose | Why `rawgo-reconcile` is Distinct |
| :--- | :--- | :--- |
| **`rawgo-reconcile`** (`primitives/reconcile`) | Continuous state-convergence control loops (`observed -> desired`) keyed by resource identity | Level-triggered (`Trigger` requests an assessment of current state, not a promise to replay every historical event), per-key single-flight + dirty-bit coalescing, incarnation fencing, explicit convergence outcomes, and crash-safe uncertainty barriers. |
| **`rawgo-queue`** (`primitives/queue`) | At-least-once discrete background job execution | Edge-triggered discrete tasks where each enqueued job payload represents an individual unit of work to execute. |
| **`rawgo-scheduler`** (`primitives/scheduler`) | Wall-clock and interval task triggering | Fires tasks on schedules (`@every`, cron) without resource-keyed desired/observed state convergence or per-key revision state machines. |
| **`rawgo-events`** (`primitives/events`) | In-process pub/sub event notification | Broadcasts edge notifications to subscribers; can feed a `reconcile.Source`, while `reconcile` owns state convergence. |
| **`rawgo-resilience`** (`primitives/resilience`) | Call-level retry, timeout, circuit breaking, bulkhead | Wraps single synchronous function calls rather than managing stateful, long-lived per-resource control loops and delayed recheck heaps. |

---

## Non-Negotiable Dependency & Isolation Contract

- **Module Path**: `github.com/ericsonweah/rawgo/primitives/reconcile` (local pre-publication module path; see [PUBLICATION_CHECKLIST.md](./PUBLICATION_CHECKLIST.md)).
- **Standard Library Only**: Zero third-party, `golang.org/x/...`, sibling RawGo primitive, or MVC dependencies (`go.mod` contains zero `require` and zero `replace` directives).
- **Zero Side Effects on Import**: Importing `github.com/ericsonweah/rawgo/primitives/reconcile` or calling `NewEngine` starts **no** goroutines, timers, file descriptors, or global state. Resources are started exclusively when `Engine.Start(ctx)` is called and cleaned up on `Engine.Shutdown(ctx)`.

---

## Quick Start

```go
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/reconcile"
)

func main() {
	ctx := context.Background()
	key := reconcile.NewKey("prod", "DatabaseCluster", "orders-db")

	cfg := reconcile.DefaultConfig(func(ctx context.Context, attempt *reconcile.Attempt) (reconcile.Result, error) {
		// 1. Read authoritative desired state and current observed state.
		// 2. Compare desired vs. observed (after normalization/defaulting).
		// 3. Apply bounded idempotent or guarded mutations if needed.
		// 4. Return an explicit convergence or continuation outcome.
		return reconcile.Converged("rev-1",
			reconcile.WithDesiredRevision("rev-1"),
			reconcile.WithResultIncarnation("uid-100"),
			reconcile.WithNote("cluster replicas and TLS config match desired state"),
		), nil
	})
	cfg.MaxWorkers = 4

	engine, err := reconcile.NewEngine(cfg)
	if err != nil {
		panic(err)
	}
	if err := engine.Start(ctx); err != nil {
		panic(err)
	}
	defer func() {
		_, _ = engine.Shutdown(ctx)
	}()

	summary, err := engine.ReconcileSync(ctx, key,
		reconcile.WithTriggerDesiredRevision("rev-1"),
		reconcile.WithTriggerIncarnation("uid-100"),
		reconcile.WithReason("spec_updated"),
	)
	if err != nil {
		panic(err)
	}
	fmt.Printf("key=%s phase=%s outcome=%s duration=%s\n",
		summary.Key, summary.Phase, summary.Outcome, summary.Duration)
}
```

### Typed Controller Pipeline (`TypedControllerSpec[Spec, Observed]`)

For structured resources without reflection or mandatory base types, use `NewTypedHandler[Spec, Observed]`:

```go
handler, err := reconcile.NewTypedHandler(reconcile.TypedControllerSpec[RouteSpec, RouteObserved]{
	LoadDesired: func(ctx context.Context, key reconcile.Key) (reconcile.DesiredSnapshot[RouteSpec], error) { ... },
	Observe:     func(ctx context.Context, key reconcile.Key) (reconcile.ObservedSnapshot[RouteObserved], error) { ... },
	Normalize:   func(spec RouteSpec) RouteSpec { ... },
	Converged:   func(desired RouteSpec, observed RouteObserved) (bool, string) { ... },
	Apply:       func(ctx context.Context, attempt *reconcile.Attempt, desired reconcile.DesiredSnapshot[RouteSpec], observed reconcile.ObservedSnapshot[RouteObserved]) (reconcile.Result, error) { ... },
	Finalize:    func(ctx context.Context, attempt *reconcile.Attempt, desired reconcile.DesiredSnapshot[RouteSpec], observed reconcile.ObservedSnapshot[RouteObserved]) (reconcile.Result, error) { ... },
})
```

---

## Reconciliation Semantics & Contract

### 1. Resource Keys, Ownership, Revisions, and Incarnations
- **`Key`**: Canonical `(Namespace, Kind, Name)` tuple (`namespace/kind/name`, defaulting empty namespace to `"default"`). Constructed via `NewKey(ns, kind, name)`, `SimpleKey(kind, name)`, or `ParseKey(raw)`.
- **`DesiredRevision`**: Opaque revision token or content hash representing the target specification version.
- **`ObservedRevision`**: Opaque revision token representing the observed external state version.
- **`Incarnation`**: Unique resource lifecycle UID/epoch (`WithTriggerIncarnation`, `WithResultIncarnation`). When a resource is deleted and recreated under the same `Key` with a new `Incarnation`, prior incarnations are retired and fenced (`ErrIncarnationMismatch`) so stale attempts or delayed timers from the old incarnation cannot mutate or revive the new incarnation.

### 2. Explicit Outcomes (Returning `Result{}, nil` Does Not Claim Convergence)
A handler returning an empty `Result{}` and `nil` error is rejected with `ErrUnspecifiedOutcome` and classified as a transient error. Every attempt must return an explicit `Result`:
- `Converged(observedRev, opts...)` -> `PhaseConverged`
- `ConvergedAbsent(opts...)` -> `PhaseConvergedAbsent` (retires current incarnation)
- `Progressed(nextCheckAfter, reason, opts...)` -> schedules immediate or paced continuation
- `RecheckAfter(delay, reason, opts...)` -> `PhaseDelayed` (deliberate polling/observation recheck; resets consecutive failure count)
- `BlockedPrerequisite(reason, recheckAfter, opts...)` -> `PhaseBlocked` (waits on prerequisite key or fallback timer without counting as failure retry)
- `ConflictError(err, opts...)` -> `OutcomeConflict` (optimistic concurrency / version conflict; requeues with brief pacing without exhausting retry budget)
- `TransientError(err, opts...)` -> `PhaseRetrying` (bounded exponential backoff + jitter + retry budget)
- `PermanentError(err, opts...)` -> `PhaseFailedPermanent` (halts retries for the current `DesiredRevision`)
- `UncertainOutcome(opID, step, err, opts...)` -> `PhaseUncertain` (blocks blind replay of non-idempotent side effects until verified or resolved)

### 3. Conditional Convergence Guarantee
Convergence (`PhaseConverged` / `PhaseConvergedAbsent`) is conditional on:
1. Desired state stabilizing for the resource `Key`,
2. Required external operations succeeding within configured attempt timeouts and retry budgets, and
3. The external environment permitting observation and mutation.

### 4. Repeated Work Safety & External Side-Effect Uncertainty
- **Engine Guarantees**:
  - At most **one** active attempt per `Key` within an `Engine` instance.
  - Triggers arriving during an active attempt coalesce into a per-key `dirty` flag so a follow-up assessment is guaranteed after the current attempt finishes.
  - Monotonic per-attempt `FencingToken` and deterministic `DeriveOperationID(key, incarnation, desiredRevision, step)`.
  - `Attempt.BeginEffect(intent)` persists an `in_flight` record to `EffectLedger` before executing an external side effect. If the attempt times out, is canceled, panics, or crashes before `EffectGuard.Commit(...)` or `EffectGuard.AbortConfirmedAbsent(...)`, the effect transitions to `EffectStatusUncertain` (`PhaseUncertain`).
  - While a key has an unresolved uncertain effect, subsequent calls to `Attempt.BeginEffect` return `*UncertainEffectError` (`ErrUncertainEffectPending`), preventing blind duplicate execution of non-idempotent operations.
- **Application Responsibilities**:
  - Pass `Attempt.FencingToken` or `EffectGuard.Record().OperationID` to external systems or verify prior effects via `Config.EffectVerifier` / `Attempt.ResolveUncertainConfirmed` / `Attempt.ResolveUncertainAbsent`.
  - Do not assume cross-system atomicity or automatic rollback: `rawgo-reconcile` does **not** claim distributed transactions or exactly-once external execution without cooperative idempotency or verification in the target system.

---

## Configuration Reference (`Config`)

| Field | Default | Description |
| :--- | :--- | :--- |
| `Name` | `"default"` | Controller/engine name included in snapshots and telemetry |
| `MaxWorkers` | `4` | Maximum concurrent reconciliation worker goroutines |
| `MaxTrackedKeys` | `4096` | Maximum per-key state entries retained in memory |
| `MaxPendingQueue` | `2048` | Maximum ready FIFO queue depth |
| `MaxDelayedQueue` | `2048` | Maximum delayed min-heap depth |
| `MaxIdleKeys` | `1024` | Target cap on idle converged keys before LRU eviction |
| `IdleKeyTTL` | `10m` | TTL after which idle `PhaseConverged` keys are eligible for eviction |
| `MinAttemptInterval` | `2ms` | Minimum pacing delay after `MaxImmediateBurst` consecutive immediate requeues |
| `MaxImmediateBurst` | `1` | Maximum immediate `Progressed(0)` / dirty requeues before pacing applies |
| `AttemptTimeout` | `30s` | Per-attempt `context.Context` deadline |
| `OverloadPolicy` | `OverloadReject` | `OverloadReject`, `OverloadBlock`, or `OverloadEvictIdle` |
| `ShutdownPolicy` | `ShutdownCancelInFlight` | `ShutdownCancelInFlight`, `ShutdownDrainActive`, or `ShutdownDrainPending` |
| `PanicPolicy` | `PanicFailPermanent` | `PanicFailPermanent` or `PanicRetryTransient` |
| `Retry` | `DefaultRetryPolicy()` | `25ms` initial, `5s` max, `2.0x` multiplier, `0.2` jitter, `8` max attempts/rev, optional sliding-window `RetryBudgetConfig` |
| `EffectLedger` | `NewMemoryEffectLedger` | In-memory (`MemoryEffectLedger`) or durable (`FileEffectLedger`) effect journal |
| `EffectVerifier` | `nil` | Optional pre-attempt callback to inspect and resolve `EffectStatusUncertain` effects |

---

## v0.2.0 Capabilities: Durable WAL Sagas & Merkle Anti-Entropy Diffing

### 1. Durable CRC32C WAL-Backed Saga Coordinator & Uncertainty Oracle Sweeper (`DurableSagaCoordinator`)

`OpenDurableSagaCoordinator(cfg DurableSagaConfig)` coordinates ordered multi-step sagas (`DurableSagaDef`, `DurableSagaStep`) in either durable mode (`StoragePath != ""`, protected by an exclusive advisory `flock` + Castagnoli CRC32C framed WAL + atomic `.tmp` snapshot compaction) or zero-filesystem in-memory mode (`StoragePath == ""`):

- **Pre-Dispatch WAL Barrier**: Writes `StepStatusInFlight` and a monotonic `FencingToken` (`fsync`) **before** invoking any non-idempotent step `Action`.
- **Crash & Transport Uncertainty Quarantine**: If the process crashes mid-step or `Action` returns an ambiguous transport error (`ErrEffectUncertain`), the run transitions to `SagaStatusQuarantinedUncertain`—never blindly re-executing or prematurely compensating an in-flight external side effect.
- **Pivot Point-of-No-Return (`PivotStepIndex`)**: Steps before/at the pivot roll back in strict LIFO reverse order on definite failure; steps beyond `PivotStepIndex` forward-retry instead of compensating.
- **Out-of-Band Uncertainty Sweeper (`SweepUncertainSagas`)**: Queries each uncertain step's `InspectExternal` (`OracleInspector`):
  - `ResolutionConfirmedApplied` -> marks step `StepStatusCommitted` and resumes remaining forward steps to `SagaStatusCompleted`.
  - `ResolutionConfirmedAbsent` -> marks step `StepStatusAbortedAbsent` and executes LIFO reverse compensations to `SagaStatusCompensated`.
  - `ResolutionStillUncertain` -> retains `SagaStatusQuarantinedUncertain` with a structured `AuditTrail`.

### 2. Hierarchical SHA-256 `MerkleDriftTree` Anti-Entropy Differ

`NewMerkleDriftTree(fanout int)` maintains a concurrency-safe 2-level hierarchical SHA-256 Merkle radix/bucket tree (`Key -> [32]byte` revision digest):

- `Upsert(key, specBytes)`, `Delete(key)`, and `RootHash() [32]byte` compute deterministic, insertion-order-independent SHA-256 digests.
- `DiffMerkleTrees(desired, observed)` skips identical root, 16-bucket internal group, and leaf bucket subtrees in $O(1)$, inspecting only dirty leaf buckets to report `DriftedKeys`, `MissingInObserved`, `ExtraInObserved`, `BucketsSkipped`, and `BucketsInspected`.
- `engine.TriggerMerkleDiff(ctx, desired, observed, opts...)` triggers reconciliation **only** for drifted, missing, and extra keys.

---

## Operational Dependencies

- **Default In-Memory Mode (`MemoryEffectLedger`, `DurableSagaConfig{StoragePath: ""}`)**: Zero external or filesystem operational dependencies.
- **Durable Crash-Recovery Mode (`FileEffectLedger`, `DurableSagaConfig{StoragePath: ...}`)**: Uses a local POSIX/OS filesystem directory supporting `os.OpenFile`, `File.Sync()`, atomic `os.Rename`, and advisory file locking (`syscall.Flock` on Unix). No external database, broker, or network service is required.

---

## Verification Commands

Run in complete isolation (`CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`):

```bash
cd primitives/reconcile
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -count=3 -benchtime=100ms -benchmem ./...
```
