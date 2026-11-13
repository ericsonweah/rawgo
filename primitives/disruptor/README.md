# github.com/ericsonweah/rawgo/primitives/disruptor

Standalone zero-dependency LMAX Disruptor-style lock-free ring buffer and deterministic price-time priority Limit-Order Book (LOB) matching engine for RawGo.

## Capabilities
- **Mechanical-Sympathy Cache-Line-Padded Sequences (`ringbuffer.go`)**: `PaddedSequence` (128-byte cache-line isolated atomic sequence counter preventing false sharing across CPU cores), `SequenceBarrier`, `BusySpinWaitStrategy`, and `YieldingWaitStrategy`.
- **Wait-Free Single-Producer & CAS Multi-Producer RingBuffer (`RingBuffer[T]`)**: Power-of-two pre-allocated ring buffer with bitwise index masking, consumer gating sequence backpressure, batch publication (`ClaimNext`, `ClaimBatch`, `Publish`, `PublishBatch`), and 0-alloc slot mutation.
- **Deterministic Price-Time Priority Limit-Order Book (`orderbook.go`)**: Supports `LIMIT`, `MARKET`, `IOC` (Immediate-Or-Cancel), `FOK` (Fill-Or-Kill), and `POST_ONLY` (Maker-Only) orders, $O(1)$ cancel lookup, L2 market depth snapshots, VWAP calculation, and `DisruptorMatchingEngine`.
