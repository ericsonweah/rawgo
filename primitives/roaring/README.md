# `primitives/roaring` (`v0.2.0`) — Zero-Dependency 32/64-Bit Compressed Roaring Bitmaps, Zero-Alloc Set Estimators & Faceted Inverted Index

`github.com/ericsonweah/rawgo/primitives/roaring` (`Version = "v0.2.0"`) provides a 100% zero-third-party-dependency, zero-sibling-import 3-container Roaring Bitmap engine (`ArrayContainer`, `BitsetContainer` `[1024]uint64`, and `RunContainer` RLE intervals), a full 64-bit `Roaring64Bitmap` engine, zero-allocation container-direct cardinality & Jaccard estimators, deterministic container-directory `MarshalBinary` / `UnmarshalBinary` codecs, quasi-succinct Elias-Fano snapshots, and a multi-attribute `FacetIndex`.

## Capabilities (`v0.2.0`)

- **64-Bit `Roaring64Bitmap` (`roaring64_and_setops.go`)**:
  - Partitions `uint64` elements by upper 32-bit key into a strictly sorted bucket directory of 32-bit `Bitmap` instances (`NewRoaring64Bitmap`, `New64`, `Of64`).
  - Full set & rank/select API: `Add`, chunk-aware RLE `AddRange`, `Remove`, `Contains`, `Cardinality`, `Minimum`, `Maximum`, `Rank`, `Select`, `And`, `Or`, `Xor`, `AndNot`, and streaming `Iterator()` (`HasNext` / `Next`) + `ToSlice()`.
- **Zero-Allocation Cardinality & Similarity Estimators**:
  - `AndCardinality(a, b *Bitmap) int`, `OrCardinality(a, b *Bitmap) int`, `JaccardIndex(a, b *Bitmap) float64` and 64-bit `(*Roaring64Bitmap).AndCardinality`, `OrCardinality`, `JaccardIndex` (`AndCardinality64`, `OrCardinality64`, `JaccardIndex64`) compute exact intersection/union sizes directly over all 9 `Array`/`Bitset`/`Run` container pair combinations with **`0 B/op` and `0 allocs/op`**.
- **Deterministic Portable Binary Codec (`MarshalBinary` / `UnmarshalBinary`)**:
  - Native container-directory wire format (`RGRB32\x02\x00` and `RGRB64\x02\x00`) preserving compact RLE runs, sorted arrays, and 8KB bitsets without expanding runs into raw integer lists, with strict header magic, directory monotonicity, and payload bounds validation.
- **32-Bit Roaring `Bitmap`, Elias-Fano & `FacetIndex` (`v0.1.0` compatible)**:
  - Complete compatibility with `New`, `Of`, `And`, `Or`, `Xor`, `AndNot`, `EncodeBinary`/`DecodeBinary`, `CompactToEliasFano`, and `FacetIndex`.

## Representative Benchmarks (`v0.2.0`, `darwin/amd64`, Go `1.27.4`)

| Benchmark | Latency (`ns/op`) | Memory (`B/op`) | Allocs (`allocs/op`) |
|---|---:|---:|---:|
| `BenchmarkRoaring64ZeroAllocCardinality-16` | `1,655` | `0` | `0` |
| `BenchmarkRoaring64MarshalRoundTrip-16` | `9,308` | `27,928` | `21` |
