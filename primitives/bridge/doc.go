// Package bridge provides RawGo's self-contained, zero-dependency cross-language
// network bridge and wire translation primitive.
//
// It cleanly separates three responsibilities without importing any sibling RawGo
// primitive or runtime:
//  1. Security & Destination Policy: SSRF/open-proxy prevention, Unix socket path
//     canonicalization, upstream TLS/mTLS peer verification, forwarded header
//     sanitization, and secret redaction.
//  2. Protocol-Native Transparent Relays: Bidirectional TCP byte-stream relay with
//     CloseWrite/CloseRead half-close and backpressure; datagram-boundary-preserving
//     UDP relay with bounded TTL+LRU session state and anti-amplification; and
//     full-duplex HTTP/SSE streaming + RFC 6455 WebSocket upgrade relay preserving
//     buffered post-handshake frames.
//  3. Versioned Cross-Runtime Wire Contract (rawgo.bridge/v1, magic "RBG1"):
//     Capability/version negotiation, bounded 24-byte header framing, correlated
//     unary and streaming invocations, cooperative cross-hop wire cancellation,
//     structured attributable error categories, and strict 3-stage uncertain-outcome
//     tracking that never silently replays unconfirmed work.
package bridge
