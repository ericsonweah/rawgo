# Performance Characteristics — `github.com/ericsonweah/rawgo/primitives/search`

- **Read Concurrency**: `Engine.Search`, `Get`, and `Stats` execute under `sync.RWMutex` read locks (`RLock`), allowing parallel multi-core query execution with zero writer blocking during steady-state reads.
- **Positional Binary Search**: Phrase queries (`"exact phrase"`) verify consecutive token positions via `slices.BinarySearch` over sorted per-field position lists.
- **Early-Exit Levenshtein**: `BoundedLevenshtein` aborts immediately when length delta or row minimum exceeds `maxDist` (`<= 2`).
- **Batch WAL Writes**: `BatchIndex` serializes and `fsync`s an entire batch of documents in a single contiguous WAL write.
