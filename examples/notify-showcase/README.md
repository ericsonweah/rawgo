# `github.com/ericsonweah/rawgo/examples/notify-showcase`

Standalone reference application exercising `github.com/ericsonweah/rawgo/primitives/notify` (`rawgo-notification`) without MVC or sibling primitives:

1. **Minimal Single-Recipient Dispatch**: Application-owned `DeliveryHandler` with destination normalization, privacy masking, and `OutcomeConfirmed` correlation.
2. **Multi-Channel Preferences, Explicit Fallback & Uncertainty Safety**: Demonstrates recipient channel preferences, fallback from a permanently failed primary channel to a secondary channel, and verification that an `OutcomeUncertain` primary timeout never triggers a duplicate fallback delivery.
3. **Planning Preview, Quiet Hours (Cross-Midnight & DST), and Stale-Plan Safety Recheck**: Demonstrates `Dispatcher.Plan` side-effect-free evaluation across the `America/New_York` DST spring-forward boundary and proves `Dispatcher.ExecutePlan` catches post-plan opt-outs (`ReasonOptedOutAfterPlan`).
4. **Bounded Batch Fan-Out & Durable Outbox Crash Recovery**: Demonstrates partial batch outcomes, duplicate recipient/destination suppression, and `OutboxStore.RecoverStaleAttempted` transitioning mid-crash attempts to `OutboxStateUncertain`.

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run .
```
