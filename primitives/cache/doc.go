// Package cache provides rawgo-cache: a zero-dependency, 64-shard, cache-line-padded
// L1/L2 caching engine with configurable eviction policies (Clock-TinyLFU with scan-resistant
// admission, W-TinyLFU, LRU, LFU, FIFO, Random), O(1) sharded inverted tag indexing,
// Stale-While-Revalidate (SWR), proactive refresh-ahead, negative caching, single-lock atomic
// conditional operations (Add, Replace, CompareAndSwap, Increment, Pull), compile-time Go generics,
// crash-safe FileBackend persistence, Gzip compression, key-bound AES-256-GCM encryption,
// Write-Through / Write-Behind modes, multi-node Pub/Sub L1 coherence, and Web-Cache-Deception-safe
// HTTP ETag middleware.
package cache
