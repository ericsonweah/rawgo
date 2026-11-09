# RawGo `primitives/parquet`

Zero-dependency Apache-Parquet/Arrow-style columnar file format engine (`.rgpq`) with Dictionary + RLE string encoding, Delta-ZigZag-VarInt integer packing, RowGroup Min/Max Zone-Map predicate pushdown, and CRC32 integrity verification.

## Capabilities

- **Dictionary + RLE String Encoding**: Deduplicates low-cardinality strings into a per-chunk dictionary and compresses ordinal runs using Run-Length Encoding (`[runLen, dictIndex]`).
- **Delta-ZigZag-VarInt Integer Encoding**: Encodes sequential/timestamp `int64` columns as first-order deltas packed with ZigZag Uvarint.
- **RowGroup Zone-Map Predicate Pushdown (`ScanWithFilter`)**: Evaluates `[MinInt, MaxInt]` and `[MinStr, MaxStr]` metadata per RowGroup before decompressing any column pages, skipping entire RowGroups that cannot match the query.
