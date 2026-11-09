# `primitives/cdc` — Zero-Dependency Content-Defined Chunking (FastCDC / Gear Rolling Hash) & Delta-Compression Deduplication Engine

`primitives/cdc` provides a 100% pure-Go, zero-dependency Content-Defined Chunking (`FastCDC`) and binary delta-compression engine using a 64-bit Gear rolling hash with normalized two-mask cut-point detection (`MaskS` / `MaskL`), a content-addressable deduplication store, and rsync/zstd-style binary delta patching (`BuildDeltaPatch` / `ApplyDeltaPatch`).

## Highlights

- **Normalized FastCDC (`Chunker.Split`)**: 64-bit Gear rolling hash (`fp = (fp << 1) + gearTable[b]`) with normalized small/large masks (`MaskS`, `MaskL`) that resist boundary-shift cascades when bytes are inserted or deleted in the middle of a stream.
- **Content-Addressable Deduplication (`DedupStore`)**: Deduplicates versioned blobs, tarballs, and asset bundles across shared content-defined chunks while tracking logical vs. physical byte savings.
- **Binary Delta Compression (`BuildDeltaPatch`, `ApplyDeltaPatch`)**: Emits compact `COPY_CHUNK` + `LITERAL_CHUNK` delta patches between base and target payloads with cryptographic SHA-256 verification.
