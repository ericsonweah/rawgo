# Performance — `primitives/feature`

- **Single SHA-256 Digest Bucketing**: `ComputeBucket` executes in ~200 ns with zero heap allocations for fixed keys.
- **In-Memory RWMutex Evaluation**: Flag evaluations read directly from the in-memory map without disk I/O on the read path.
