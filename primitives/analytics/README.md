# `github.com/ericsonweah/rawgo/primitives/analytics` (`v0.1.0`)

Standalone, 100% zero-dependency vectorized columnar analytics and OLAP rollup engine for Go.

## Capabilities

- **Vectorized In-Memory & On-Disk Columnar Storage**:
  - Typed columnar arrays (`TypeString` dictionary-encoded `uint32` codes, `TypeInt64`, `TypeFloat64`, `TypeBool`, `TypeTimestamp` UTC Unix nanoseconds) with per-column null bitmaps, primary-key indexed MVCC deletion bitmaps (`UpsertRow`, `DeleteRow`, `Compact`), 1024-row segment min/max zone maps, and SHA-256 checksummed on-disk persistence (`Open(dir)`, `Flush()`, `Reload()`).
- **Real-Time CDC Materialization (`ApplyCDC` & `MaterializedRollup`)**:
  - Processes `insert`, `upsert`, `update`, and `delete` CDC events with automatic old-row retraction and new-row accumulation across pre-aggregated OLAP rollup cubes (`DefineRollup`, `QueryRollup`).
- **Time-Series Bucketing & Sub-Millisecond Group-By Rollups**:
  - Vectorized `Query` execution with zone-map segment pruning, dictionary-coded filtering, multi-dimensional `GroupBy`, hierarchical `GROUP BY ROLLUP` subtotals + grand total (`Rollup: true`), `TimeBucket` truncation (`1s`, `1m`, `5m`, `15m`, `1h`, `1d`, `1w`, `1mo`, `1q`, `1y`, plus gap filling), and `Having` post-aggregation predicates.
  - Aggregations: ` count`, `count_distinct`, `sum`, `avg`, `min`, `max`, `variance`, `stddev`, `median` (`p50`), `p90`, `p95`, `p99`, `first`, `last`.
- **Analytical Window Functions (`WindowSpec`)**:
  - `row_number`, `rank`, `dense_rank`, `lag`, `lead`, `running_sum`, `running_avg`, `moving_avg`, `delta`, `pct_change`, and `pct_of_total` over arbitrary `PartitionBy` and `OrderBy` specifications.
- **Distributed Scatter-Gather Rollup Merging (`MergeQueryResults`)**:
  - Combines partial shard/node `QueryResult`s (including partial counts, sums, sums of squares, extrema, distinct sets, and quantile samples) into a globally accurate OLAP result.
