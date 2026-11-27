# `examples/concurrency-showcase` — Standalone `rawgo-concurrency` Consumer

Demonstrates direct standalone consumption of `github.com/ericsonweah/rawgo/primitives/concurrency` without `github.com/ericsonweah/rawgo/mvc`:

1. **Bounded Task Execution (`Executor`)**: Submitting typed tasks (`SubmitValue`) with shared weighted budgets and clean `Shutdown`.
2. **Bounded Fan-Out & Cancellation (`TaskGroup` & `ResultGroup`)**: Cancelling sibling tasks on failure (`CancelOnError`) and collecting ordered results with bounded retention.
3. **Composable Concurrent Pipelines (`RunStage`, `Pipe`, `CollectStream`)**: Order-preserving concurrent transformation (`OrderPreserveInput` with bounded `MaxReorderBuffer`) and early consumer exit cancelling upstream readers.
4. **Shared Weighted Budgets (`Budget`)**: Rejecting impossible reservations (`ErrWeightExceedsCapacity`) immediately, surfacing overload (`ErrInsufficientCapacity` / `ErrOverloaded`), and verifying zero leaked reservations.
5. **Honest Shutdown Reporting**: Detecting uncooperative tasks via `*ShutdownTimeoutError` (`ErrShutdownTimeout`) without releasing held budget leases prematurely.

## Verification

```bash
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=1 go test -race -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run .
```
