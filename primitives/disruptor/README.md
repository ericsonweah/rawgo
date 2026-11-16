# github.com/ericsonweah/rawgo/primitives/disruptor (`v0.2.0`)

Standalone zero-dependency LMAX Disruptor-style lock-free ring buffer, mechanical-sympathy Diamond dependency pipeline, competing-consumer work pool, and deterministic price-time priority Limit-Order Book (LOB) matching engine for RawGo.

## Capabilities (`v0.2.0`)
- **Mechanical-Sympathy Cache-Line-Padded Sequences (`ringbuffer.go`)**: `PaddedSequence` (128-byte cache-line isolated atomic sequence counter preventing false sharing across CPU cores), `SequenceBarrier`, `BusySpinWaitStrategy`, `YieldingWaitStrategy`, and `SleepingWaitStrategy`.
- **Wait-Free Single-Producer & CAS Multi-Producer RingBuffer (`RingBuffer[T]`)**: Power-of-two pre-allocated ring buffer with bitwise index masking, consumer gating sequence backpressure, zero-allocation batch publication (`ClaimNext`, `ClaimBatch`, `Publish`, `PublishBatch`, `PublishBatchFunc`), and in-place slot mutation.
- **Diamond Dependency Pipeline (`diamond_pipeline_and_workpool.go`)**: `DiamondPipeline[T]` (`NewDiamondPipeline`) executes Stage 1A (`JournalConsumer`) and Stage 1B (`ReplicationConsumer`) concurrently off the producer cursor while Stage 2 (`BusinessLogicConsumer`) waits on a composite `SequenceBarrier` over both upstream cursors with `endOfBatch` I/O coalescing.
- **Lock-Free Competing-Consumer `WorkPool[T]` (`diamond_pipeline_and_workpool.go`)**: Atomic work-claiming sequence cursor with per-worker cache-line-padded gating sequences ensuring exact-once event execution across $W$ workers and $P$ concurrent producers without duplicates, drops, or data races (`NewWorkPool`, `Start`, `Shutdown`, `ProcessedCount`).
- **Deterministic Price-Time Priority Limit-Order Book (`orderbook.go`)**: Supports `LIMIT`, `MARKET`, `IOC` (Immediate-Or-Cancel), `FOK` (Fill-Or-Kill), and `POST_ONLY` (Maker-Only) orders, $O(1)$ cancel lookup, L2 market depth snapshots, VWAP calculation, and `DisruptorMatchingEngine`.
