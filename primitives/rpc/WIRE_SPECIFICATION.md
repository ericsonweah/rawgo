# RawGo-RPC Wire Protocol v1 & Versioned Contract Specification

This document specifies **RawGo-RPC Wire Protocol v1** (`WireVersion = 0x01`) with sufficient precision to implement an independent, interoperable client or server in any language without reading RawGo's Go source code.

> **Honest Protocol Boundary**: RawGo-RPC Wire Protocol v1 is a purpose-built, dependency-free protocol designed for RawGo and standard Go applications. It does **not** claim wire compatibility with gRPC (HTTP/2 + Protocol Buffers), JSON-RPC 2.0, Twirp, or Go's legacy `net/rpc` (`encoding/gob`).

---

## 1. Three-Axis Versioning Policy

RawGo-RPC strictly separates three independent version axes:

| Version Axis | Format | Example | Compatibility & Rejection Rules |
| :--- | :--- | :--- | :--- |
| **1. Go Module / API Version** | Semantic Versioning (`vMajor.Minor.Patch`) | `v0.1.0` | Governs the Go package API (`github.com/ericsonweah/rawgo/primitives/rpc`). |
| **2. Wire Protocol Version** | `uint8` (`1..255`) in binary header offset `2` or `X-Rawgo-Rpc-Wire-Version` HTTP header | `1` (`0x01`) | Governs binary framing and HTTP header mapping. Any unknown wire version (`!= 1`) is rejected **before body allocation** with `CodeUnsupportedVersion` (`3`). |
| **3. Service Contract Version** | `v<major>[.<minor>[.<patch>]][-<tag>]` (`[A-Za-z0-9._-]+`, `2..64` ASCII bytes) | `"v1"`, `"v1.2"`, `"v2"` | Governs the schema and semantics of `<Service>/<Method>`. Unknown `<Service>/<Method>` returns `CodeUnknownMethod` (`2`); known `<Service>/<Method>` with an unsupported version returns `CodeUnsupportedVersion` (`3`) with `supported_versions` listed in the error envelope. |

### Additive vs. Breaking Contract Evolution
- **Additive Changes (Compatible Minor Versions)**:
  - Adding optional request or response fields with zero-value defaults is backward- and forward-compatible under the default `JSONCodec`.
  - A server method registered at `Version: "v1.2"` with `MinCompatibleVersion: "v1.0"` (or `CompatibleAliases: []string{"v1", "v1.0", "v1.1"}`) accepts calls requesting `"v1"`, `"v1.0"`, `"v1.1"`, or `"v1.2"`, executes the `"v1.2"` handler, and returns `rpc-negotiated-version: "v1.2"` in response metadata.
- **Breaking Changes (Major Versions)**:
  - Renaming or removing fields, changing field types, or altering semantic invariants requires a new major contract version (e.g., `"v2"`). Both `"v1"` and `"v2"` handlers may be registered side-by-side on the same `Server` and `Registry`.
- **Deprecation**:
  - Setting `Deprecated: true` and `DeprecationNotice: "..."` on `MethodSpec` attaches `rpc-deprecated: "true"` and `rpc-deprecation-notice` metadata to every response without breaking existing callers.

---

## 2. Binary Multiplexed Frame Protocol (`TransportMode: "frame"`)

### 2.1 Fixed 36-Byte Frame Header (Big-Endian)

Every frame on a TCP, TLS, or Unix domain socket stream begins with a fixed **36-byte header** in network byte order (big-endian), followed by `HeaderBlockLen` bytes of header metadata and `PayloadLen` bytes of payload:

```text
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|   Magic 'R'   |   Magic 'R'   |  WireVersion  |   FrameType   |  Bytes 0..3
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|     Flags     |    CodecID    |          StatusCode           |  Bytes 4..7
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                                                               |
+                            CallID                             +  Bytes 8..15
|                           (uint64)                            |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                                                               |
+                         TimeoutMicros                         +  Bytes 16..23
|                           (uint64)                            |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|         HeaderBlockLen        |           Reserved            |  Bytes 24..27
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                          PayloadLen                           |  Bytes 28..31
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                          FrameCRC32C                          |  Bytes 32..35
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                  HeaderBlock (HeaderBlockLen B)               |
+ - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - - +
|                    Payload (PayloadLen B)                     |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
```

| Byte Offset | Field | Type | Constraints & Validation |
| :--- | :--- | :--- | :--- |
| `0..1` | `Magic` | `[2]byte` | Must be `0x52, 0x52` (`"RR"`). Mismatch fails immediately with `CodeProtocolError` (`13`). |
| `2` | `WireVersion` | `uint8` | Must be `0x01`. Other values fail before body allocation with `CodeUnsupportedVersion` (`3`). |
| `3` | `FrameType` | `uint8` | `1`=`REQUEST`, `2`=`RESPONSE`, `3`=`CANCEL`, `4`=`PING`, `5`=`PONG`, `6`=`GOAWAY`, `7`=`ACK`. Other values fail with `CodeProtocolError` (`13`). |
| `4` | `Flags` | `uint8` | Bitmask: `0x01`=`FlagCompressedGzip`, `0x02`=`FlagError`, `0x04`=`FlagIdempotent`, `0x08`=`FlagAckRequested`, `0x10`=`FlagDeadlineSet`. Bits `5..7` (`0xE0`) must be `0` or fail with `CodeProtocolError`. |
| `5` | `CodecID` | `uint8` | `1`=`JSON` (`application/vnd.rawgo.rpc+json`), `2`=`Binary` (`application/vnd.rawgo.rpc+bin`). Unregistered codecs on `REQUEST` fail with `CodeUnsupportedCodec` (`4`). |
| `6..7` | `StatusCode` | `uint16` | `0` (`CodeOK`) on requests and successful responses; `1..15` (`ErrorCode`) on error responses. |
| `8..15` | `CallID` | `uint64` | Client-assigned monotonically increasing non-zero correlation ID (`> 0` required for `REQUEST`, `RESPONSE`, `CANCEL`, `ACK`; `0` for `PING`/`PONG`; highest accepted `CallID` for `GOAWAY`). |
| `16..23` | `TimeoutMicros` | `uint64` | Remaining execution budget in microseconds when `FlagDeadlineSet` (`0x10`) is set. Values `> 86,400,000,000` (24 hours) fail with `CodeProtocolError` (`13`). |
| `24..25` | `HeaderBlockLen` | `uint16` | Byte length of `HeaderBlock`. Validated against `Limits.MaxHeaderBytes` (default `16 KiB`) **before allocation**. |
| `26..27` | `Reserved` | `uint16` | Must be `0x0000`. Non-zero values fail with `CodeProtocolError` (`13`). |
| `28..31` | `PayloadLen` | `uint32` | Byte length of `Payload`. Validated against `MaxRequestBytes` / `MaxResponseBytes` (default `4 MiB`) **before allocation**. |
| `32..35` | `FrameCRC32C` | `uint32` | CRC-32C (Castagnoli polynomial `0x1EDC6F41`) computed over `header[0:32] || HeaderBlock || Payload`. Mismatch fails with `CodeProtocolError` (`ErrCRCMismatch`). |

### 2.2 Variable-Length `HeaderBlock` Layout

When `HeaderBlockLen > 0`, the `HeaderBlock` encodes the target procedure and metadata without delimiters:

1. `ServiceLen` (`uint8`) followed by `Service` (`ServiceLen` ASCII bytes matching `[A-Za-z0-9_.-]+`).
2. `MethodLen` (`uint8`) followed by `Method` (`MethodLen` ASCII bytes matching `[A-Za-z0-9_.-]+`).
3. `VersionLen` (`uint8`) followed by `Version` (`VersionLen` ASCII bytes, e.g. `"v1"`).
4. `MetaCount` (`uint16` big-endian, validated against `Limits.MaxMetadataEntries`, default `64`).
5. `MetaCount` entries, each encoded as:
   - `KeyLen` (`uint16` big-endian, `1..MaxMetadataKeyBytes`)
   - `Key` (`KeyLen` lowercase ASCII bytes matching `[a-z0-9_.-]+`)
   - `ValLen` (`uint16` big-endian, `0..MaxMetadataValueBytes`)
   - `Val` (`ValLen` valid UTF-8 bytes containing no control characters `0x00..0x1F` except `\t`, and no `0x7F`)

**Strict Parsing Rules**:
- Duplicate keys (after lowercase normalization) within `HeaderBlock` are rejected with `CodeProtocolError` (`ErrDuplicateMetadataKey`).
- Any truncated field or trailing unconsumed byte in `HeaderBlock` is rejected with `CodeProtocolError`.

### 2.3 Representative Binary Wire Exchange

**Request Frame (`math.Calc/Multiply@v1`, `CallID = 777`, `TimeoutMicros = 5,000,000`, Payload = `[6,7]`)**:
- Header (`36 B`):
  - `52 52` (`"RR"`) | `01` (`v1`) | `01` (`REQUEST`) | `10` (`FlagDeadlineSet`) | `01` (`CodecIDJSON`) | `00 00` (`CodeOK`)
  - `00 00 00 00 00 00 03 09` (`CallID = 777`)
  - `00 00 00 00 00 4c 4b 40` (`TimeoutMicros = 5,000,000`)
  - `00 2e` (`HeaderBlockLen = 46`) | `00 00` (`Reserved`)
  - `00 00 00 05` (`PayloadLen = 5`)
  - `<4-byte CRC32C>`
- HeaderBlock (`46 B`):
  - `09` `"math.Calc"` | `08` `"Multiply"` | `02` `"v1"` | `00 01` (`1` metadata entry)
  - `00 0e` `"correlation-id"` | `00 08` `"indep-42"`
- Payload (`5 B`): `5b 36 2c 37 5d` (`[6,7]`)

**Response Frame (`CallID = 777`, `StatusCode = CodeOK`, Payload = `42`)**:
- Header (`36 B`): `52 52 01 02 00 01 00 00 00 00 00 00 00 00 03 09 ...`
- Payload (`2 B`): `34 32` (`42`)

---

## 3. HTTP/1.1 & HTTP/2 Mapping (`Server.ServeHTTP` & `TransportMode: "http"`)

| Element | HTTP Wire Representation |
| :--- | :--- |
| **HTTP Method & Path** | `POST <HTTPBasePath>/<Service>/<Method>` (default `/rpc/<Service>/<Method>`). Non-`POST` requests return `405 Method Not Allowed`. |
| **Wire Version Header** | `X-Rawgo-Rpc-Wire-Version: 1` |
| **Contract Version** | Request: `X-Rawgo-Rpc-Contract-Version: v1`<br>Response: `X-Rawgo-Rpc-Negotiated-Version: v1` |
| **Call ID & Correlation** | `X-Rawgo-Rpc-Call-Id: <uint64>`, `X-Rawgo-Rpc-Correlation-Id: <id>` |
| **Remaining Timeout Budget** | `X-Rawgo-Rpc-Timeout-Us: <uint64 microseconds>` (monotonic relative budget; immune to inter-host clock skew) |
| **Idempotency** | `X-Rawgo-Rpc-Idempotency-Key: <key>`, `X-Rawgo-Rpc-Idempotent: true` |
| **Custom Metadata** | `X-Rawgo-Rpc-Meta-<key>: <value>` |
| **Content-Type** | `application/vnd.rawgo.rpc+json; charset=utf-8` (or `application/json`, `application/vnd.rawgo.rpc+bin`) |
| **Compression** | `Content-Encoding: gzip` (decompressed through `io.LimitReader(r, MaxDecompressedBytes+1)`) |
| **Error Envelope** | HTTP status mapped via `ErrorCode.HTTPStatus()`, header `X-Rawgo-Rpc-Error-Code: <CODE>`, and JSON body `WireErrorEnvelope`. |

### Error Envelope Schema (`WireErrorEnvelope`)

```json
{
  "code": "UNSUPPORTED_VERSION",
  "code_num": 3,
  "message": "method \"orders.OrderService/CreateOrder\" does not support contract version \"v9\" (supported: v1, v1.0, v1.1, v1.2, v2)",
  "service": "orders.OrderService",
  "method": "CreateOrder",
  "version": "v9",
  "correlation_id": "8f12a409c11e0021",
  "outcome": "not_dispatched",
  "retryable_hint": false,
  "supported_versions": ["v1", "v1.0", "v1.1", "v1.2", "v2"],
  "details": {
    "requested_version": "v9",
    "supported_versions": "v1,v1.0,v1.1,v1.2,v2"
  }
}
```
