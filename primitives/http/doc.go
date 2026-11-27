// Package rawhttp implements rawgo-http: RawGo's standalone, zero-dependency,
// production-grade HTTP server, routing, request/response, middleware, security,
// CORS, file/upload/streaming, and observability primitive.
//
// Architectural Principles:
//   - 100% Zero Third-Party Dependencies: Built exclusively on the Go standard library.
//   - Native Go Contracts: Uses standard http.Handler, http.HandlerFunc, *http.Request,
//     http.ResponseWriter, context.Context, io.Reader, io.Writer, and fs.FS at every
//     boundary. Standard net/http handlers and middlewares compose bidirectionally
//     with zero adapter boilerplate.
//   - Explicit Resource Ownership: Importing github.com/ericsonweah/rawgo/primitives/http starts zero
//     goroutines, opens zero network sockets, and creates zero global state. Every
//     Server, Router, RateLimiter, and StaticServer owns its state and cleans up
//     deterministically.
package rawhttp
