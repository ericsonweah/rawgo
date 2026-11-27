# RawGo Flagship Application: Autonomous Smart-Grid & Event-Sourced Actor Mesh (`examples/sovereign-energy-grid`)

`examples/sovereign-energy-grid` is a 100% zero-third-party-dependency autonomous electrical smart-grid dispatch, synchrophasor telemetry, and N-1 contingency simulation platform uniting 7 RawGo primitives:

1. **`primitives/actor`**: Erlang/Akka-style supervision trees (`OneForOne`), automatic fault-trip panic recovery, location-transparent remote actor messaging (`wecc-north` <-> `wecc-south`), virtual substation grains (`sub-pacific-500kv`), and dead-letter office capture.
2. **`primitives/stm`**: Software Transactional Memory (MVCC) with optimistic `TVar[T]` transfers strictly conserving total megawatts across grid interconnections and composable `OrElse` fallback from solar microgrids to utility battery reserves.
3. **`primitives/eventsource`**: Optimistic-concurrency append-only event streams, `v1 -> v2` schema upcasters, snapshot-accelerated state replay, and counterfactual branch forking (`ForkBranchAtVersion`) for N-1 transmission contingency simulation.
4. **`primitives/servicemesh`**: xDS-style SCADA control plane and L7 sidecar proxy with Peak-EWMA + Power-of-Two-Choices (P2C) load balancing, consecutive-5xx outlier ejection, and shadow traffic mirroring to a digital-twin cluster.
5. **`primitives/sketch`**: Sub-linear synchrophasor telemetry sketches including 10-bit `HyperLogLog++` for AMI smart-meter cardinality, conservative-update `CountMinSketch`, `CuckooFilter` for IED relay authentication, and `TDigest` for streaming P99 grid frequency (`Hz`).
6. **`primitives/wire`**: Zero-copy binary wire codec (`RGWR`) with sorted 8-byte field descriptors for `O(log F)` zero-allocation field slicing and backward/forward schema evolution compatibility verification.
7. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/grids/:gridId/{substations,eventsource,servicemesh}`), RSC-style partial leaf layout diffing, and epoch-validated server actions.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
