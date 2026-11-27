// Package notify provides RawGo's standalone, zero-third-party-dependency
// notification decision, preference evaluation, quiet-hour policy, channel
// orchestration, bounded fan-out, and application-handler dispatch primitive
// (rawgo-notification).
//
// # Architecture & Ownership Boundaries
//
// github.com/ericsonweah/rawgo/primitives/notify owns notification decision-making and dispatch
// orchestration:
//   - Recipient and audience resolution through application-supplied resolvers.
//   - Per-channel destination lookup, normalization, and validation.
//   - Deterministic preference and policy evaluation with explicit precedence:
//     1. Input validation, tenant scope verification, and notification expiry.
//     2. Authorized emergency/mandatory category override (requires both a
//     Dispatcher-registered CategoryPolicy{Mandatory: true} and an explicit
//     EmergencyAuthorizer grant; never enabled by caller Metadata or Priority).
//     3. Recipient consent and opt-outs (global opt-out, category opt-out,
//     missing required explicit category opt-in, and per-channel opt-out).
//     Priority never overrides consent or channel restrictions.
//     4. Tenant policy restrictions (disabled channels, allowed channel sets).
//     5. Dispatcher channel registration and runtime availability.
//     6. Candidate channel selection precedence: per-send Request channels,
//     recipient category-specific channels, recipient preferred channels,
//     category default/fallback channels, tenant default channels, and
//     dispatcher default channels (intersected with AllowedChannels and
//     excluding ExcludedChannels).
//   - Recipient-local quiet hours across midnight and daylight-saving time (DST)
//     transitions with configurable missing-zone and invalid-zone policies.
//   - Side-effect-free planning/preview (Dispatcher.Plan) producing an
//     inspectable DispatchPlan before any handler is invoked, paired with repeat
//     safety checks (expiry, changed opt-outs, quiet hours, channel availability)
//     immediately before actual delivery.
//   - Bounded retry policies with attempt limits, elapsed-time budgets,
//     exponential backoff, jitter, deadline/expiry checks, and provider
//     Retry-After hints.
//   - Explicit fallback orchestration that never triggers a fallback channel
//     after an OutcomeUncertain primary attempt unless explicitly configured.
//   - Scoped process-local idempotency and deduplication (TenantID +
//     RecipientID + Channel + IdempotencyKey), frequency caps, and burst
//     coalescing, with pluggable store contracts.
//   - Application-composable durable outbox handoff (OutboxStore) with explicit
//     work states and crash-uncertainty recovery.
//
// This module never imports or depends on rawgo-mail, rawgo-phone, rawgo-queue,
// rawgo-ws, rawgo-sql, rawgo-redis, or MVC packages. External transports (SMTP,
// SMS, push, WebSockets, database outboxes) are connected by the consuming
// application or MVC layer through Channel / DeliveryHandler interfaces.
//
// Importing this package or constructing a Dispatcher starts zero background
// goroutines, opens zero network sockets, registers zero global variables, and
// sends zero notifications. Background workers for asynchronous queueing are
// started only when Dispatcher.StartAsync is explicitly called.
//
// # Explicit Outcome Model
//
// Every per-recipient, per-channel decision and attempt resolves to a distinct
// OutcomeStatus:
//   - OutcomeAccepted ("accepted"): the application handler accepted the
//     notification without error. Handler acceptance does not imply downstream
//     device display or user reading.
//   - OutcomeConfirmed ("confirmed"): the handler returned explicit delivery
//     confirmation evidence (HandlerResult{Confirmed: true}).
//   - OutcomeSuppressed ("suppressed"): delivery was intentionally prevented by
//     policy (opt-out, disabled channel, frequency cap, coalescing, idempotency
//     duplicate, or duplicate recipient in the same batch).
//   - OutcomeDeferred ("deferred"): delivery is currently ineligible due to
//     recipient-local quiet hours or a rate-limit window; NextEligibleAt
//     reports when delivery becomes eligible without implying background
//     scheduling or persistence.
//   - OutcomeRejected ("rejected"): validation, tenant authorization, preference
//     lookup failure, missing/invalid destination, missing handler, content
//     rendering failure, or expiry prevented handler handoff.
//   - OutcomeFailedTransient ("failed_transient"): retryable handler failures
//     exhausted the retry budget or remaining deadline/expiry window.
//   - OutcomeFailedPermanent ("failed_permanent"): non-retryable handler failure.
//   - OutcomeUncertain ("uncertain"): context cancellation, timeout, panic, or
//     an explicit UncertainError occurred while the handler was executing,
//     leaving downstream delivery state unknown. Uncertain outcomes are never
//     reported as proven non-deliveries and do not automatically trigger
//     fallback channels.
//
// # Concurrency & Lifecycle Guarantees
//
// Dispatcher is safe for concurrent use by multiple goroutines. Channel
// handlers, category policies, tenant policies, and resolvers may be registered
// before or during operation; channel and policy maps use atomic copy-on-write
// snapshots so active dispatches observe a consistent point-in-time registry
// without holding locks across application callbacks. Envelopes, metadata, and
// byte slice payloads are deep-copied per handler invocation so one handler
// cannot mutate another recipient's or fallback channel's data.
package notify
