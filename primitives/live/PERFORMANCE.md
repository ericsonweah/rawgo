# `rawgo-live` Performance Evidence & Scalability Profile

## Test Environment

- **OS / Architecture**: `darwin/amd64` (macOS)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical threads)
- **Go Toolchain**: `go1.27.3` (`GOWORK=off GOPROXY=off GOTOOLCHAIN=local`)
- **Reproducible Command**:
  ```sh
  cd primitives/live
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -v -run=TestLatencyPercentilesAndConnectionMemoryProfile -bench=. -benchmem -benchtime=500ms ./...
  ```

---

## 1. Microbenchmark Throughput & Allocation Results

| Benchmark | Throughput (`ops/s`) | Latency (`ns/op`) | Bytes / Op | Allocs / Op | Workload |
| :--- | ---: | ---: | ---: | ---: | :--- |
| `BenchmarkNativeHTMLTemplateBaseline` | ~242,770 | `4,119 ns` (`4.1 µs`) | `580 B` | `21` | Raw `html/template` execution baseline |
| `BenchmarkSnapshotSealAndOpenHMAC` | ~35,450 | `28,209 ns` (`28.2 µs`) | `4,722 B` | `56` | JSON marshal + HMAC-SHA256 seal + constant-time verify + unmarshal |
| `BenchmarkSnapshotSealAndOpenAES256GCM` | ~24,690 | `40,498 ns` (`40.5 µs`) | `10,093 B` | `101` | AES-256-GCM encrypt + HMAC-SHA256 seal + verify + decrypt |
| `BenchmarkLiveSSRMountHMAC` | ~34,450 | `29,025 ns` (`29.0 µs`) | `9,241 B` | `108` | Full component `Mount` + `RenderTemplate` + state reflection + HMAC seal + container wrap |
| `BenchmarkLiveSSRMountAES256GCM` | ~22,210 | `45,028 ns` (`45.0 µs`) | `14,296 B` | `133` | Full component `Mount` + `RenderTemplate` + AES-256-GCM encrypted snapshot |
| `BenchmarkStatelessHTTPActionDispatch` | ~14,060 | `71,128 ns` (`71.1 µs`) | `21,923 B` | `173` | Full HTTP `POST /_live/action` decode -> verify -> hydrate -> action -> render -> re-seal |
| `BenchmarkWebSocketActionRoundtrip` | ~4,640 | `215,368 ns` (`215 µs`) | `17,955 B` | `119` | Full TCP loopback RFC 6455 client frame -> server action + render + seal -> `patch` + `ack` frames |
| `BenchmarkBroadcastRoomFanout64Clients` | ~8,065 (`516k frames/s`) | `123,984 ns` (`124 µs`) | `52,100 B` | `433` | Room broadcast enqueued & delivered across 64 live WebSocket connections |

### Comparison Against Native Go Baseline
- Raw `html/template` rendering of the same template fragment takes **`4.1 µs`** (`580 B`).
- A complete stateful `rawgo-live` SSR mount (`BenchmarkLiveSSRMountHMAC`) adds **`~24.9 µs`** (`8.6 KB`) to perform Principal binding, cached struct state extraction, JSON serialization, HMAC-SHA256 signing, and hydratable container wrapping—sustaining **>34,000 full Live mounts/sec** per core.

---

## 2. End-to-End Latency Percentiles (`p50` / `p95` / `p99`) & Memory

Measured via `TestLatencyPercentilesAndConnectionMemoryProfile` over real loopback TCP WebSocket sockets:

| Workload | Samples / Ops | Throughput | `p50` | `p95` | `p99` | Heap / Active Connection |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| **Single-Client WS Action -> Patch + Ack** | `500` | ~4,640 ops/s | **`209 µs`** | **`434 µs`** | **`1.28 ms`** | — |
| **32 Concurrent WS Clients (25 actions each)** | `800` | **`16,108 ops/s`** | **`1.05 ms`** | **`6.63 ms`** | **`9.89 ms`** | **`~90 KiB`** (`92,033 B`, incl. `bufio` read/write buffers + mounted component + 128-slot dedup ring + 64-slot `sendCh`) |

---

## 3. Justified Optimizations & Known Limitations

- **Cached Reflection Metadata (`typeMetaCache`)**: Field indices, wire tags, and action method signatures are inspected once per `reflect.Type` via `sync.Map`, avoiding repeated struct/method reflection scans on every action.
- **Lock-Free Telemetry & Counters**: `EngineStats` and `InstrumentationHooks` (`atomic.Pointer`) avoid mutex contention on hot dispatch and broadcast paths.
- **Known Limitations**:
  - **Single-Node Default State**: Out of the box, persistent WebSocket/SSE sessions and `PresenceTracker` live in process memory. Multi-node horizontal deployments require supplying an application-level `PubSubAdapter` (e.g., Redis/NATS/PostgreSQL LISTEN) and/or relying on sealed snapshots + `recovery_sync` across sticky or non-sticky load balancers.
  - **Full Component HTML Over Wire (Subtree Morphing)**: Patches transmit the rendered HTML of the component (or `TargetSubtrees` fragments) rather than binary tree diffs. For typical interactive components (`0.5–8 KiB`), HTML morphing is simpler, debuggable, and sub-millisecond; very large lists (>1,000 rows) should use `DataTableState` pagination (`PageSize <= 100`) or `StreamChunk`.
  - **In-Memory `UploadRegistry`**: Live uploads are buffered in bounded memory (`MaxFileSize` / `MaxTotalBytes`) until consumed by the component action (`ConsumeUpload`) or swept by TTL. Multi-gigabyte streaming object uploads should use presigned direct storage URLs (`primitives/storage`) instead.
