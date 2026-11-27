// Package concurrency provides bounded task execution, scoped task groups,
// composable concurrent pipelines with bounded reordering and backpressure,
// cooperative context cancellation, and weighted admission control budgets.
//
// Architectural Guarantees:
//   - Zero third-party or sibling RawGo dependencies (pure Go standard library).
//   - Zero global state or import-time side effects: importing this package or
//     constructing budgets, executors, groups, or pipelines starts no hidden
//     background goroutines or timers.
//   - Zero per-waiter goroutines: callers waiting for budget permits or queue
//     admission block on their own goroutine stack via an intrusive waiter queue
//     without spawning helper goroutines to watch context cancellation.
//   - Explicit acceptance and completion semantics: rejected submissions never
//     execute; every accepted task reaches a deterministic terminal outcome
//     (OutcomeSucceeded, OutcomeFailed, OutcomePanicked, or OutcomeCancelled)
//     and releases its reservations only when execution actually terminates.
//   - Honest cooperative cancellation and shutdown: uncooperative callbacks that
//     ignore context cancellation never cause premature resource release,
//     send-on-closed-channel panics, or false clean-shutdown reports.
package concurrency
