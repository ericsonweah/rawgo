# `primitives/succinct` (`v0.2.0`) — Zero-Dependency Succinct Data Structures: Inventory-Accelerated $O(1)$ `CompactRankSelect`, $2n$-Bit Balanced-Parentheses `SuccinctRMQ`, Full `LOUDSNavigator`, Elias-Fano, Wavelet Trees & Re-Pair SLG

`github.com/ericsonweah/rawgo/primitives/succinct` (`Version = "v0.2.0"`) provides a 100% zero-dependency succinct and quasi-succinct data structures library:

## `v0.2.0` Highlights

- **Inventory-Accelerated Constant-Time `CompactRankSelect` (`NewCompactRankSelect`, `SelectInWord64`)**:
  - 512-bit superblock + packed 9-bit relative sub-block headers (`math/bits.OnesCount64`) for $O(1)$ `Rank1(pos)` / `Rank0(pos)` (`25%` rank directory overhead), paired with sampled dense/sparse select inventories and Vigna SWAR broadword `SelectInWord64` for $O(1)$ `Select1(k)` / `Select0(k)` across sparse, dense, and clustered bit distributions (`0 allocs/op`, `ByteSize()`).
- **$2n$-Bit Balanced-Parentheses Cartesian-Tree Range Minimum Query (`SuccinctRMQ`, `BuildSuccinctRMQ`)**:
  - Encodes any `[]int64` sequence via monotonic-stack Cartesian-tree balanced parentheses (`2n` bits + word/superblock min-excess sparse summary) answering `RangeMinIndex(l, r)` in $O(1)$ time with `0 allocs/op` **without storing the original `[]int64` slice**, alongside balanced-parentheses primitives `Excess`, `FindClose`, `FindOpen`, and `Enclose`.
- **Full `LOUDSNavigator` over $2n+1$ Bitvectors (`BuildLOUDSNavigator`)**:
  - Complete ordinal/cardinal tree navigation (`Parent`, `FirstChild`, `LastChild`, `NextSibling`, `ChildRank`, `Degree`, `SubtreeSize`, and BFS-monotonicity `LCA` in `0 allocs/op`) backed by `CompactRankSelect`.

## Core Capabilities (`v0.1.0`+)

- **Jacobson/Clark $O(1)$ `RankBitVector`**:
  - 64-bit word-packed bitvector with precomputed cumulative popcount directory supporting $O(1)$ `Rank1(pos)` / `Rank0(pos)` and `Select1(k)` / `Select0(k)`.
- **Elias-Fano Quasi-Succinct Monotone Sequence (`EliasFano`, `EncodeEliasFano`)**:
  - Splits $n$ sorted integers in $[0, U)$ into a compact lower-bit array ($l = \max(0, \lfloor \log_2(U/n) \rfloor)$ bits per element) and a unary upper-bit `RankBitVector`, supporting `Get(i)` and `NextGEQ(target)`.
- **LOUDS Succinct Tree (`LOUDSTree`, `BuildLOUDSTree`)**, **Wavelet Tree (`WaveletTree`, `BuildWaveletTree`)**, and **Larsson-Moffat Re-Pair Straight-Line Grammar (`RePairSLG`, `BuildRePairGrammar`)**.
