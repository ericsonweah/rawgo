# RawGo Standalone Queue Showcase (`examples/queue-showcase`)

This standalone Go application consumes `github.com/ericsonweah/rawgo/primitives/queue` directly without `github.com/ericsonweah/rawgo/mvc`, sibling checkouts, or third-party dependencies.

## Capabilities Demonstrated

1. **Durable Embedded WAL & Schema Versioning**: Initializes `queue.New` with a single-writer WAL file (`queue.wal`), registers schema versions via `RegisterSchemaVersions`, and registers strongly-typed handlers via `queue.RegisterTyped`.
2. **Scoped Producer Idempotency Keys**: Dispatches `PayoutPayload` with `WithIdempotencyKey("idem_po_1001")`, proving that duplicate submissions with identical payloads return the existing `Job` idempotently while conflicting payloads fail with `queue.ErrIdempotencyConflict`.
3. **Pull-Based Atomic Reservation (`Reserve` / `RenewLease` / `Ack`)**: Claims work from a named queue (`exports`), extends the visibility lease with `RenewLease`, and durably acknowledges completion with `Ack`.
4. **Dead-Letter Queue & Deliberate Replay (`ReplayJob`)**: Inspects `DeadLetters()`, replays a failed job in place (`ReplayInPlace`) with a corrected payload (`ReplayReplacePayload`), and verifies that `AttemptHistory` preserves the full audit trail across attempts.
5. **Online Backup, Verification, Restore & Bounded Retention**: Creates a crash-safe snapshot via `Backup`, verifies and restores it via `RestoreBackup`, and reclaims completed terminal jobs via `PurgeTerminal`.

## Verification

```bash
cd examples/queue-showcase
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go run .
```
