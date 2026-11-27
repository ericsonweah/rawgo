# `examples/journal-showcase` — Standalone Non-Queue Journal Consumer

This standalone Go application consumes `github.com/ericsonweah/rawgo/primitives/journal` directly through its public API without MVC or `rawgo-queue`.

## Demonstrated Non-Queue Workflows

1. **Replayable Domain Event Sourcing & Resumable Projection Processor (`LedgerProjection`)**:
   - Appends domain events (`account.credited`, `account.fee`) and atomic multi-record transfer batches (`AppendBatch` with `transfer.debit` + `transfer.credit`).
   - Materializes account balances by replaying from a durable consumer checkpoint (`LoadCheckpoint` / `SaveCheckpoint`), stops mid-stream after seq `2`, reopens the journal from disk, and resumes from seq `3` without double-applying events.
2. **Multi-Consumer Streaming, Live Following & Retention Gap Detection**:
   - Streams record payloads via `Reader.OpenPayloadReader` (`io.ReadCloser`) for a compliance archiver.
   - Tailing live events via `Follow(ctx, fromSeq)` without polling.
   - Reclaims older sealed segments via `CompactBefore` and reports the exact truncated cursor gap (`GapFromSeq..GapToSeq`) to a lagging consumer.
   - Runs offline structural and CRC verification via `journal.Verify(dir)`.

## Verification

```bash
cd examples/journal-showcase
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local CGO_ENABLED=0 go run .
```
