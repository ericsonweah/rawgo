// Package olap provides RawGo's zero-dependency columnar analytical query engine,
// multi-dimensional data cube lattice builder, mergeable cardinality and quantile
// sketches, late-materialized selection-vector scanning, equality-saturation join
// plan exploration, and dictionary/RLE-compressed telemetry lakehouse rollups.
//
// Importing this package never spawns goroutines, opens files or network sockets,
// or mutates global state.
//
// # Core Capabilities
//
//   - Columnar Engine & Cost-Based Optimizer ([Engine], [NewEngine], [VectorBatch]):
//     Pre-caches columnar vectors on [Engine.LoadTable], pushes single-table
//     predicates below hash joins, reorders joins by estimated filtered cardinality,
//     and executes streaming GROUP BY / ROLLUP / CUBE aggregations and analytical
//     window functions (ROW_NUMBER, RANK, DENSE_RANK, LAG, LEAD, running SUM).
//   - Late-Materialized Scans ([FilterVectorBatchLateMaterialized], [SelectionVector]):
//     Evaluates conjunctive predicates lazily over tight uint32 row-index vectors
//     and materializes only projected payload columns for surviving rows.
//   - Multi-Dimensional Cuboid Lattice ([BuildDataCube]):
//     Dictionary-encodes dimension columns and builds GROUPING SETS, ROLLUP, or
//     full 2^d CUBE lattices with SQL GROUPING_ID bitmasks and Iceberg/Top-K pruning.
//   - Mergeable Analytical Sketches ([HLLSketch], [DDSketch]):
//     Zero-allocation HyperLogLog++ distinct cardinality estimation (with Poisson MLE
//     refinement) and worst-case relative-error logarithmic quantile sketches.
//   - Columnar Telemetry Lakehouse ([TelemetryLakehouse]):
//     Ingests sorted batches into dictionary + RLE compressed blocks with zone-map
//     pruning and RLE run-stepping GROUP BY + DDSketch/HLL rollups.
package olap
