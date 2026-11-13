// Package unified (rawgo-unified, module github.com/ericsonweah/rawgo/primitives/unified) provides
// RawGo's standalone, 100% zero-third-party-dependency multiprotocol server and client
// system. It enables a single Go application to serve HTTP (HTTP/1.1, HTTP/2 over TLS,
// HTTP/2 cleartext h2c, Server-Sent Events), WebSocket (RFC 6455 & RFC 7692), custom
// TCP protocols (RawGo Envelope v1, line-framed, length-prefixed, fixed-length, raw
// byte streams, and TLS ALPN services), and UDP (RawGo Envelope v1 with CRC32C,
// multi-datagram fragmentation/reassembly, stateless source-address cookie challenges,
// anti-amplification enforcement, AES-256-GCM/HMAC-SHA256 packet protection, and raw
// datagrams) concurrently on the exact same configured local IP address and numeric port.
//
// # Endpoint & Socket Model
//
// In its standard single-address configuration, a unified Server binds:
//   - One TCP listening endpoint (net.Listener) shared by HTTP, WebSocket (entering
//     via its RFC 6455 HTTP/1.1 upgrade handshake), and all configured TCP services.
//   - One UDP packet endpoint (net.PacketConn) bound independently to the exact same
//     resolved IP address and numeric port.
//
// Accepted TCP connections create additional per-connection sockets managed by the OS
// kernel and tracked by the server's admission, classification, and graceful-shutdown
// registries.
//
// # Deterministic Protocol Selection & Byte Preservation
//
// Incoming TCP connections are classified under strict time, byte, and concurrency
// bounds before handoff. Every byte read during TLS inspection, ALPN negotiation,
// or byte-signature classification is preserved via PrebufferedConn so downstream
// HTTP parsers, WebSocket upgraders, and custom TCP framers observe the complete,
// unmodified stream with zero unsafe cross-protocol fallback.
//
// # Security Boundaries (TCP TLS vs UDP)
//
// TCP TLS (crypto/tls) secures HTTPS, WSS, and TLS-enabled custom TCP services on the
// TCP listener. TCP TLS does NOT secure UDP traffic on the companion UDP socket. UDP
// security is configured explicitly via stateless HMAC-SHA256 source-address verification
// cookies (CookieProtector), reflection/amplification caps (MaxAmplificationFactor),
// and AES-256-GCM or HMAC-SHA256 packet protection (PacketProtector).
package unified
