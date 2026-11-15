# RawGo `primitives/quic` (`v0.3.0`)

Zero-dependency IETF RFC 9000/9001 TLS 1.3 QUIC UDP transport, RFC 9000 §9 Connection Migration & Path Validation, RFC 9001 `0-RTT` Early Data & Lock-Sharded Anti-Replay Strike Register, RFC 9221 Unreliable `DATAGRAM` frames (`0x30`/`0x31`), RFC 9114 HTTP/3 server & client `http.RoundTripper`, RFC 9204 QPACK header compression, RFC 9297 WebTransport bidirectional streams & Quarter-Stream-ID datagrams, and RFC 9002 RTT/congestion control — built purely on the Go `1.27` standard library (`crypto/tls.QUICConn`, `crypto/hkdf`, `crypto/aes`, `crypto/cipher`, `net.PacketConn`).

## `v0.3.0` Highlights

- **RFC 9000 §9 Connection Migration, Path Validation & `3x` Anti-Amplification (`migration_0rtt_datagram.go`)**:
  - Cryptographically random 8-byte `PATH_CHALLENGE` (`0x1a`) & `PATH_RESPONSE` (`0x1b`) wire framing (`GeneratePathChallengeToken`, `EncodeWireFrame`, `DecodeWireFrames`).
  - `PathValidationManager` enforcing the RFC 9000 §8.1 `3x` bytes-received send limit (`ErrAntiAmplificationLimit`) on unvalidated peer addresses until constant-time `PATH_RESPONSE` verification completes.
  - Seamless live UDP socket rebind (`(*Conn).MigrateClientAddress` / `(*WebTransportSession).MigrateClientAddress`) switching client UDP ports mid-session without dropping active QUIC or WebTransport streams.
- **RFC 9001 `0-RTT` Early Data & Lock-Sharded Strike Register (`ZeroRTTTicketStore`, `AntiReplayStrikeRegister`)**:
  - `HKDF-SHA256` + `AES-256-GCM` session resumption ticket sealing/opening with bounded TTL, `max_early_data_size` enforcement (`ErrEarlyDataLimitExceeded`), and RFC 8470 safe/idempotent HTTP method gating (`ErrUnsafeZeroRTTMethod`).
  - 64-way lock-sharded Bloom + exact SHA-256 `AntiReplayStrikeRegister` rejecting replayed `0-RTT` tokens/nonces with `ErrZeroRTTReplayRejected`.
- **RFC 9221 Unreliable QUIC `DATAGRAM` (`0x30`/`0x31`) & RFC 9297 WebTransport Datagrams**:
  - `MarshalTransportParametersWithConfig` & `ParseTransportParameters` negotiating `max_datagram_frame_size` (`0x20`) over live `crypto/tls.QUICConn` handshakes (`PeerMaxDatagramFrameSize`), with MTU-aware `SendDatagram` (`0x31`) and `SendDatagramNoLength` (`0x30`).
  - Multi-session RFC 9297 Quarter-Stream-ID WebTransport datagram multiplexing (`DialWebTransportOnConn`, `SendWebTransportDatagram`, `RecvWebTransportDatagram`) without head-of-line stream blocking.

## Core `v0.1`–`v0.2` Capabilities

- **RFC 9001 TLS 1.3 Packet & Header Protection (`rfc9001_crypto.go`)**:
  - `DeriveInitialKeyPair` with the RFC 9001 v1 Initial salt (`38762cf7f55934b34d179ae6a4c80cadccbb7f0a`) and `HKDFExpandLabel`.
  - `TLS_AES_128_GCM_SHA256`, `TLS_AES_256_GCM_SHA384`, and pure-Go RFC 8439 `TLS_CHACHA20_POLY1305_SHA256` AEAD + 5-byte sample header protection.
- **Live UDP TLS 1.3 QUIC & HTTP/3 (`tls_transport.go`, `http3_and_webtransport.go`)**:
  - `ListenAddr`, `ListenPacket`, `DialAddr`, `HTTP3Server`, `HTTP3Transport`, `AltSvcMiddleware`, `UpgradeWebTransport`, and `DialWebTransport`.
- **RFC 9002 Congestion & Pacing (`quic.go`, `netcalc_pacing.go`)**:
  - `EncodeVarInt`/`DecodeVarInt`, `StreamBuffer`, `CongestionController`, `SessionTicketStore`, `Multiplexer`, and `ComputeQUICPacingAndDelayBound`.

## Isolation Verification

```sh
cd primitives/quic
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
```
