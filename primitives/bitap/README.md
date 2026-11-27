# `github.com/ericsonweah/rawgo/primitives/bitap` (`v0.2.0`)

Zero-dependency Baeza-Yates & Gonnet / Wu–Manber (`agrep`) $O(k \lceil m/64 \rceil N)$ Bit-Parallel Approximate $k$-Edit, Damerau-Transposition & Wildcard/Character-Class Automaton (`WuManberBitap`) and Gene Myers (1999) $O(\lceil m/64 \rceil N)$ Multi-Word Bit-Vector Levenshtein Distance & Semi-Global Search Engine.

## Capabilities

- **Compiled `WuManberBitap` Matcher (`v0.2.0`)**:
  - `CompileWuManberBitap`, `CompileDamerauBitap`, `CompileWildcardBitap`, and `CompileWuManberBitapWithOptions` compile patterns into either a fast single-word `uint64` Shift-And state ($m \le 63$) or a flat multi-word `[]uint64` state ($m > 63$) for arbitrary pattern lengths.
  - Supports exact ($k = 0$), Levenshtein $k$-edit ($k \ge 1$: insertions, deletions, substitutions), and Damerau-Levenshtein adjacent transpositions (`Transposition: true`), returning `[]ApproxMatch` (`StartIndex`, `EndIndex`, `EditDistance`, `MatchedText`) verified against an exact Wagner–Fischer / Damerau-OSA dynamic programming oracle.
  - **Wildcard & Character-Class Bitap**: Supports `?` single-byte wildcards, `[a-z]` / `[^0-9]` positive & negated character classes, `\` escapes, and case-insensitive ASCII folding at **`0 allocs/op`** for `ContainsApprox`, `ContainsApproxBytes`, `ScanApproxCallback`, and `ScanApproxBytesCallback`.
- **Gene Myers (1999) Bit-Vector Column-Difference Engine (`v0.1.0`)**:
  - Computes exact global Levenshtein distance (`MyersEditDistance`) and full semi-global end-position edit scores (`MyersSemiGlobalScores`) in $O(\lceil m/64 \rceil N)$ time independent of error threshold $k$.
- **Dual Automaton + Wagner–Fischer Verification (`Search` — `v0.1.0`)**:
  - Cross-verifies Wu–Manber `agrep` bitvectors against Myers bit-parallel column scores, Hamming $k$-mismatch mode, and Wagner–Fischer dynamic programming.
