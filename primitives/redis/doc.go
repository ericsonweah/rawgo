// Package redis provides rawgo-redis: a 100% zero-third-party-dependency,
// standalone, concurrency-safe, production-grade Redis primitive for Go.
//
// It implements RESP2 and RESP3 wire protocols, bounded connection pooling,
// TLS and Redis 6+ ACL authentication with dynamic credential rotation,
// typed data-structure commands, pipelines, optimistic WATCH/MULTI/EXEC
// transactions, SHA-1 cached Lua scripting, Redis 7+ Functions, wire Pub/Sub
// (standard, pattern, and sharded), Redis Streams and consumer groups,
// distributed coordination (locks and atomic rate limiters), Redis Sentinel
// automatic failover, Redis Cluster 16384-slot routing with MOVED/ASK
// redirection, structured observability, and an in-process RESP2/RESP3 test
// server (MiniServer) for deterministic offline verification.
package redis
