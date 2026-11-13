# RawGo Global Industrial Digital Twin, Columnar OLAP Lakehouse & Supply-Chain Engine (`examples/sovereign-lakehouse`)

A flagship industrial IoT digital twin, columnar Parquet/OLAP lakehouse, Reed-Solomon erasure-coded storage, and deductive Datalog supply-chain reference application built on **RawGo** with **100% zero third-party dependencies**.

## Integrated Primitives & Architecture

1. **Gorilla XOR-Compressed Time-Series Database & PromQL Rate Evaluator (`github.com/ericsonweah/rawgo/primitives/tsdb`)**:
   - Ingests industrial EUV lithography turbine telemetry into Gorilla XOR-compressed chunks and evaluates `rate(turbine_output_kwh_total{facility="fab-dresden-01"}[1m])`.
2. **Holt-Winters Triple-Exponential Smoothing & Seasonal Hybrid ESD Anomaly Detector (`github.com/ericsonweah/rawgo/primitives/anomaly`)**:
   - Detects seasonal thermal spikes in laser chamber telemetry using `NewHoltWinters` and `DetectSeasonalESD`.
3. **Columnar Parquet/Arrow Storage, Cost-Based Vectorized OLAP & Reed-Solomon Erasure RAID (`github.com/ericsonweah/rawgo/primitives/parquet`, `github.com/ericsonweah/rawgo/primitives/olap`, `github.com/ericsonweah/rawgo/primitives/erasure`)**:
   - Writes `.rgpq` columnar RowGroups with `ZoneMap` min/max statistics, prunes non-matching RowGroups via `ScanWithFilter`, executes vectorized `GROUP BY ROLLUP` wafer-yield queries (`olap.Engine.Execute`), and heals simulated disk loss + silent bitrot using Cauchy Reed-Solomon `RS(4,2)` over $\text{GF}(2^8)$ (`erasure.Codec.Reconstruct`).
4. **Stratified Recursive Datalog Supply-Chain Reasoner, Erlang-C + USL Capacity Simulator & Two-Phase Commit Coordinator (`github.com/ericsonweah/rawgo/primitives/datalog`, `github.com/ericsonweah/rawgo/primitives/sim`, `github.com/ericsonweah/rawgo/primitives/twopc`)**:
   - Computes multi-tier upstream supplier resilience (`verified_resilient_supplier`) and derivation provenance (`Explain`), solves Erlang-C $M/M/c$ queueing + Universal Scalability Law (`SolveMMc`, `EvaluateUSL`), and executes atomic cross-warehouse reticle reservation (`twopc.Coordinator.Execute`).
5. **NexosJS v0.2.0 Digital Twin & Lakehouse Explorer (`github.com/ericsonweah/rawgo/primitives/nexosjs`)**:
   - Serves `/facilities/:facilityId/{telemetry,lakehouse,supply-chain}` with Nested Layouts (`root` -> `facility-shell`), Parallel Slots (`@sidebar`, `@storage-inspector`), Out-of-Order Streaming Suspense (`B2-gorilla-tsdb-anomaly` flushing ahead of `B1-parquet-olap-erasure`), RSC Flight Wire Protocol (`application/vnd.nexos.flight+x-ndjson`), and R1.49 Compaction Epoch Recovery (`409 Conflict`).

## Verification

```bash
cd examples/sovereign-lakehouse
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
