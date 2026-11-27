# github.com/ericsonweah/rawgo/primitives/repair

Zero-dependency standalone Go implementation of **N. Jesper Larsson, Alistair Moffat & Kunihiko Sadakane's Linear-Time Bucket-Queue `Re-Pair` Straight-Line Program (`SLP`) Compressor & Compressed Random-Access Grammar Index** (`v0.2.0`).

## Capabilities

- **Larsson–Sadakane Linear-Time Bucket-Queue `Re-Pair` & `SLPIndex` (`BuildSLPIndex`, `BuildSLPIndexWithMaxRules`, `NewSLPIndexFromRules`)**:
  - Doubly-linked active symbol sequence + deterministic hash-indexed digram occurrence threads + bucketed priority queue (`O(N)` digram replacement on repetitive corpora such as Fibonacci strings, Thue–Morse sequences, pan-genome haplotypes, and structured JSON/SQL logs).
  - Precomputes subtree expansion lengths `Len[X]` and DAG heights for every production `X -> Left Right` with 3-color DFS cycle-free DAG verification (`VerifyDAG`, `ErrCyclicGrammar`).
  - **`ExtractSubstring(offset, length int) ([]byte, error)`**: $O(h + \text{length})$ random-access byte slice extraction directly from the compressed grammar without decompressing the full text.
  - **`ByteAt(offset int) (byte, error)`**: Zero-allocation $O(h)$ random-access single-byte lookup.
  - **`MarshalBinary() ([]byte, error)` & `UnmarshalSLPIndex([]byte) (*SLPIndex, error)`**: Self-contained deterministic binary serialization using uvarint-encoded productions, root sequence, and trailing IEEE CRC32 integrity verification.
  - **`CompressionStats() SLPCompressionStats`**: Reports `OriginalBytes`, `SerializedBytes`, `RuleCount`, `GrammarHeight`, and `CompressionRatio`.
- **Rune-Level Straight-Line Grammar & Compressed KMP Pattern Counting (`Compress`, `Grammar`, `Analyze`)**:
  - `ExtractRange(offset, length)` and `CountPattern(pattern)` in $O((|R| + |S|) \cdot |P|)$ time via KMP boundary-straddling dynamic programming without full decompression.
