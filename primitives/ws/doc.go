// Package rawws provides a production-grade, zero-third-party-dependency RFC 6455 and
// RFC 7692 WebSocket server, Go client, vanilla JavaScript browser client, application
// router, bidirectional request-response engine, and multi-tenant room/presence hub
// for Go applications and the RawGo ecosystem.
//
// Architectural Properties:
//   - 100% Go standard library implementation (no third-party or golang.org/x dependencies).
//   - Completely standalone Go module (github.com/ericsonweah/rawgo/primitives/ws) with zero imports from
//     sibling RawGo primitives or MVC packages.
//   - Strictly enforces RFC 6455 opening handshakes, Origin policies, frame masking
//     directions, minimal payload length encodings, interleaved control frames during
//     fragmentation, whole-message UTF-8 validation (Close Code 1007), wire close-code
//     validation (Close Code 1002), and bounded RFC 7692 permessage-deflate compression.
//
// Origin & Lineage Note:
//   - Initial server-side handshake and topic routing concepts were informed by
//     primitives/router/ws.go and primitives/realtime/websocket.go, and independently
//     evolved in rawws to add full RFC 6455 compliance (UTF-8 validation, close-code
//     validation, minimal length checks, server-to-client unmasked enforcement), RFC 7692
//     permessage-deflate compression, wss:// client dialing, bidirectional RPC with
//     remote cancellation, bounded per-subscriber byte queues with explicit slow-consumer
//     policies, and a zero-dependency vanilla JS browser client.
package rawws
