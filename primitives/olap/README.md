# `primitives/olap` — Zero-Dependency Columnar OLAP Query Planner, Cuboid Lattice, Mergeable Sketches & Vectorized Execution Engine (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/olap` provides a pure-Go analytical SQL query planner, cost-based optimizer (CBO), dictionary-encoded cuboid lattice, mergeable cardinality/quantile sketches, and late-materialized vectorized execution engine with zero third-party dependencies.

## Highlights

- **Columnar Cuboid Lattice (`BuildDataCube`, `v0.2.0`)**:
  - Dictionary-encodes dimension columns (`0 = ALL`, `1..K` sorted values), evaluates arbitrary `GROUPING SETS` (`CubeGroupingSets`), hierarchical `ROLLUP` (`CubeRollup`), and full $2^d$ `CUBE` (`CubeFull`) with SQL `GROUPING_ID` bitmasks, and applies Iceberg `MinSupportCount` / `MinSumMeasure` and `TopK` pruning.
- **Mergeable `HLLSketch` & Relative-Error `DDSketch` (`v0.2.0`)**:
  - `NewHLLSketch(precision)` ($p \in [4..16]$) with `AddUint64`, `AddBytes`, `Merge`, small-range LinearCounting, and Poisson MLE bias elimination (`< 2%` error at $p = 12$, `0 allocs/op` updates).
  - `NewDDSketch(relativeAccuracy)` ($\alpha \in (0, 1)$, e.g. `0.01`) with `Add`, `Merge`, and `Quantile(q)` guaranteeing worst-case relative error $\le \alpha$ across `P50`, `P95`, `P99`.
- **Late-Materialized Selection-Vector Scan (`SelectionVector`, `FilterVectorBatchLateMaterialized`, `v0.2.0`)**:
  - Evaluates conjunctive predicates lazily via tight `uint32` selection index vectors in place before materializing only projected payload columns (**5.09x faster** and **10.45x lower bytes/op** than eager batch materialization on 10K-row wide batches).
- **Cost-Based Query Optimizer (CBO), E-Graph Join Saturation, `ROLLUP`/`CUBE` & Window Functions (`v0.1.0`)**:
  - `Engine.Optimize` / `Engine.Execute`, `SaturateAndExtractOptimalJoinPlan`, hash joins, and `OVER (PARTITION BY ... ORDER BY ...)` window frames.

## Measured `v0.2.0` Benchmarks (`-count=3 -benchmem`, `darwin/amd64`)

| Benchmark | Median Latency | Bytes/Op | Allocs/Op |
|---|---:|---:|---:|
| `BenchmarkV020EagerMaterializedScan_10KRows-16` | `129,699 ns/op` | `95,543 B/op` | `127 allocs/op` |
| `BenchmarkV020LateMaterializedScan_10KRows-16` | `25,460 ns/op` (**5.09x speedup**) | `9,141 B/op` (**10.45x savings**) | `48 allocs/op` |
| `BenchmarkV020HLLSketch_AddUint64_P12-16` | `6.555 ns/op` | `0 B/op` | `0 allocs/op` |
| `BenchmarkV020DDSketch_Add_Alpha001-16` | `30.91 ns/op` | `0 B/op` | `0 allocs/op` |
