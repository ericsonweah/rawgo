# `primitives/olap` — Zero-Dependency Columnar OLAP SQL Query Planner, Cost-Based Optimizer & Vectorized Execution Engine

`github.com/ericsonweah/rawgo/primitives/olap` provides a pure-Go analytical SQL query planner, cost-based optimizer (CBO), and vectorized columnar execution engine with zero third-party dependencies:

- **Cost-Based Query Optimizer (CBO) & Cardinality Estimator**: Tracks per-table row counts, HyperLogLog-style distinct cardinality (`NDV`), null ratios, and min/max/equi-depth histogram statistics (`AnalyzeTable`); pushes single-table filter predicates below joins (`PredicatePushdown`), prunes unused columns, and reorders hash joins so the lower-cardinality relation becomes the hash-table build side.
- **Vectorized Columnar Batch Execution (`VectorBatch` / `ColumnVector`)**: Processes typed columnar arrays (`Float64`, `Int64`, `String`) with selection bitvectors.
- **Multi-Dimensional `GROUP BY` (`STANDARD`, `WITH ROLLUP`, `WITH CUBE`)**: Computes hierarchical subtotals (`ROLLUP`), full power-set cross-tabulations (`CUBE`), and grand totals across `SUM`, `COUNT`, `AVG`, `MIN`, and `MAX`.
- **Analytical Window Functions (`OVER (PARTITION BY ... ORDER BY ...)`)**: Evaluates `ROW_NUMBER()`, `RANK()`, `DENSE_RANK()`, `LAG(col, offset)`, `LEAD(col, offset)`, and cumulative `SUM(col)` window frames.
