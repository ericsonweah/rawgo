# `rawgo-udp` (`github.com/ericsonweah/rawgo/primitives/udp`)

`rawgo-udp` (`v0.1.0`) is RawGo's standalone, 100% zero-third-party-dependency UDP server and client primitive. It provides both raw byte-level UDP datagram handling and a structured, CRC32C-verified binary wire protocol (`Envelope` v1) with deterministic routing, composable middleware, correlated request-response exchanges, bounded multi-datagram fragmentation/reassembly, stateless source-address cookie verification, anti-amplification enforcement, and AES-256-GCM / HMAC-SHA256 packet protection.

---

## 1. Architectural Guarantees

- **Zero Third-Party Dependencies**: Built exclusively on the Go standard library (`net`, `crypto/aes`, `crypto/cipher`, `crypto/hmac`, `crypto/sha256`, `compress/flate`, `hash/crc32`, `context`, `sync`, `log/slog`).
- **Complete Standalone Isolation**: `primitives/udp/go.mod` contains zero `require` and zero `replace` directives. It never imports sibling RawGo primitives or MVC packages.
- **Explicit Resource Ownership**: Constructing a [`Server`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/udp/server.go) never opens sockets or spawns goroutines. Caller-provided `net.PacketConn` instances passed to `ServePacketConn(ctx, pc, false)` are never closed by `Server.Shutdown(ctx)`.

---

## 2. Quick Start

### Routed UDP Server & Correlated Request–Response Client

```go
package main

import (
	"context"
	"fmt"
	"time"

	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

func main() {
	srv, _ := rawudp.NewServer(rawudp.DefaultServerConfig())

	srv.Router().Route("METRIC :region :name", func(c *rawudp.Context) error {
		return c.ReplyJSON(rawudp.StatusOK, map[string]string{
			"region": c.Param("region"),
			"name":   c.Param("name"),
			"value":  string(c.Payload),
		})
	})

	pc, _ := srv.Listen()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go srv.ServePacketConn(ctx, pc, true)
	defer srv.Shutdown(context.Background())

	cli, _ := rawudp.NewClient(rawudp.DefaultClientConfig(srv.Addr().String()))
	defer cli.Close()

	res, _ := cli.Call(ctx, rawudp.Request{
		Route:      "METRIC us-east cpu_load",
		Payload:    []byte("0.72"),
		Idempotent: true,
	})
	fmt.Println(string(res.Payload))
}
```

### Raw Byte-Level UDP Server & Client (No Envelope Required)

```go
srvCfg := rawudp.DefaultServerConfig()
srvCfg.RawHandler = func(c *rawudp.Context) error {
	return c.Reply(append([]byte("ACK:"), c.RawPacket...))
}
srv, _ := rawudp.NewServer(srvCfg)
```

---

## 3. Wire Protocol (`Envelope` v1) & MTU Sizing Policy

When using structured operations (`Client.Send`, `Client.SendWithAck`, `Client.Call`, `Client.CallFragmented`, `Client.CallMulti`), `rawgo-udp` encodes a 28-byte big-endian header:

| Byte Offset | Field | Type | Description |
| :--- | :--- | :--- | :--- |
| `0..1` | `Magic` | `[2]byte` | `'R', 'U'` (`0x52, 0x55`) |
| `2` | `Version` | `uint8` | `1` (`EnvelopeVersion1`) |
| `3` | `MsgType` | `uint8` | `1=DATAGRAM`, `2=REQUEST`, `3=RESPONSE`, `4=ERROR`, `5=ACK`, `6=PING`, `7=PONG`, `8=FRAGMENT`, `9=CANCEL` |
| `4..5` | `Flags` | `uint16` | `FlagCompressed`, `FlagAckRequired`, `FlagAuthenticated`, `FlagEncrypted`, `FlagCookieVerified`, `FlagIdempotent` |
| `6..7` | `StatusCode` | `uint16` | `200`, `400`, `401`, `402` (Cookie Required), `404`, `429`, `500`, `503` |
| `8..15` | `RequestID` | `uint64` | Cryptographically seeded correlation ID |
| `16..19` | `CRC32C` | `uint32` | Castagnoli CRC32C over header (with bytes 16..19 zeroed) + route + metadata + payload |
| `20` | `RouteLen` | `uint8` | Route string byte length (`0..255`) |
| `21` | `MetaCount` | `uint8` | Number of metadata key/value pairs (`0..64`) |
| `22..23` | `Reserved` | `uint16` | `0` |
| `24..27` | `BodyLen` | `uint32` | Payload byte length |

### Payload Sizing & Fragmentation Guidance
- **`MaxSafeInternetUDPSize` (`1200` bytes)**: Recommended ceiling across public internet paths to prevent IPv4/IPv6 path MTU blackholes.
- **`MaxIPv6SafeUDPSize` (`1452` bytes)** / **`MaxIPv4SafeUDPSize` (`1472` bytes)**: Safe unfragmented UDP payload on standard 1500-byte Ethernet LANs.
- **Application Fragmentation (`Client.CallFragmented` + `FragmentAssemblerMiddleware`)**: Messages larger than path MTU can be split into `MsgFragment` envelopes and reassembled with strict bounds on `MaxActiveAssemblies`, `MaxAssembliesPerPeer`, `MaxMessageBytes`, `MaxFragmentsPerMsg`, overlap detection (`ErrFragmentOverlap`), and `AssemblyTTL`.

---

## 4. Threat Model & Security Controls

1. **Spoofed Source IPs & Return-Path Verification (`CookieProtector` / `CookieChallengeMiddleware`)**:
   - UDP source addresses are trivially spoofable. `CookieChallengeMiddleware` issues a stateless HMAC-SHA256 token bound to `(clientIP, timeBucket)` (`ErrCodeCookieRequired`) before allocating peer state or running expensive handlers.
   - `Client` with `AutoSolveCookieChallenge: true` automatically echoes the cookie in `Metadata["_cookie"]`.
2. **Reflection & Amplification Abuse (`MaxAmplificationFactor`)**:
   - By default, `ServerConfig.MaxAmplificationFactor = 3` blocks any response to an unverified peer that exceeds `3x` the incoming datagram size (`ErrAmplificationLimit`, `AmplificationBlocked` counter).
   - Once a peer passes `CookieChallengeMiddleware` or `AuthMiddleware`, `Context.PeerVerified()` is `true` and full responses are permitted.
3. **Spoofed Off-Path Responses (`VerifyResponsePeer`)**:
   - `Client` validates that every incoming response's source IP and port match the target server (`SpoofedResponsesRejected`), preventing off-path attackers who guess or observe a `RequestID` from injecting forged responses.
4. **Cryptographic Packet Protection & Anti-Replay (`PacketProtector` / `AuthMiddleware`)**:
   - Supports `SecurityModeAESGCM` (`AES-256-GCM` authenticated encryption with header AAD binding) and `SecurityModeHMAC` (`HMAC-SHA256`), key rotation (`AddKey`), clock-skew checks, and a bounded `ReplayProtector` that records nonces only *after* cryptographic verification succeeds.
5. **Truncation & Decompression Bomb Defense**:
   - Inspects `syscall.MSG_TRUNC` via `ReadMsgUDP` plus a `+1` sentinel byte so truncated datagrams are dropped (`TruncatedDropped`) and never silently parsed as complete messages.
   - Compressed envelopes use `io.LimitReader(flateReader, maxPayloadBytes+1)` to defeat zip bombs (`ErrDecompressionBomb`).
