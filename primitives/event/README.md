# `github.com/ericsonweah/rawgo/primitives/event` (`rawgo-events` `v0.2.0`)

Standalone, 100% zero-dependency local in-process event dispatch and subscription primitive for Go (`go1.27`).

`rawgo-events` provides deterministic priority-ordered synchronous dispatch, explicitly started bounded asynchronous dispatch, hierarchical wildcard and compile-time generic typed subscriptions, atomic one-shot claims, per-subscriber serialization and pending quotas, overload admission policies, cooperative cancellation, and diagnostic shutdown reporting.

Importing `github.com/ericsonweah/rawgo/primitives/event` or constructing a `Bus` (`NewBus` / `NewDispatcher`) starts **zero** background goroutines, opens **zero** sockets, and creates **zero** global application state.

---

## Event Identification & Typed vs. Named Tradeoffs

| Mechanism | Primary API | Strengths | Tradeoffs |
| --- | --- | --- | --- |
| **Named / Hierarchical Topic Events** | `Bus.Subscribe`, `Bus.Publish`, `Bus.PublishAsync`, `MatchesTopic` | Supports exact names (`"order.created"`) and zero-allocation wildcard patterns (`"*"`, `"**"`, `"order.*"`, `"*.failed"`, `"store.*.committed"`, `"ops.**"`). Ideal for cross-cutting telemetry, audit trails, and dynamic routing. | `Event.Payload` is `any`; handlers that inspect payload fields either use `SubscribeTyped[T]` or type assertions. |
| **Compile-Time Generic Typed Topics** | `Topic[T]` (`NewTopic[T]`), `SubscribeTyped[T]`, `PublishTyped[T]`, `PublishAsyncTyped[T]` | Compile-time payload type safety (`func(ctx, T, Event) error`) without reflection or a mandatory base struct; compatible with wildcard observers and middleware on the same `Bus`. | Requires a known topic name and payload type `T` at registration/publish sites; mismatches on dynamic publishes return `ErrPayloadTypeMismatch`. |
| **Self-Named Domain Event Structs** | `NamedEvent` (`EventName() string`), `PublishStruct[T]` | Domain structs carry their canonical event name alongside typed fields. | Coupling event name to Go type means one struct maps to one canonical topic name. |

Out of scope for `rawgo-events`: durable disk persistence, cross-process brokers, distributed network fan-out, cron scheduling, and multi-attempt retry workflows. Those capabilities live in `rawgo-store`, `rawgo-queue`, and `rawgo-microservice` and are composed by MVC or the consuming application.

---

## Delivery & Concurrency Behavior Matrix

| Dimension | Synchronous (`Publish` / `PublishWithReport`) | Asynchronous (`PublishAsync` / `PublishAsyncWithReport`) |
| --- | --- | --- |
| **Publish vs. Subscribe / Unsubscribe Races** | Atomic copy-on-write snapshot at admission. Subscriptions added after the snapshot are excluded. If `Unsubscribe()` races during fan-out before a handler starts, that handler is skipped (`StatusSkippedUnsubscribed`). | Atomic snapshot at admission. If `Unsubscribe()` races while a delivery is queued before a worker dequeues it, execution is skipped (`StatusSkippedUnsubscribed`). In-flight handlers complete cooperatively; use `sub.Wait(ctx)` or `sub.UnsubscribeWait(ctx)` for quiescence. |
| **Ordering (`Priority` & FIFO Tie-Break)** | Strict `(Priority DESC, RegistrationID ASC)` sequential execution on the caller's goroutine. Invocation order equals completion order. | Enqueued in `(Priority DESC, RegistrationID ASC)` order. Strict sequential invocation & completion when `Workers == 1` or `SubscribeOptions{Serial: true}`. Concurrent across distinct non-serial handlers when `Workers > 1`. |
| **Handler Self-Concurrency** | Concurrent `Publish` callers may invoke the same handler concurrently unless `SubscribeOptions{Serial: true}` or `MaxConcurrent: N` is set. | Multiple workers may invoke the same handler concurrently unless `SubscribeOptions{Serial: true}` (`MaxConcurrent: 1`) or `MaxConcurrent: N` is set. |
| **One-Shot (`Once: true`) Claim** | Claimed atomically (`CompareAndSwap`) immediately before execution. Pre-admission rejection (`ctx.Err() != nil`) does not consume the claim; handler error/panic after claim consumes it (at-most-once invocation). | Claimed atomically once queue/byte capacity is confirmed at admission. Pre-admission rejection (`ctx.Err() != nil`, `ErrAsyncQueueFull`) does not consume the claim. |
| **Meaning of Return & Outcomes** | Returns after all eligible handlers complete (or stop on first error/cancellation). Outcomes: `OutcomeCompleted`, `OutcomeUnmatched`, `OutcomeFailed`, `OutcomePartial`, `OutcomeCanceled`, `OutcomeRejected`. | Returns once admission completes (`OutcomeAccepted`, `OutcomeUnmatched`, `OutcomePartial`, `OutcomeRejected`, `OutcomeDropped`, `OutcomeCoalesced`, `OutcomeCanceled`). Call `AsyncReceipt.Wait(ctx)` to await completion. |
| **Reentrancy & Cycle Protection** | Handlers may safely call `Subscribe`, `Unsubscribe`, `Publish`, and `PublishAsync` (no locks held during callbacks). Synchronous recursion is bounded by `MaxPublishDepth` (default `32`, `ErrMaxPublishDepthExceeded`). | Worker callbacks may call `Subscribe`, `Unsubscribe`, `Publish`, and `PublishAsync`. Calling blocking `Shutdown` or saturated `AdmissionWait` from inside a worker returns `ErrReentrantLifecycle` to prevent worker self-deadlock. |
| **Context Cancellation** | Checked before admission and between handlers; passed directly to handlers without detachment. | Checked before admission, while waiting (`AdmissionWait`), and when dequeued before handler execution (`StatusCanceled`). Passed directly to handlers unless `DetachContext: true` is explicitly set. |
| **Payload Ownership** | `Event` struct header is copied by value (`Metadata` cloned when `CloneMetadata: true`). Reference payloads (pointers, slices, maps) share underlying memory unless caller clones them. | Same value-header semantics; internal ring-buffer slots are zeroed immediately upon dequeue, eviction, or abandonment so payloads are never pinned after completion. |

---

## Resource Budgets, Defaults & Admission Policies

| Parameter | Default | Scope & Accounting Unit |
| --- | --- | --- |
| `MaxWorkers` (`AsyncConfig.Workers`) | `2` | Exact number of background worker goroutines started by `StartAsyncWorkers` / `StartAsync`. Zero extra waiter/fallback goroutines are spawned. |
| `QueueCapacity` (`AsyncConfig.QueueCapacity`) | `128` | Maximum queued subscriber delivery tasks waiting for a worker. |
| `MaxQueuedBytes` (`AsyncConfig.MaxQueuedBytes`) | `16 MiB` | Maximum estimated/declared payload + envelope bytes across queued async deliveries (`EstimateEventBytes` / `ByteSizer` / `Event.ByteSize`). |
| `SubscribeOptions.MaxPending` | `0` (uses global queue) | Optional per-subscription pending (queued + in-flight) async quota to isolate slow subscribers from fast subscribers. |
| `MaxSubscriptions` | `10,000` | Maximum active subscriptions per `Bus` (`ErrSubscriptionLimitReached`). |
| `MaxPublishDepth` | `32` | Maximum synchronous recursive `Publish` depth (`ErrMaxPublishDepthExceeded`). |
| `HistoryLimit` / `DeadLetterLimit` | `256` / `256` | Circular ring-buffer capacity for flight-recorder entries (`SetHistoryLimit(0)` disables retention). |
| `MaxHistoryPayloadBytes` | `4,096 B` | Truncates oversized `[]byte` / `string` payloads retained in the flight recorder. |

### Overload Admission Policies (`AdmissionPolicy`)

- **`AdmissionReject` (Default)**: Immediately rejects deliveries exceeding `QueueCapacity`, `MaxQueuedBytes`, or `MaxPending` with `ErrAsyncQueueFull` (or `ErrAsyncByteBudgetExceeded`).
- **`AdmissionWait`**: Blocks the publisher until capacity is reclaimed or `ctx.Done()` fires.
- **`AdmissionDropNewest`**: Drops the incoming delivery (`ErrAsyncDropped`, `OutcomeDropped`), increments `DeliveriesDroppedTotal` and `AsyncDroppedTotal`, and fires observation hooks.
- **`AdmissionDropOldest`**: Evicts the oldest unstarted queued delivery (`DeliveriesEvictedTotal`, `StatusEvicted`) to make room for the new delivery.
- **`AdmissionCoalesce`**: Updates an existing unstarted queued delivery for the same subscriber and `Event.CoalesceKey` (or `Event.Name`) in place (`DeliveriesCoalescedTotal`, `OutcomeCoalesced`).

### Multi-Subscriber Admission (`Partial` vs. `Atomic`)

- **Default (`AtomicMultiSubscriberAdmission: false`)**: Each matched subscriber is evaluated against its `MaxPending` quota and queue capacity independently. A slow subscriber at its `MaxPending` limit is rejected while fast subscribers continue accepting and processing deliveries (`OutcomePartial`).
- **All-or-Nothing (`AtomicMultiSubscriberAdmission: true` or `PublishOptions{AtomicAdmission: &trueVal}`)**: Pre-checks capacity for all matched subscribers under the queue lock; if any subscriber or global budget cannot accept the event, zero deliveries are enqueued (`OutcomeRejected`).

---

## Governance, Audit vs. Operational Channels, Envelope Security & CEP

- **Envelope Metadata & Payload Isolation (`EventEnvelopeMeta`, `PayloadCloner`)**:
  - `ApplyEnvelopeMeta` / `ExtractEnvelopeMeta` attach optional correlation, causation, tenant, actor, schema-version, `EventKind` (`KindDomain`, `KindOperational`, `KindAudit`), and `DeliveryGuarantee` fields without imposing a mandatory base struct.
  - Enabling `BusConfig{IsolateSubscriberPayloads: true}` (or `PublishOptions{IsolatePayloads: &trueVal}`) deep-clones mutable map/slice/byte payloads (or invokes `PayloadCloner.ClonePayload()`) per subscriber. In `PublishAsync`, `PayloadCloner` and `SubscriptionAuthorizer` callbacks execute outside internal queue locks so callbacks may safely call `Bus.Stats()` or `Bus.PublishAsync(...)` without self-deadlock.
- **Secret & PII Redaction (`RedactEvent`, `RedactSensitiveMap`)**:
  - Token-aware recursive redaction replaces sensitive keys (`password`, `secret`, `token`, `api_key`, `authorization`, `cookie`, `ssn`, etc.) with `"[REDACTED]"` before flight-recorder retention (`RedactHistoryPayloads`, enabled by default) and outbound `ToUniversalEnvelope` serialization.
- **Mandatory Audit vs. Best-Effort Operational Dispatch**:
  - `PublishAudit` (`RegisterAuditSink`, `AuditSink`) executes synchronously and **fails closed** (`ErrAuditSinkFailed`): any sink error, panic, context cancellation, or synchronous audit listener failure aborts and returns a non-nil error rather than silently dropping compliance records.
  - `PublishOperational` is non-blocking and best-effort: listener panics are recovered, async drops/evictions never stall callers, and per-topic counters are bounded by `TopicMetricsLimiter` (`DefaultMaxTrackedTopics = 1024`), routing excess dynamic topics into `OverflowTopicBucket` (`"__overflow__"`).
- **Access-Controlled Realtime Subscriptions (`SubscribeAuthorized`, `PublishAuthorizedRealtime`)**:
  - Evaluates subscriber-level and publish-level `SubscriptionAuthorizer` predicates (`StatusUnauthorized` / `ErrSubscriptionUnauthorized` on denial). Publish-level authorization gates and operational panic-recovery flags are scoped strictly to the immediate publish call and **never** leak into re-entrant child `Bus.Publish` / `Bus.PublishWithReport` domain publications invoked inside a listener.
- **Portable Signed Universal Envelope (`UniversalEventEnvelope`, `IngestUniversalEnvelope`)**:
  - Canonical JSON v3 wire envelope (`rawnode.events` / `rawgo.events`) with optional `SignHMACSHA256` / `VerifyHMACSHA256`, TTL expiry (`ErrUniversalEnvelopeExpired`), hop-count limits (`ErrUniversalEnvelopeHopLimit`), and bounded replay deduplication (`SeenEventWindow`, `ErrUniversalEnvelopeDuplicate`).
- **In-Process Complex Event Processing (`CEPEngine`)**:
  - Event-time `WatermarkPolicy` with bounded out-of-orderness and `LateEventRecord` reporting; tumbling, sliding, and session `WindowSpec` aggregations (`count`, `sum`, `min`, `max`, `avg`, `distinct_count`); sequence/contiguity/negation `PatternBuilder` & `ParsePatternDSL` (`WITHIN` timeouts, `KeyBy` partitioning); and windowed inner/left `StreamJoinSpec` joins. State is in-memory per `CEPEngine` instance (not disk-checkpointed).

---

## Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
```
