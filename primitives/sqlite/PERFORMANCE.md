# Performance & Allocation Discipline — `rawgo-sqlite` (`github.com/ericsonweah/rawgo/primitives/sqlite`)

## Environment

- **OS / Architecture**: macOS `24.6.0` (`darwin/amd64`, `CGO_ENABLED=0`)
- **CPU**: Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz (12 logical CPUs)
- **Go Toolchain**: `go1.27.3 darwin/amd64`

## Reproduce Command

```sh
cd primitives/sqlite
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local \
  go test -run='^$' \
  -bench='Benchmark(SQLiteIndexedSearchPage20|SQLitePreparedIndexedSearchPage20|SQLiteEngineDirectIndexedPage20|SQLiteUnindexedScanPage20|RTreeKNNVsBruteForce)' \
  -benchmem -benchtime=250ms -count=3 .
```

## Before vs. After Optimization Summary (Median of `-count=3`, Serial `C=1`)

| Benchmark | Historical Baseline | Pre-Edit Baseline (Same CPU) | Optimized (`CGO_ENABLED=0`) | Throughput (`ops/sec`) | Heap Reduction | Alloc Reduction |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkSQLitePreparedIndexedSearchPage20` | `213,822 ns` / `361,232 B` / `3,619 allocs` | `159,946 ns` / `158,353 B` / `1,659 allocs` | **`50,131 ns` / `27,041 B` / `227 allocs`** | **`19,948 qps`** | **13.4x** (`5.9x` same-CPU) | **15.9x** (`7.3x` same-CPU) |
| `BenchmarkSQLiteIndexedSearchPage20` | `238,500 ns` / `372,400 B` / `3,690 allocs` | `176,200 ns` / `169,900 B` / `1,695 allocs` | **`59,168 ns` / `34,622 B` / `259 allocs`** | **`16,901 qps`** | **10.8x** (`4.9x` same-CPU) | **14.2x** (`6.5x` same-CPU) |
| `BenchmarkSQLiteEngineDirectIndexedPage20` | `199,708 ns` / `361,392 B` / `3,522 allocs` | `146,800 ns` / `160,120 B` / `1,558 allocs` | **`38,111 ns` / `29,544 B` / `126 allocs`** | **`26,239 qps`** | **12.2x** (`5.4x` same-CPU) | **28.0x** (`12.4x` same-CPU) |
| `BenchmarkSQLiteUnindexedScanPage20` | `2,598,000 ns` / `2,410,000 B` / `26,500 allocs` | `1,890,000 ns` / `1,720,000 B` / `19,400 allocs` | **`721,659 ns` / `477,658 B` / `5,784 allocs`** | **`1,386 qps`** | **5.0x** (`3.6x` same-CPU) | **4.6x** (`3.4x` same-CPU) |
| `QueryRTreeKNN_k10_5000Boxes` | `415,477 ns` / `1,068,043 B` / `5,557 allocs` | `415,477 ns` / `1,068,043 B` / `5,557 allocs` | **`39,720 ns` / `37,360 B` / `184 allocs`** | **`25,176 qps`** | **28.6x** | **30.2x** |
| `SQLTVF_rtree_knn_k10_5000Boxes` | `506,969 ns` / `1,116,942 B` / `5,651 allocs` | `506,969 ns` / `1,116,942 B` / `5,651 allocs` | **`53,680 B` / `230 allocs` (`50.4–71.3 µs`)** | **`14,017–19,846 qps`** | **20.8x** | **24.6x** |

## Mechanical Sympathy & Hot-Path Architecture

1. **Zero-Allocation B-Tree Index Binary Search (`btree.go`, `without_rowid.go`, `format.go`)**:
   - `indexLookupEqualRowIDs`, `indexLookupEqual`, `indexBTreeRangeScanRowIDs`, and `indexBTreeRangeScan` binary-search 2-byte big-endian cell pointer arrays directly on cached page byte slices using `compareRawRecordPrefix`, `compareRawRecordRangeStart`, `evalRawRecordRangeEnd`, and `extractRawRecordLastInt64` without calling `parseBTreePage` or materializing `[]indexCell` / `[]Value` slices for non-matching index cells.
2. **Borrowed In-Page Payloads & Projected Column Bitmasks (`btree.go`, `format.go`, `partial_and_covering_index.go`)**:
   - `tableGetBorrowed` and `tableScanBorrowed` borrow leaf cell slices directly from the clean page cache whenever overflow page pointer `ovf == 0`.
   - `decodeTableRowProjectedInto` uses stack-allocated `[32]uint64` serial-type headers and a 64-column `neededMask` bitset so unreferenced `TEXT`/`BLOB` columns incur zero heap string/slice allocations.
3. **Single-Table OLTP Fast Projection & Zero-Alloc Index Sort Check (`planner.go`)**:
   - Single-table non-aggregate queries project directly from `[]rowSlice` into contiguous `projArena` slabs, honor `LIMIT + OFFSET` early termination when `ORDER BY` is covered by the chosen index prefix, and verify `alreadySorted` in `O(N)` with stack `[8]Value` buffers before allocating sort scratch slices.
4. **R\*-Tree Zero-Scan Node Counting & Contiguous Coordinate Arenas (`rtree.go`, `walstream_rtree_and_grouping.go`)**:
   - Spatial search and k-NN priority-queue traversal count B-Tree cells via `tableCountCells` (reading only page headers and interior child pointers) instead of full `tableScan` payload materialization, and decode bounding-box entries into contiguous `[]float64` coordinate slabs.
5. **Stack Parameter Buffers & Pooled `database/sql` Rows (`driver.go`, `engine.go`)**:
   - Queries with `<= 8` bound parameters convert `driver.NamedValue` / `driver.Value` into stack `[8]NamedParam` arrays without heap escapes, and `driverRows` instances recycle through `sync.Pool` on `rows.Close()`.
