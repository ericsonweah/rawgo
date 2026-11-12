# RawGo `primitives/quic` (`v0.2.0`)

Zero-dependency IETF RFC 9000/9001 TLS 1.3 QUIC UDP transport, RFC 9114 HTTP/3 server & client `http.RoundTripper`, RFC 9204 QPACK header compression, RFC 9297 WebTransport bidirectional streams & datagrams, RFC 9002 RTT/congestion control, and replay-protected 0-RTT session tickets — built purely on the Go standard library (`crypto/tls.QUICConn`, `crypto/hkdf`, `crypto/aes`, `crypto/cipher`, `net.PacketConn`).

## Capabilities

- **RFC 9001 TLS 1.3 Packet & Header Protection (`rfc9001_crypto.go`)**:
  - `DeriveInitialSecrets` with the RFC 9001 v1 Initial salt (`38762cf7f55934b34d179ae6a4c80cadccbb7f0a`) and `HKDFExpandLabel` (`quic key`, `quic iv`, `quic hp`, `quic ku`).
  - `TLS_AES_128_GCM_SHA256`, `TLS_AES_256_GCM_SHA384`, and pure-Go RFC 8439 `TLS_CHACHA20_POLY1305_SHA256` AEAD + 5-byte sample header protection (`SealLongHeaderPacket`, `SealShortHeaderPacket`, `OpenWirePacket`).
  - RFC 9000 Section 18.2 & RFC 9221 transport parameter negotiation (`MarshalTransportParameters`, `ParseTransportParameters`).
- **Live UDP TLS 1.3 QUIC Transport (`tls_transport.go`)**:
  - `ListenAddr` / `ListenPacket` / `DialAddr` driving `crypto/tls.QUICServer` and `crypto/tls.QUICClient` over UDP with 1200-byte Initial anti-amplification padding, per-space ACK tracking, PTO retransmission, flow-controlled bidirectional/unidirectional `Stream`s, and RFC 9221 `SendDatagram`/`ReceiveDatagram`.
- **RFC 9114 HTTP/3 & RFC 9204 QPACK (`http3_and_webtransport.go`)**:
  - `HTTP3Server` serving standard Go `http.Handler` applications over HTTP/3 (`h3` ALPN, control stream `SETTINGS`, QPACK static+literal codec, `HEADERS` + streaming `DATA` frames) and `AltSvcMiddleware` advertising `Alt-Svc: h3=":port"; ma=86400`.
  - `HTTP3Transport` implementing standard `http.RoundTripper` with pooled multiplexed QUIC connections.
- **RFC 9297 WebTransport over HTTP/3 (`http3_and_webtransport.go`)**:
  - `UpgradeWebTransport` and `DialWebTransport` supporting Extended `CONNECT` (`:protocol = webtransport`), session-scoped bidirectional streams, and session-framed unreliable UDP datagrams.
- **RFC 9000/9002 Framing, Congestion & 0-RTT (`quic.go`, `pacing_math.go`)**:
  - Preserves 100% of `v0.1.0` `EncodeVarInt`/`DecodeVarInt`, `StreamBuffer`, `CongestionController`, `TicketManager`, `Multiplexer`, and `ComputeQUICPacingAndDelayBound`.

## Isolation Verification

```sh
cd primitives/quic
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -race -count=1 ./...
GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go test -run=^$ -fuzz=FuzzWirePacketAndQPACK -fuzztime=3s .
```
