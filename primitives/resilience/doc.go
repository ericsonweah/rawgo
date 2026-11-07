// Package resilience provides RawGo's standalone, zero-third-party-dependency
// fault-tolerance and execution-protection primitive (rawgo-resilience).
//
// It implements five composable, independently usable capabilities built
// strictly on the Go standard library:
//
//  1. Context-Aware Retries & Explicit Outcome Policies (Retryer, RetryConfig,
//     RetryBudget, DeduplicationContract): finite attempt limits (where MaxAttempts
//     includes the initial call), total time budgets encompassing admission waiting,
//     rate waiting, execution, and backoff delays, per-attempt deadlines, bounded
//     exponential backoff with jitter (Full, Equal, Decorrelated, None), context-
//     propagated nested retry amplification prevention, and strict separation of
//     (a) retry eligibility, (b) replay safety/authorization, and (c) outcome
//     effect certainty (EffectNotStarted, EffectRejectedNoSideEffects,
//     EffectCommitted, EffectUncertain).
//
//  2. Generation-Fenced Circuit Breakers (CircuitBreaker, KeyedCircuitBreakers):
//     closed, open, and half-open state machine with sliding time-bucketed
//     observation windows, minimum sample thresholds, consecutive failure limits,
//     bounded concurrent half-open probe admission, generation fencing against
//     stale completions from earlier epochs, and separation of downstream failures
//     from caller cancellation and local admission rejections.
//
//  3. Concurrency Isolation / Bulkheads (Bulkhead, KeyedBulkheads): bounded
//     in-flight execution capacity with fail-fast or bounded deterministic FIFO
//     waiting queues, cooperative cancellation, and optional early-return mode
//     that retains permit ownership until uncooperative callbacks actually exit.
//
//  4. Local & Keyed Rate Control (RateLimiter, KeyedRateLimiter): token-bucket
//     rate limiting with burst validation, reservation delays, cancellation-aware
//     token restoration, and cardinality-bounded keyed registries that never evict
//     actively constrained keys to bypass protection.
//
//  5. Deliberate Policy Composition & Standard-Library HTTP Integration
//     (Pipeline, HTTPRoundTripper, DoHTTP, HTTPAdmissionMiddleware): explicit
//     outer-to-inner policy ordering that never holds concurrency permits during
//     retry backoff sleeps, replayable body enforcement, RFC 9110 Retry-After
//     delay honoring within remaining budgets, bounded discarded-response body
//     draining, and inbound admission middleware that never replays handlers.
//
// Importing this package never starts background goroutines, opens network
// connections, or mutates global process state.
package resilience

// Version is the semantic version of the rawgo-resilience module.
const Version = "v0.1.0"
