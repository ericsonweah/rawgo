# `rawgo.bridge/v1` Wire Specification (`v1.1`)

`rawgo.bridge/v1` is a language-neutral, length-prefixed binary framing protocol over stream sockets (`tcp`, `tls`, or `unix`) designed for deterministic zero-dependency implementation in Go, PHP, Python, Rust, Node.js, or C.

## 1. Fixed 24-Byte Big-Endian Frame Header

Every frame starts with a 24-byte big-endian header (`!4sBBBBQII` in Python `struct`, `a4magic/Cmajor/Cminor/Ctype/Cflags/Jcorr/Nmeta/Npayload` in PHP `unpack`):

| Byte Offset | Field | Type | Description |
| :--- | :--- | :--- | :--- |
| `0..3` | `Magic` | `[4]byte` | Exact ASCII `"RBG1"` (`0x52 0x42 0x47 0x31`) |
| `4` | `VersionMajor` | `uint8` | `1` (mismatched major versions rejected deterministically) |
| `5` | `VersionMinor` | `uint8` | `1` (backwards-compatible with `1.0` peers) |
| `6` | `FrameType` | `uint8` | Control or data frame type (`0x01..0x0B`) |
| `7` | `Flags` | `uint8` | `0x01=EndStream`, `0x02=Idempotent`, `0x04=Streaming` |
| `8..15` | `CorrelationID` | `uint64` | Multiplexed request/stream identifier (`0` for connection control) |
| `16..19` | `MetaLen` | `uint32` | Byte length of UTF-8 JSON metadata (bounded prior to allocation) |
| `20..23` | `PayloadLen` | `uint32` | Byte length of raw payload (bounded prior to allocation) |
| `24..24+MetaLen` | `Meta` | `[]byte` | UTF-8 JSON control metadata |
| `24+MetaLen..end` | `Payload` | `[]byte` | Application payload bytes |

## 2. Frame Types & Bidirectional Callbacks (`v1.1`)

- `0x01` `HELLO`: Client/host announces `contract: "rawgo.bridge/v1"`, runtime, capabilities (`unary`, `streaming`, `cancel`, `goaway`, and `bidirectional` when `HostHandler` is enabled), and frame bounds.
- `0x02` `HELLO_ACK`: Worker confirms `accepted: true`, negotiated capabilities, and bounds, or returns `accepted: false` with `reject_code` and `reject_reason`.
- `0x03` `CALL`: Correlated unary or server-streaming invocation (`operation`, `deadline_ms`, `trace_id`, `content_type`, `headers`). May flow **Host -> Worker** OR **Worker -> Host** when `bidirectional` is negotiated!
- `0x04` `RESPONSE`: Unary completion (`status`, `content_type`, `headers`, `payload`) correlated to `CorrelationID` in the matching direction.
- `0x05` `STREAM_CHUNK`: Ordered streaming chunk (`seq`, `content_type`, `payload`).
- `0x06` `STREAM_END`: Clean stream termination (`status`, final summary payload).
- `0x07` `CANCEL`: Cooperative cross-hop cancellation for `CorrelationID` in either direction.
- `0x08` / `0x09` `PING` / `PONG`: Liveness probe.
- `0x0A` `ERROR`: Attributable failure (`category`, `code`, `message`, `retryable`).
- `0x0B` `GOAWAY`: Graceful drain notice (`last_correlation_id`, `reason`).

## 3. Delivery Stages & Non-Replay Rule

1. **`BEFORE_WRITE`**: Failure occurred before any `CALL` (or FastCGI `FCGI_BEGIN_REQUEST`) bytes were written to the worker socket (`Uncertain=false`).
2. **`DISPATCHED_UNCERTAIN`**: Failure or timeout occurred after >=1 request byte entered the worker socket and before `RESPONSE`/`STREAM_END`/`ERROR`/`FCGI_END_REQUEST` arrived (`Uncertain=true`). **`Client`, `ClientPool`, and `FastCGIRelay` never silently replay work in this stage.**
3. **`CONFIRMED`**: Worker returned a complete `RESPONSE`, `STREAM_END`, `FCGI_END_REQUEST`, or structured `ERROR` frame (`Uncertain=false`).
