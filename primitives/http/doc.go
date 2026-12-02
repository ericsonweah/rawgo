// Package rawhttp implements rawgo-http: RawGo's standalone, zero-dependency,
// production-grade HTTP server, routing, typed HTTP contracts, AOT-compiled
// OpenAPI 3.1.0 + JSON Schema 2020-12 synthesis, semantic breaking-change API
// diffing, strict-CSP interactive API explorer, Vanilla ESM / MCP 2025-03-26
// projections, IETF Idempotency-Key deduplication (with crash-safe CRC32 WAL),
// Standard Webhooks (v1 HMAC-SHA256 & v1a Ed25519 + SSRF-safe dispatcher/DLQ),
// TUS 1.0.0 streaming resumable uploads, middleware, security, CORS, and
// observability primitive.
//
// Architectural Principles:
//   - 100% Zero Third-Party Dependencies: Built exclusively on the Go standard library.
//   - Native Go Contracts: Uses standard http.Handler, http.HandlerFunc, *http.Request,
//     http.ResponseWriter, context.Context, io.Reader, io.Writer, and fs.FS at every
//     boundary. Standard net/http handlers and middlewares compose bidirectionally
//     with zero adapter boilerplate.
//   - Registration-Time Contract Compilation: RegisterTyped and MountTypedHandler
//     compile parameter extractors, RFC 9457 validation rules, and cycle-safe OpenAPI 3.1
//     schemas once at startup with lock-free atomic snapshot serving on hot paths.
//   - Explicit Resource Ownership: Importing github.com/ericsonweah/rawgo/primitives/http starts zero
//     goroutines, opens zero network sockets, and creates zero global state. Every
//     Server, Router, ContractRegistry, RateLimiter, and StaticServer owns its state
//     and cleans up deterministically.
package rawhttp
