// Package rpc provides RawGo's standalone, zero-third-party-dependency Remote
// Procedure Call (RPC) primitive (rawgo-rpc, github.com/ericsonweah/rawgo/primitives/rpc).
//
// It delivers strongly-typed and raw service/method registration, versioned
// contracts, multiplexed binary frame transport (RawGo-RPC Wire Protocol v1),
// first-class standard net/http Handler and HTTP client transport, in-process
// invocation, context deadline budget propagation, wire-level cooperative
// cancellation, explicit execution outcome classification (not-dispatched vs.
// acknowledged vs. uncertain), replay-safe retry policies, payload-verified
// idempotency deduplication, client/server unary interceptor chains, TLS/mTLS
// peer identity verification, authentication/authorization hooks, panic
// containment, bounded concurrency/memory admission control, and cardinality-bounded
// observability.
//
// Architectural Guarantees:
//   - 100% Go standard library implementation; zero external, golang.org/x, CGo,
//     or sibling RawGo primitive dependencies.
//   - Importing this package starts zero goroutines, opens zero sockets, and
//     registers zero global services. All resources are explicitly constructed,
//     started, and shut down.
package rpc
