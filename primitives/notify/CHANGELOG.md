# Changelog — `github.com/ericsonweah/rawgo/primitives/notify` (`rawgo-notification`)

## `v0.2.0` (2026-11-06)

### Added
- **Unified Orchestration & Decision Engine (`Dispatcher.Plan`, `Dispatcher.ExecutePlan`, `Dispatcher.Send`, `Dispatcher.DispatchBatch`)**:
  - Deterministic 6-layer channel selection precedence (`SelectionSource`) and consent evaluation (`GlobalOptOut`, `CategoryOptOut`, `RequireExplicitOptIn`, `ChannelOptOut`).
  - Explicit distinction between absent preferences (`PreferenceStateAbsent`) and failed preference lookups (`PreferenceStateFailed` failing closed with `ErrPreferenceLookupFailed`).
  - Authorized mandatory/emergency category override (`CategoryPolicy{Mandatory: true}` + `EmergencyAuthorizer`), immune to caller `Metadata` or `Priority`.
  - Recipient-local quiet hours (`QuietHoursPolicy`, `EvaluateQuietHours`) supporting cross-midnight windows, day-of-week filters, Daylight-Saving Time (DST) transitions, and configurable `MissingZonePolicy` / `InvalidZonePolicy`.
  - Repeat safety checks on `ExecutePlan` and `ProcessOutboxPending` preventing stale previews or queued snapshots from bypassing post-plan opt-outs (`ReasonOptedOutAfterPlan`) or expiry (`ErrNotificationExpired`).
- **Explicit Outcome Model & Failure Semantics**:
  - `OutcomeAccepted`, `OutcomeConfirmed`, `OutcomeSuppressed`, `OutcomeDeferred`, `OutcomeRejected`, `OutcomeFailedTransient`, `OutcomeFailedPermanent`, and `OutcomeUncertain`.
  - `RetryableError`, `PermanentError`, and `UncertainError` helpers with provider `Retry-After` hints, exponential backoff, jitter, and deadline/expiry budget checks.
  - Explicit `FallbackPolicy` (`FallbackOnPolicyOrPreHandoff`, `FallbackOnPermanentFailure`, `FallbackOnTransientExhausted`) that never triggers duplicate fallback after `OutcomeUncertain` by default.
- **Scoped Idempotency, Frequency Caps, Coalescing & Outbox Handoff**:
  - `MemoryIdempotencyStore` with two-phase atomic reservation (`Reserve`, `Commit`, `Release`) scoped to `(TenantID, RecipientID, Channel, IdempotencyKey)`.
  - `MemoryFrequencyCapStore` for sliding-window frequency caps and burst coalescing.
  - `OutboxStore` / `MemoryOutboxStore` with versioned JSON serialization (`OutboxSchemaVersion = 1`) and `RecoverStaleAttempted` crash-uncertainty recovery (`OutboxStateUncertain`).
- **Lifecycle, Privacy & Performance**:
  - Lock-free atomic copy-on-write registry snapshot, cached IANA time-zone loader, and pooled reentrancy context.
  - Privacy-safe destination masking (`MaskDestination`) and metadata redaction (`RedactMetadata`) by default.
  - Bounded concurrency (`MaxConcurrentHandlers`), bounded inbox (`MaxInboxItems`), bounded outcome history (`HistoryLimit`), and optional explicitly started async worker pool (`StartAsync`, `EnqueueAsync`, `Shutdown`).

### Compatibility
- 100% backward compatible with `v0.1.0` (`NewDispatcher`, `Options`, `RegisterChannel`, `Dispatch`, `ListForRecipient`, `GetForRecipient`, `MarkReadForRecipient`, `WebhookChannel`, `VerifyWebhookSignature`).
