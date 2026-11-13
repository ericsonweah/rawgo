# `examples/events-showcase` — Standalone `rawgo-events` Application Showcase

This example demonstrates consuming `github.com/ericsonweah/rawgo/primitives/event` (`rawgo-events`) directly in an ordinary Go application with zero MVC or sibling primitive dependencies.

## Scenarios Demonstrated

1. **Multi-Subscriber Dispatch, Wildcards, Typed Topics & Cleanup**:
   - Publishes strongly typed `OrderPlaced` events via `event.NewTopic[OrderPlaced]("commerce.order.placed")` alongside hierarchical wildcard observers (`commerce.**`, `commerce.order.*`).
   - Exercises atomic one-shot (`Once: true`) promotional listeners and explicit `Subscription.UnsubscribeWait(ctx)` quiescence cleanup.
2. **Ordered Synchronous Dispatch & Visible Handler Errors**:
   - Executes subscribers in deterministic `(Priority DESC, RegistrationID ASC)` order.
   - Collects structured `*event.HandlerError` values across both explicit error returns and recovered panics via `event.HandlerErrors(err)`.
3. **Bounded Asynchronous Dispatch, Slow-Subscriber Isolation, Overload & Cancellation**:
   - Isolates a slow, serialized subscriber (`MaxPending: 1, Serial: true`) from a fast subscriber so fast subscribers continue processing on available workers (`OutcomePartial`).
   - Exercises `AdmissionReject`, `AdmissionCoalesce`, `AdmissionDropOldest`, and pre-execution context cancellation of queued deliveries.
4. **Graceful Shutdown & Non-Cooperative Handler Diagnostics**:
   - Demonstrates `Bus.Shutdown(ctx)` when a handler ignores `ctx.Done()`, inspecting the returned `event.ShutdownReport` (`TimedOut`, `ActiveWorkersRemaining`, `AbandonedQueuedDeliveries`, and `OccupiedSubscriptions`).

## Running and Testing

```sh
cd examples/events-showcase
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run .
```
