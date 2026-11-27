# `scheduler-showcase` — Standalone `rawgo-scheduler` Reference Application

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/scheduler` directly in an ordinary Go `net/http` application without adopting the RawGo MVC framework, including:

1. **IANA Time-Zone & DST Spring-Forward Handling**: `ny.market_open` (`30 2 * * *` in `America/New_York` across `2026-03-08`).
2. **Coalesced Misfire Recovery**: `heartbeat.fixed_rate` (`MisfireCoalesce` + `OverlapSkip`).
3. **Application-Level Queue Dispatch**: `settlement.hourly_export` (`KindFixedDelay` + `ExecutionModeDispatch`) forwarding `scheduler.DispatchEnvelope` to `github.com/ericsonweah/rawgo/primitives/queue` with `IdempotencyKey` deduplication while preserving zero inter-primitive dependencies.
4. **Durable WAL/Snapshot Restart Recovery**: Reconstructing schedules and occurrence watermarks across restarts.

## Run Tests

```sh
cd examples/scheduler-showcase
GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -v -race ./...
```
