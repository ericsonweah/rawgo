// Package reconcile provides rawgo-reconcile: a standalone, 100% zero-dependency
// state-convergence control loop engine for Go.
//
// # Purpose and Distinction from Queues, Schedulers, and Event Buses
//
// Package reconcile implements level-triggered control loops that move observed
// state toward desired state through repeatable operations per resource key, with
// cancellation, bounded retries, drift detection, external-effect uncertainty
// barriers, and restart recovery.
//
// Unlike a background job queue (which executes discrete imperative commands where
// each enqueued job represents an obligation to run a task payload), an event bus
// (which fans out point-in-time notifications), or a generic retry helper (which
// repeats a single function call in-place), a reconciliation engine treats triggers
// as coalesced hints to inspect current desired and observed state for a resource Key.
// Multiple triggers for the same key collapse into a single pending assessment, and
// each attempt reads fresh state rather than replaying a historical trigger payload.
//
// Importing this package starts zero goroutines, timers, or global state.
//
// # Reconciliation Semantics and Conditional Convergence
//
// Every resource is addressed by a comparable Key (Namespace, Kind, Name) and
// optionally qualified by:
//   - Incarnation: A resource lifecycle identity (such as a UID or creation epoch)
//     that distinguishes a newly recreated resource at the same Key from a prior
//     deleted resource. Stale attempts and delayed timers from a retired Incarnation
//     are fenced and cannot mutate or revive a newer Incarnation.
//   - DesiredRevision: A revision identifier representing the current specification
//     of desired state.
//   - ObservedRevision: A version/ETag or digest representing the observed external
//     state confirmed to match desired state.
//
// A handler returning a nil error with an empty Result does NOT prove convergence
// and is rejected with ErrUnspecifiedOutcome. Every attempt must return an explicit
// Result outcome:
//   - Converged / ConvergedAbsent: Observed state has been verified to match
//     normalized desired state (within any application-defined tolerated drift), or
//     both desired and observed state are confirmed absent. Convergence is conditional
//     on desired state remaining at DesiredRevision, required operations having
//     succeeded, and the external environment remaining stable.
//   - Progressed / RecheckAfter: Bounded changes were applied (or an asynchronous
//     external operation is in progress) and a subsequent observation is required
//     before claiming convergence. Deliberate rechecks do not increment failure counts
//     or consume retry budgets.
//   - BlockedPrerequisite: Progress awaits an external prerequisite or dependent Key.
//     Avoids busy polling and does not consume failure retry budgets.
//   - ConflictError: Conditional write conflict (CAS/ETag mismatch) or concurrent
//     desired-state change; schedules a fresh observation with minimum pacing.
//   - TransientError: Retryable failure subject to bounded exponential backoff with
//     jitter, per-revision attempt limits, and sliding-window retry budgets.
//   - PermanentError: Non-retryable failure for the current DesiredRevision. Halts
//     automatic retries for the failing revision while recovering immediately when a
//     new DesiredRevision or explicit operator reset arrives.
//   - UncertainOutcome: A timeout, cancellation, or transport failure occurred after
//     an external side effect was initiated, leaving its external outcome unknown.
//
// # Repeated-Work Safety and Uncertain External Effects
//
// Before executing a non-idempotent external mutation, an attempt can derive a
// deterministic operation identity via DeriveOperationID and open an EffectGuard via
// Attempt.BeginEffect. If the attempt times out, is canceled, panics, or returns an
// ambiguous error before EffectGuard.Commit or EffectGuard.AbortConfirmedAbsent is
// called, the engine transitions the key into PhaseUncertain and blocks blind replay
// of the side effect until the application verifies external state and resolves the
// uncertainty via Attempt.ResolveUncertainConfirmed or Attempt.ResolveUncertainAbsent.
//
// # Coordination, Fairness, and Uncooperative Callbacks
//
// The Engine enforces at most one active attempt per Key within its scope while
// allowing bounded concurrency across distinct keys (MaxWorkers). Triggers arriving
// while an attempt is active set a per-key dirty flag inside the coordinator lock so
// a follow-up assessment is guaranteed upon completion without race windows.
//
// Go cannot forcibly preempt an uncooperative user callback that ignores context
// cancellation. If an attempt exceeds AttemptTimeout or Shutdown expires while a
// callback is still running, the Engine marks the key as Stuck in inspection metrics
// and ShutdownReport without releasing per-key serialization or spawning unbounded
// replacement goroutines.
package reconcile
