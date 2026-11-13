# `primitives/succinct` — Zero-Dependency Succinct Data Structures: Elias-Fano Monotone Bitvectors, Jacobson/Clark $O(1)$ `Rank`/`Select` Bitmaps, LOUDS Succinct Trees & Wavelet Trees

`github.com/ericsonweah/rawgo/primitives/succinct` provides a 100% zero-dependency succinct and quasi-succinct data structures library:

- **Jacobson/Clark $O(1)$ `RankBitVector`**:
  - 64-bit word-packed bitvector with precomputed cumulative popcount directory supporting $O(1)$ `Rank1(pos)` / `Rank0(pos)` and `Select1(k)` / `Select0(k)` via `math/bits.OnesCount64`.
- **Elias-Fano Quasi-Succinct Monotone Sequence (`EliasFano`, `EncodeEliasFano`)**:
  - Splits $n$ sorted integers in $[0, U)$ into a compact lower-bit array ($l = \max(0, \lfloor \log_2(U/n) \rfloor)$ bits per element) and a unary upper-bit `RankBitVector` ($\le 2 + \lceil \log_2(U/n) \rceil$ bits per element), supporting `Get(i)` and `NextGEQ(target)`.
- **LOUDS (Level-Order Unary Degree Sequence) Succinct Tree (`LOUDSTree`, `BuildLOUDSTree`)**:
  - Encodes an arbitrary $N$-node rooted ordered tree in $2N+1$ bits without pointers, supporting `Degree`, `FirstChild`, `Parent`, and `Children` via `Rank1`/`Select0`/`Select1`.
- **Succinct Wavelet Tree (`WaveletTree`, `BuildWaveletTree`)**:
  - Hierarchical bitvector tree over integer sequences supporting $O(\log \Sigma)$ `Access(i)`, `Rank(symbol, pos)`, `Select(symbol, k)`, and `RangeQuantile(l, r, k)` ($k$-th smallest element in $S[l..r)$).
