# `rawgo-push` Performance & Benchmark Evidence

## 1. Environment & Methodology

- **OS / Architecture**: `darwin/amd64` (`Darwin Kernel Version 24.6.0: x86_64`)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```sh
  cd primitives/push && GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem ./...
  ```

Cryptographic costs (RFC 8291 P-256 ECDH + HKDF-SHA256 + AES-128-GCM encryption/decryption and RFC 8292 ES256 VAPID signing/caching) are benchmarked **separately** from local loopback HTTPS (`httptest.NewTLSServer`) dispatch.

---

## 2. Before vs. After Optimization Measurements

### Optimizations Applied
1. **Eliminated Redundant P-256 Scalar Multiplication in `EncryptWebPush`**: The initial baseline generated an ephemeral `*ecdh.PrivateKey`, serialized `asPrivKey.Bytes()`, and passed those bytes into `EncryptWebPushDeterministic`, which called `ecdh.P256().NewPrivateKey` a second time and allocated `EncryptionIntermediates` slices on every call. `encryptWebPushFast` now uses the generated `*ecdh.PrivateKey` directly, stack-allocates the 144-byte `WebPush: info\x00` buffer, and seals the single RFC 8188 record in-place inside the pre-allocated output slice.
2. **Single-Pass Subscription Key Parsing in `PrepareRequest`**: Eliminated two redundant `ecdh.P256().NewPublicKey` point validations per `Send` by decoding and validating `p256dh` and `auth` once in `PrepareRequest` and passing the parsed `*ecdh.PublicKey` directly to `encryptWebPushFast`.

### Measured Results (`go1.27.3 darwin/amd64`)

| Benchmark | Workload / Payload Size | Before Optimization | After Optimization | Improvement |
|---|---|---|---|---|
| `BenchmarkEncryptWebPush_256B-12` | RFC 8291 P-256 ECDH + HKDF + AES-128-GCM (`256 B` plaintext -> `359 B` body) | `120,466 ns/op` (`8,160 B/op`, `89 allocs/op`) | **`90,547 ns/op`** (`6,120 B/op`, `64 allocs/op`) | **-24.8% latency, -25.0% bytes, -28.1% allocs** |
| `BenchmarkEncryptWebPush_Max3993B-12` | Max RFC 8291 payload (`3,993 B` plaintext -> `4,096 B` body) | `122,671 ns/op` (`16,448 B/op`, `89 allocs/op`) | **`100,066 ns/op`** (`9,832 B/op`, `64 allocs/op`) | **-18.4% latency, -40.2% bytes, -28.1% allocs** |
| `BenchmarkDecryptWebPush_256B-12` | RFC 8291 P-256 ECDH + HKDF + AES-128-GCM decrypt (`256 B`) | `109,665 ns/op` (`6,520 B/op`, `69 allocs/op`) | **`99,455 ns/op`** (`6,520 B/op`, `69 allocs/op`) | **-9.3% latency** |
| `BenchmarkSignVAPIDToken_Uncached-12` | Uncached ES256 JWT signature + header formatting | `63,968 ns/op` (`8,180 B/op`, `82 allocs/op`) | **`52,888 ns/op`** (`8,179 B/op`, `82 allocs/op`) | **~18,900 signs/sec** |
| `BenchmarkGetOrSignVAPIDToken_Cached-12` | Origin-isolated `VAPIDTokenCache` hit `(KeyID, Aud, Sub)` | `184.4 ns/op` (`0 B/op`, `0 allocs/op`) | **`86.8 ns/op`** (`0 B/op`, `0 allocs/op`) | **0 allocs/op (~11.5M lookups/sec)** |
| `BenchmarkSenderSend_LocalTLS_Single-12` | Full `Sender.Send` (validate + cached VAPID + encrypt `256 B` + local HTTPS `POST`) | `424,955 ns/op` (`23,595 B/op`, `262 allocs/op`) | **`344,306 ns/op`** (`19,972 B/op`, `220 allocs/op`) | **-19.0% latency, -15.4% bytes, -16.0% allocs** |
| `BenchmarkSenderSendBulk_LocalTLS_32Targets-12` | `Sender.SendBulk` (`32` targets, `16` bounded workers, `256 B` payload, local HTTPS) | — | **`5,476,746 ns/op`** (`~171 µs/target`, `~5,840 msgs/sec`) | Bounded 16-worker pool (no 1-goroutine-per-target spike) |

---

## 3. Methodological Limits

- **Cryptographic Bound vs. Network Bound**: On a single core, `EncryptWebPush` is dominated by the ephemeral NIST P-256 ECDH key generation and shared-secret scalar multiplication (`~90–100 µs/message`), while cached VAPID `Authorization` lookup takes `< 90 ns` with `0 B/op`.
- **Local Loopback TLS vs. Real Push Providers**: `BenchmarkSenderSend_LocalTLS_Single` and `BenchmarkSenderSendBulk_LocalTLS_32Targets` measure local in-process `httptest.NewTLSServer` dispatch over loopback keep-alive connections (`~0.34 ms` per single sequential send, `~5,840 msgs/sec` with 16 concurrent workers). Real internet push services (`fcm.googleapis.com`, `web.push.apple.com`, `updates.push.services.mozilla.com`) exhibit WAN round-trip latencies (`15–150 ms` per request) and enforce per-endpoint and per-origin rate limits (`429 Too Many Requests`). Local mock throughput must never be extrapolated as real-provider delivery capacity.
