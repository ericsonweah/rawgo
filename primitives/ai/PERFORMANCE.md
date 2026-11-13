# Performance Characteristics — `github.com/ericsonweah/rawgo/primitives/ai`

- **Zero Startup Overhead**: Package import and `NewClient` allocate zero goroutines and open zero network connections.
- **Streaming Backpressure**: `Stream` uses a pull-based `Next() (StreamEvent, error)` cursor backed by a `16 KiB` `bufio.Reader` (`sseDecoder`), allowing callers and `WriteSSEResponse` to flush tokens incrementally without buffering full responses in memory.
- **Lock-Free Budget Accounting**: `BudgetTracker` uses `sync/atomic.Int64` counters for zero-lock contention under concurrent multi-goroutine AI traffic.
- **Deterministic Offline Vector Embeddings**: `DeterministicProvider.Embed` generates unit-normalized `float64` vectors via `crypto/sha256` with zero network I/O for sub-millisecond CI test execution.
