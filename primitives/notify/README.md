# `github.com/ericsonweah/rawgo/primitives/notify` (`rawgo-notification` `v0.2.0`)

Standalone, 100% zero-third-party-dependency notification decision, preference evaluation, quiet-hour policy, channel orchestration, bounded fan-out, and application-handler dispatch primitive for Go (`go1.27`).

Importing `github.com/ericsonweah/rawgo/primitives/notify` or constructing a `Dispatcher` (`New` / `NewDispatcher`) starts **zero** background goroutines, opens **zero** network sockets, registers **zero** global variables, and sends **zero** notifications.

---

## Ownership Boundaries

`rawgo-notification` owns notification decisions and orchestration:
- Recipient and audience resolution through application-supplied resolvers (`AudienceResolver`, `DestinationResolver`).
- Deterministic preference and delivery policy evaluation (`PreferenceProvider`, `CategoryPolicy`, `TenantPolicy`).
- Side-effect-free planning/preview (`Dispatcher.Plan`) and repeat safety verification before actual delivery (`Dispatcher.ExecutePlan`, `Dispatcher.Send`).
- Application-provided channel handler invocation (`DeliveryHandler` / `Channel`) with bounded retry, provider `Retry-After` hints, and explicit fallback orchestration.
- Per-recipient and per-channel outcome reporting (`DispatchReport`, `RecipientReport`, `ChannelOutcome`).

`rawgo-notification` **never** imports or depends on `rawgo-mail`, `rawgo-phone`, `rawgo-queue`, `rawgo-ws`, `rawgo-sql`, `rawgo-redis`, or MVC packages. External transports (SMTP, SMS, push, WebSockets, database outboxes) are connected by the consuming application or MVC layer outside this module's dependency graph.

---

## Deterministic Selection & Preference Precedence

Candidate channels and consent are evaluated in strict order:

1. **Input, Tenant Scope & Expiry Validation**: Malformed inputs, cross-tenant preference mismatches (`ErrCrossTenantAccess`), or expired notifications (`ExpiresAt <= now`, `ErrNotificationExpired`) resolve immediately to `OutcomeRejected`.
2. **Authorized Emergency / Mandatory Override (`SelectionSourceEmergencyOverride`)**: Bypasses recipient opt-outs and quiet hours **only** when the category is registered on the `Dispatcher` with `CategoryPolicy{Mandatory: true}` **and** the configured `EmergencyAuthorizer` explicitly grants authorization. Caller-supplied `Metadata` or `PriorityUrgent` can **never** enable mandatory override.
3. **Recipient Consent & Opt-Outs**:
   - Global opt-out (`GlobalOptOut: true`) -> `OutcomeSuppressed` (`ReasonGlobalOptOut`).
   - Category opt-out (`CategoryOptOut[category]: true`) -> `OutcomeSuppressed` (`ReasonCategoryOptOut`).
   - Missing required explicit category opt-in (`CategoryPolicy.RequireExplicitOptIn: true` and `CategoryOptIn[category] != true`) -> `OutcomeSuppressed` (`ReasonMissingExplicitConsent`).
   - Per-channel opt-out (`ChannelOptOut[channel]: true`) -> suppresses that channel (`ReasonChannelOptOut` or `ReasonOptedOutAfterPlan`).
   - **Priority never overrides consent or channel restrictions.**
   - **Absent vs. Failed Preference Lookup**: `PreferenceProvider.LookupPreferences` returns `(prefs, found, err)`. Returning `(nil, false, nil)` records `PreferenceStateAbsent` and falls back to category/tenant/application defaults. Returning `err != nil` records `PreferenceStateFailed` and fails closed with `OutcomeRejected` (`ReasonPreferenceLookupFailed`, `ErrPreferenceLookupFailed`) so a database outage never bypasses user opt-outs.
4. **Tenant & Dispatcher Channel Restrictions**: Enforces `TenantPolicy.Suspended`, `TenantPolicy.DisabledChannels`, `TenantPolicy.AllowedChannels`, and `Dispatcher.SetChannelEnabled`.
5. **Candidate Channel Selection Precedence**:
   - `SelectionSourcePerSendRequest` (`Request.Channels`)
   - `SelectionSourceRecipientCategory` (`RecipientPreferences.CategoryChannels[category]`)
   - `SelectionSourceRecipientPreference` (`RecipientPreferences.PreferredChannels`)
   - `SelectionSourceCategoryPolicy` (`CategoryPolicy.DefaultChannels`)
   - `SelectionSourceTenantPolicy` (`TenantPolicy.DefaultChannels`)
   - `SelectionSourceApplicationDefault` (`Config.DefaultChannels`, default `["in_app"]`)
   - All candidate channels are filtered against per-send `AllowedChannels` and `ExcludedChannels`.

---

## Explicit Outcome Model, Retries, Uncertainty & Fallback

| `OutcomeStatus` | Meaning | Triggers Retry? | Triggers Fallback? |
| --- | --- | --- | --- |
| `OutcomeAccepted` (`"accepted"`) | Application handler returned `nil` error. Does **not** imply downstream device display or user reading. | No | No |
| `OutcomeConfirmed` (`"confirmed"`) | Handler returned explicit confirmation (`HandlerResult{Confirmed: true}`). | No | No |
| `OutcomeSuppressed` (`"suppressed"`) | Prevented by policy (opt-out, disabled channel, duplicate recipient, idempotency duplicate, frequency cap, coalescing). | No | Yes (when `FallbackMode != FallbackNone`) |
| `OutcomeDeferred` (`"deferred"`) | Ineligible due to recipient-local quiet hours or rate window; reports `NextEligibleAt` without implying background scheduling. | No | No |
| `OutcomeRejected` (`"rejected"`) | Failed before handoff (validation, expiry, failed preference/destination lookup, missing handler, render error). | No | Yes (for missing/invalid channel destination when fallback configured) |
| `OutcomeFailedTransient` (`"failed_transient"`) | Retryable handler error exhausted `RetryPolicy`. | Yes (up to `MaxAttempts` / `MaxElapsedTime` / `ExpiresAt`) | Only when `FallbackMode == FallbackOnTransientExhausted` |
| `OutcomeFailedPermanent` (`"failed_permanent"`) | Non-retryable `PermanentError`. | No | When `FallbackMode` is `FallbackOnPermanentFailure` or `FallbackOnTransientExhausted` |
| `OutcomeUncertain` (`"uncertain"`) | Context cancellation/timeout occurred *during* handler execution, handler panicked, or handler returned `UncertainError`. | **No** (default `RetryOnUncertain: false`) | **No** (default `AllowFallbackOnUncertain: false` prevents duplicate delivery) |

---

## Resource Budgets, Concurrency & Data Protection

| Parameter | Default | Behavior |
| --- | --- | --- |
| `MaxRecipientsPerBatch` | `1,000` | Rejects oversized fan-out requests before execution (`ErrTooManyRecipients`). |
| `MaxChannelsPerNotification` | `16` | Rejects excessive channel lists (`ErrTooManyChannels`). |
| `MaxPayloadBytes` | `256 KiB` | Rejects oversized payloads (`ErrPayloadTooLarge`). |
| `MaxConcurrentHandlers` | `32` | Bounded semaphore across handler executions; enforces `OverloadReject`, `OverloadWait`, or `OverloadHandOff` (`OutboxStore`). |
| `MaxInboxItems` | `10,000` | Bounded FIFO capacity for the in-app inbox. |
| `HistoryLimit` | `512` | Bounded circular ring buffer of privacy-redacted `ChannelOutcome` records. |
| `IdempotencyTTL` | `24h` | Process-local two-phase reservation (`MemoryIdempotencyStore`, max `10,000` keys) scoped to `(TenantID, RecipientID, Channel, IdempotencyKey)`. |

- **Privacy & Redaction**: Private destinations (emails, phone numbers, webhook URLs, device tokens) are masked via `MaskDestination` in `ChannelOutcome.MaskedDestination`, `DispatchPlan`, and `ObservationHooks` unless `IncludeSensitiveDiagnostics: true` is explicitly enabled. Sensitive metadata keys (`password`, `secret`, `token`, `api_key`, `authorization`, `webhook_url`) are redacted via `RedactMetadata`.
- **Payload Isolation**: Each handler attempt receives a deep-cloned `DeliveryEnvelope` (`Payload` and `Metadata` copied) so one handler cannot mutate another channel's or recipient's content.

---

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go vet ./...
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -bench=. -benchmem -run='^$' ./...
```
