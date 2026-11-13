# `rawgo-tcp` (`github.com/ericsonweah/rawgo/primitives/tcp`)

`rawgo-tcp` (`package rawtcp`, `v0.3.0`) is a production-grade, 100% zero-third-party-dependency TCP server and client system for Go applications and the RawGo ecosystem.

It supports both **native raw byte-stream protocols** (`ServerConfig.RawHandler` and `Client.AcquireExclusive`) and **framed, routed, multiplexed messaging** (`EnvelopeFramer` v1 binary protocol, `LengthPrefixedFramer` 1/2/4-byte, `LineFramer`, `FixedLengthFramer`, pluggable `Classifier` and `Codec`, `StreamAssembler` / `StreamAssemblerMiddleware`, wire-level cooperative `MsgCancel` cancellation, protocol-level `MsgAck` receipt acknowledgements, connection pooling, and server-initiated push).

---

## 1. Architectural Identity & Zero-Dependency Guarantee

- **Module Path:** `github.com/ericsonweah/rawgo/primitives/tcp` (local candidate; public module path pending repository owner's domain/namespace decision).
- **Package Name:** `rawtcp`
- **Dependencies:** 100% Go standard library (`net`, `crypto/tls`, `crypto/x509`, `bufio`, `bytes`, `compress/gzip`, `encoding/binary`, `encoding/json`, `sync`, `sync/atomic`, `time`, `context`). Zero third-party, `golang.org/x`, or sibling RawGo primitive dependencies.
- **Lineage & Origin Tracking:** Server-side delimiter/length framing and tokenized pattern matching concepts were informed by [`primitives/router/tcp.go`](../router/tcp.go) and independently evolved in `rawtcp` to add full-duplex client connection pooling, multiplexed request-response correlation (`Envelope` v1), partial-write tainting, unterminated-EOF truncation detection, slowloris whole-frame completion deadlines, route conflict detection, graceful in-flight draining, and explicit separation of transport reconnection from application operation replay.

---

## 2. Wire Protocol Specification (`Envelope` v1)

When using `EnvelopeFramer` (the default `Framer`), messages are encoded with a fixed **28-byte big-endian header** followed by variable-length route, metadata, and payload sections:

| Byte Offset | Field | Type | Description |
|---|---|---|---|
| `0..1` | `Magic` | `[2]byte` | `0x52, 0x54` (`"RT"`) |
| `2` | `Version` | `uint8` | `0x01` (`EnvelopeVersion1`). Unknown versions rejected with `ErrUnsupportedVersion` before body allocation. |
| `3` | `Flags` | `uint8` | Bitmask: `FlagCompressed (1<<0)`, `FlagIdempotent (1<<1)`, `FlagAckRequired (1<<2)`, `FlagError (1<<3)`, `FlagEndStream (1<<4)`. Unknown flags (`>= 1<<5`) rejected with `ErrUnsupportedFlags`. |
| `4` | `MsgType` | `uint8` | `MsgRequest (1)`, `MsgResponse (2)`, `MsgOneWay (3)`, `MsgServerPush (4)`, `MsgPing (5)`, `MsgPong (6)`, `MsgStreamChunk (7)`, `MsgStreamEnd (8)`, `MsgAuth (9)`, `MsgAuthAck (10)`, `MsgGoAway (11)`, `MsgCancel (12)`, `MsgAck (13)`. |
| `5` | `Reserved` | `uint8` | Must be `0x00`. Non-zero values rejected with `ErrUnsupportedFlags`. |
| `6..7` | `Status` | `uint16` | `0` / `200` for success, or mapped error status (`400`, `401`, `403`, `404`, `408`, `409`, `413`, `429`, `500`, `501`, `503`). |
| `8..15` | `CorrelationID` | `uint64` | Per-connection request-response correlation identifier (`0` for uncorrelated pushes/one-way messages). |
| `16..19` | `StreamID` | `uint32` | Stream identifier for multi-chunk streaming (`WriteStreamChunks` / `SendStream`). |
| `20..21` | `RouteLen` | `uint16` | UTF-8 route string byte length (`0..65535`). |
| `22..23` | `MetaLen` | `uint16` | Total byte length of encoded `[kLen uint16][key][vLen uint16][val]` metadata entries (`MaxMetaEntries = 64`). |
| `24..27` | `PayloadLen` | `uint32` | Payload byte length. `28 + RouteLen + MetaLen + PayloadLen` is validated against `MaxFrameBytes` **before allocation**. |

### Alternative Framers, Classifiers & Stream Reassembly
- `NewLengthPrefixedFramer(prefixBytes)`: 1-byte (`uint8`), 2-byte (`uint16`), or 4-byte (`uint32`) big-endian length prefix.
- `NewLineFramer(delim)`: Delimiter-framed text/JSON-Lines protocol with embedded-delimiter injection rejection and strict `ErrTruncatedFrame` detection on unterminated EOF.
- `NewFixedLengthFramer(frameBytes)`: Fixed-length binary record framer with strict `ErrTruncatedFrame` and `ErrInvalidLength` checks.
- `NewStreamAssembler(maxActiveStreams, maxStreamBytes, streamTTL)` & `StreamAssemblerMiddleware`: Bounded reassembly of multi-chunk streams (`MsgStreamChunk` + `MsgStreamEnd`) with monotonic sequence verification and per-stream byte caps.
- `CommandLineClassifier`, `OpcodeClassifier` (1- or 2-byte binary opcodes), and `JSONFieldClassifier`.

---

## 3. Concurrency, Cancellation, and Reconnection vs Replay Semantics

- **Concurrent Frame Writes:** `Conn.SendFrame`, `Conn.SendEnvelope`, `Conn.SendPush`, and `Conn.SendStream` serialize writes via an internal per-connection mutex (`writeMu`) and enforce `MaxQueuedWriteBytes`, ensuring concurrent handler goroutines never interleave bytes on the wire.
- **Partial-Write & Corruption Tainting:** If any write fails mid-frame (`ErrShortWrite`) or a framing error occurs, `Conn.MarkTainted()` / `ClientConn.MarkTainted()` immediately marks the connection tainted (`IsTainted() == true`), closes the socket, increments `CorruptedConnsEvicted`, and prevents pooled reuse.
- **Isolated Multiplexed Request Cancellation & Wire `MsgCancel`:** Cancelling one caller's `context.Context` during a multiplexed `Client.Call` removes only that request's `CorrelationID` from the pending table without mutating shared socket read deadlines, and transmits a `MsgCancel` frame over the wire so the server immediately cancels that specific handler's `context.Context` (`RemoteCancelsSent` / `RemoteCancelsReceived`). Sibling in-flight requests on the same connection continue unaffected, and any late response is safely discarded (`LateResponsesDiscarded`).
- **Reconnection vs Operation Replay (`DeliveryStage`):**
  - `StageNotSent`: Failure occurred before any request bytes were written to the transport (e.g., dial error, pool queue timeout). Safe for automatic reconnection and retry under `RetryPolicy`.
  - `StageWriteInProgress` / `StageWriteCommitted`: Failure occurred during or after writing request bytes to the local socket (`ErrUncertainOutcome`). **Non-idempotent operations are NEVER replayed automatically.** Only requests explicitly marked `Idempotent: true` with `RetryPolicy.RetryIdempotentOnUncertain: true` are replayed, paired with server-side `IdempotencyMiddleware` deduplication.
  - `StageRemoteAcknowledged` (`FlagAckRequired` / `MsgAck` / `Client.SendWithAck`): Remote peer acknowledged receipt of the frame at the protocol layer before full application handler completion (`StageApplicationProcessed`).

---

## 4. Configuration Reference

### `ServerConfig` (`DefaultServerConfig()`)
| Field | Default | Purpose |
|---|---|---|
| `Addr` / `Network` | `"127.0.0.1:0"` / `"tcp"` | Bind address (`tcp`, `tcp4`, `tcp6`). |
| `ProductionMode` / `AllowInsecurePlaintext` | `false` / `true` | When `ProductionMode=true`, requires `TLS` unless `AllowInsecurePlaintext=true`. |
| `MaxConns` / `MaxConnsPerIP` | `4096` / `256` | Global and per-client-IP active connection limits. |
| `MaxPendingHandshakes` | `256` | Bounded concurrency semaphore for TLS handshakes. |
| `MaxFrameBytes` / `PreAuthMaxFrameBytes` | `1 MiB` / `0` | Maximum frame size (and optional stricter cap prior to authentication). |
| `HandshakeTimeout` | `5s` | TLS handshake deadline. |
| `IdleTimeout` | `60s` | Maximum idle time between frames (`Peek(1)`). |
| `FrameReadTimeout` | `10s` | Non-resetting whole-frame completion deadline after first byte arrives (slowloris defense). |
| `WriteTimeout` / `HandlerTimeout` | `10s` / `30s` | Per-frame write deadline and per-message handler context deadline. |
| `MaxInFlightPerConn` | `16` | Maximum concurrent handler goroutines per connection. |
| `MaxQueuedWriteBytes` | `4 MiB` | Maximum queued outbound bytes per connection (`ErrQueueFull` when exceeded). |

### `ClientConfig` (`DefaultClientConfig(addr)`)
| Field | Default | Purpose |
|---|---|---|
| `PoolMaxActive` / `PoolMaxIdle` | `8` / `4` | Bounded connection pool capacity and idle retention. |
| `PoolMaxConnLifetime` / `PoolMaxIdleTime` | `30m` / `5m` | Automatic connection rotation and idle eviction thresholds. |
| `PoolAcquireTimeout` | `5s` | Deadline waiting for an available connection slot. |
| `MaxInFlightPerConn` | `64` | Maximum concurrent multiplexed requests per `Envelope` connection. |
| `RetryPolicy` | `3 attempts, 20ms..500ms` | Jittered exponential backoff; never replays uncertain non-idempotent writes. |

---

## 5. Quick Start (Standalone)

```go
package main

import (
	"context"
	"fmt"
	"net"

	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
)

func main() {
	ctx := context.Background()
	srv, _ := rawtcp.NewServer(rawtcp.DefaultServerConfig())
	srv.Router().Route("KV GET :ns/:key", func(c *rawtcp.Context) error {
		return c.ReplyString(200, c.Param("ns")+":"+c.Param("key"))
	})

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go srv.Serve(ctx, ln)
	defer srv.Shutdown(ctx)

	client, _ := rawtcp.NewClient(rawtcp.DefaultClientConfig(ln.Addr().String()))
	defer client.Close()

	resp, _ := client.Call(ctx, rawtcp.Request{Route: "KV GET users/42"})
	fmt.Println(string(resp.Payload)) // "users:42"
}
```

---

## 6. Supported Platforms & Verification

- **Go Version:** Go 1.27+ (`go1.27.3` verified).
- **Runtime-Tested Platform:** `darwin/amd64` (macOS, real loopback IPv4/IPv6 sockets, TLS 1.2/1.3, `-race`, fuzzing, benchmarks).
- **Cross-Compiled Platforms:** `linux/amd64`, `linux/arm64`, `windows/amd64` (`GOOS=... GOARCH=... GOWORK=off go build ./...`).
