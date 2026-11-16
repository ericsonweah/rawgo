// Package proxy provides RawGo's standalone, zero-dependency HTTP/1.1, HTTPS,
// and HTTP/2 reverse-proxy primitive (github.com/ericsonweah/rawgo/primitives/proxy).
//
// # Capability Overview
//
// Package proxy delivers:
//   - Deterministic routing by host (exact, wildcard subdomain, catch-all),
//     path (exact, segment-bounded prefix), HTTP method, headers, and custom predicates,
//     with pre-activation conflict detection and explicit path/query/host/header rewriting.
//   - Backend pools with stable backend identities, configurable weights, admission
//     concurrency caps, isolated HTTP transports, and atomic selection/admission under
//     concurrent traffic and live updates.
//   - Load-balancing strategies: deterministic round-robin, Nginx-style smooth weighted
//     round-robin (SWRR), least-in-flight (measuring active requests, long-lived streams,
//     and upgraded tunnels), consistent key hashing / cookie affinity, Google Maglev O(1)
//     consistent hashing (BalanceMaglev), and focused custom selector callbacks.
//   - Active health probing (bounded concurrency, bounded body reads, anti-flapping
//     thresholds, jitter, redirect blocking, and stale-probe generation fencing), passive
//     transport failure observation, Envoy-style statistical passive outlier detection
//     with panic-threshold protection (OutlierDetector), and bounded non-blocking shadow
//     traffic mirroring (ShadowMirror).
//   - Atomic runtime configuration updates and connection draining that stops new
//     admissions (including retries and requests on existing keep-alive sockets) while
//     tracking admitted response bodies, Server-Sent Events (SSE) streams, and hijacked
//     HTTP/1.1 WebSocket upgrades through completion or drain deadline expiration.
//   - Security and trust boundaries by default: SSRF and DNS-rebinding destination
//     enforcement, strict upstream TLS verification (with custom root CAs, ServerName,
//     and mTLS client certificates), RFC 7230 hop-by-hop and Connection-nominated
//     header stripping, trusted-proxy verification for X-Forwarded-* / Forwarded
//     headers, and automatic credential/token redaction in diagnostics and logs.
//   - Dependency-free operational visibility via structured callback hooks, atomic
//     metrics, and point-in-time snapshots distinguishing process liveness, proxy
//     readiness, and individual backend health.
//
// # Standalone Independence & First-Party Code Provenance
//
// Package proxy is a completely self-contained Go module with zero third-party or
// sibling RawGo module dependencies.
//
// First-party incorporation record (per AGENTS.md):
//   - The reserved IP prefix table and DNS-rebinding-safe dialer pattern in security.go
//     are adapted from RawGo-owned implementation patterns in primitives/security
//     (outbound_and_upload.go) and primitives/discovery (security.go), maintained
//     independently within github.com/ericsonweah/rawgo/primitives/proxy with proxy-specific pool/backend
//     target pinning and port policy checks. Security fixes to CIDR/IP unmapping or dial-time
//     rebinding checks should be evaluated across primitives/security, primitives/discovery,
//     and primitives/proxy.
//
// # Explicit Resource Ownership
//
// Importing github.com/ericsonweah/rawgo/primitives/proxy or constructing a *Proxy with New() starts
// zero background goroutines, opens zero sockets, and never mutates http.DefaultTransport
// or global state. Background active health-check workers start only when Proxy.Start(ctx)
// is called, and stop cleanly when Proxy.Shutdown(ctx) or Proxy.Close() is called.
// Caller-supplied custom http.RoundTripper instances are never closed by the proxy when
// backends are retired or when the proxy shuts down.
//
// # Protocol Scope & Limitations
//
//   - Supported: Inbound and outbound HTTP/1.1 and HTTPS, inbound HTTP/2 (when served
//     by an HTTP/2-enabled net/http.Server), outbound HTTP/2 over TLS (configurable per
//     pool via EnableHTTP2), chunked streaming uploads and downloads, Server-Sent Events
//     (text/event-stream), trailers, 1xx informational responses, and HTTP/1.1 WebSocket
//     upgrades (101 Switching Protocols byte tunneling without frame parsing).
//   - Not claimed: Outbound cleartext HTTP/2 (h2c), gRPC-specific frame translation,
//     HTTP/3 (QUIC), RFC 8441 extended CONNECT over HTTP/2, raw TCP/UDP L4 proxying,
//     TLS passthrough without termination, or open forward-proxy CONNECT tunneling.
package proxy

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/proxy module.
const Version = "0.2.0"
