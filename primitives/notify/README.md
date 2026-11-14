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

## Channel-Aware Safe Markdown, Recipient-Isolated Inbox & Outbound Rate Limiting

- **Channel-Aware Safe Markdown Rendering (`FormatMarkdownForChannel`, `TemplateRenderer`)**:
  - Renders a single Markdown notification source appropriately per target channel:
    - `mail`: Escaped HTML + plain-text `multipart/alternative` (`HTMLBody` + `Body`).
    - `in_app`: Sanitized HTML (`HTMLBody`), sanitized Markdown (`MarkdownBody`), plain summary (`Body`), and validated `ActionURL`.
    - `webhook` / `chat`: Sanitized Markdown preserving emphasis, inline code, lists, and safe links while escaping raw HTML tags.
    - `sms` / `push`: Compact plain text stripped of Markdown formatting and unsafe link schemes.
  - `SanitizeNotificationURL` enforces an explicit `http://`, `https://`, `mailto:`, or safe relative-path (`/path`) allowlist, rejecting `javascript:`, `data:`, and `vbscript:` URIs across both inline links and `ActionURL`.
  - `TemplateRenderer` supports locale fallback (`Register`, `DefaultLocale`) and placeholder interpolation before per-channel formatting.
- **Pluggable Tenant- & Recipient-Isolated In-App Inbox (`InboxStore`)**:
  - Built-in `MemoryInboxStore` (process-local FIFO) and `FileInboxStore` (atomic temp-file + rename JSON snapshot persistence), or custom database adapters implementing `InboxStore`.
  - Enforces strict `(TenantID, RecipientID)` isolation on `ListInboxPage` (cursor & offset pagination, `UnreadOnly`, automatic expiry filtering), `UnreadCount`, `MarkRead`, `MarkUnread`, `MarkAllRead`, `Dismiss`, and `PruneExpiredInbox`.
  - In-app inbox persistence occurs **only** after recipient consent, opt-out, quiet-hour, and rate-limit checks pass for the `in_app` channel (never bypassing user opt-outs).
- **Per-Channel Token-Bucket Rate Limiting (`ChannelRateLimiter`)**:
  - Configurable via `Config.ChannelRateLimits` or hot-swapped safely at runtime via `Dispatcher.SetChannelRateLimiter` / `Dispatcher.ChannelRateLimiter` (synchronized under `cfgMu` RWMutex).
  - Supports non-blocking `Allow`, delay-computing `Reserve`, and context-aware `Wait(ctx, channel)`. When one channel's bucket is exhausted during `Send`, only that channel transitions to `OutcomeDeferred` (`ReasonChannelRateLimited`, reporting `NextEligibleAt`) while sibling channels (e.g., `in_app`) proceed independently.
- **Limitations**: `MemoryIdempotencyStore`, `ChannelRateLimiter`, and `MemoryInboxStore` are single-process state stores; multi-instance deployments should inject shared `IdempotencyStore`, `OutboxStore`, and `InboxStore` implementations.

---

## Isolated Verification

```sh
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race ./...
```
