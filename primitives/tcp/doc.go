// Package rawtcp provides a production-grade, zero-third-party-dependency TCP server
// and client system for Go applications and the RawGo ecosystem.
//
// Architectural Properties:
//   - 100% Go standard library implementation (no third-party or golang.org/x dependencies).
//   - Completely standalone Go module (github.com/ericsonweah/rawgo/primitives/tcp) with zero imports
//     from sibling RawGo primitives or MVC packages.
//   - Supports both raw byte-stream protocols (via RawHandler and exclusive client
//     connection checkout) and framed, routed, multiplexed messaging (via EnvelopeFramer,
//     LengthPrefixedFramer, LineFramer, custom Framers, and pluggable Codecs).
//   - Enforces strict pre-allocation frame bounds, whole-frame completion deadlines
//     against slow-peer attacks, partial-write corruption tainting, connection pooling
//     with health verification, multiplexed request cancellation without shared socket
//     deadline corruption, and explicit separation of transport reconnection from
//     application operation replay.
//
// Origin & Lineage Note:
//   - Initial server-side framing and tokenized command routing patterns were informed by
//     primitives/router/tcp.go and independently evolved in rawtcp to fix partial-write
//     tainting, unterminated-EOF truncation detection, route conflict detection,
//     graceful in-flight draining prior to socket closure, full-duplex binary Envelope v1
//     protocol support, and a complete client/pooling/multiplexing subsystem.
package rawtcp
