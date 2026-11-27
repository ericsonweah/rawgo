# RawGo `primitives/parquet` (`v0.2.0`)

Zero-dependency Apache-Parquet/Arrow-style columnar file format engine (`Version = "v0.2.0"`) with Hybrid RLE / Bit-Packing (`EncodeRLEBitPackedHybrid`), `DELTA_BINARY_PACKED` miniblock frame-of-reference integer packing (`EncodeDeltaBinaryPackedInt64`), IEEE-754 `BYTE_STREAM_SPLIT` float64 lane transposition (`EncodeByteStreamSplitFloat64`), pure-Go `XXHash64` + 256-bit `SplitBlockBloomFilter` row-group pruning, nullable `DefinitionLevels`, Column Projection Pushdown (`ColumnarTableWriter` / `ColumnarTableScanner`), and full backward compatibility with `v0.1.0` `.rgpq` files.

## Capabilities (`v0.2.0`)

- **Columnar Page Codecs (`v020_codecs_bloom_projection.go`)**:
  - **Hybrid RLE / Bit-Packing (`EncodeRLEBitPackedHybrid`, `DecodeRLEBitPackedHybrid`)**: Encodes repetition/definition levels and low-bitwidth dictionary ordinals (`0..32` bits) switching dynamically between `(runLen << 1) | 0` RLE runs and `(numGroups << 1) | 1` 8-value bit-packed groups.
  - **`DELTA_BINARY_PACKED` (`EncodeDeltaBinaryPackedInt64`, `DecodeDeltaBinaryPackedInt64`)**: Partitions consecutive `int64` deltas into 128-value blocks of 4 × 32-value miniblocks with ZigZag `minDelta` frame-of-reference subtraction and exact per-miniblock bitwidths (`0` bytes per constant-stride miniblock).
  - **`BYTE_STREAM_SPLIT` (`EncodeByteStreamSplitFloat64`, `DecodeByteStreamSplitFloat64`)**: Transposes IEEE-754 `float64` values across 8 contiguous byte-position lanes for superior compression of scientific and financial floating-point series.
- **Parquet `SplitBlockBloomFilter` & Column Projection Pushdown**:
  - **`SplitBlockBloomFilter` + `XXHash64`**: Official Parquet 8 × 32-bit salt-multiplied 256-bit split blocks stored per `(row_group, column)` so equality (`=`) and set (`IN (...)`) predicates prune RowGroups even when `ZoneMap` `[min, max]` intervals overlap.
  - **`ColumnarTableWriter` / `ColumnarTableScanner`**: Supports `ColInt64`, `ColFloat64`, `ColString`, and nullable `DefinitionLevels`, skips unrequested column chunks via `ProjectedColumns`, and reports exact `ScanStats` (`TotalRowGroups`, `RowGroupsScanned`, `ZoneMapPruned`, `BloomPruned`, `BytesRead`, `BytesSkipped`).
- **`v0.1.0` `.rgpq` Compatibility (`parquet.go`)**:
  - Preserves `Writer`, `ScanWithFilter`, `EncodeDeltaZigZag`/`DecodeDeltaZigZag`, and `EncodeDictionaryRLE`/`DecodeDictionaryRLE`.

## Representative Benchmarks (`v0.2.0`, `darwin/amd64`, Go `1.27.4`)

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocs (`allocs/op`) |
|---|---:|---:|---:|
| `BenchmarkParquetDeltaBinaryPackedInt64-16` (`4,096` int64 round-trip) | `66,825` | `36,848` | `8` |
| `BenchmarkParquetByteStreamSplitFloat64-16` (`4,096` float64 round-trip) | `36,628` | `65,536` | `2` |
| `BenchmarkParquetBloomAndProjectionScan-16` (`16` RGs, Bloom + Projection) | `23,891` | `27,720` | `108` |
