# `primitives/fmindex` — Zero-Dependency Burrows-Wheeler Transform (`BWT`), Ferragina-Manzini (`FM-Index`) Substring Search & Myers Bit-Parallel Edit-Distance Engine

`primitives/fmindex` provides a 100% pure-Go, zero-dependency full-text substring indexing and bit-parallel approximate string matching engine combining reversible Burrows-Wheeler Transform (`BWTTransform` / `BWTInverse`), Move-to-Front (`MTF`) coding, Ferragina-Manzini `FMIndex` $O(|P|)$ backward search (`Count`, `Locate`), and Myers (1999) 64-bit bit-parallel Levenshtein edit distance (`MyersEditDistance`, `FuzzySearchMyers`).

## Highlights

- **Ferragina-Manzini `FMIndex` ($O(|P|)$ Backward Search)**: Counts and locates arbitrary mid-token substrings in $O(|P|)$ LF-mapping steps using `C[c]` and `Occ(c, k)` rank tables.
- **Reversible BWT + Move-to-Front (`BWTTransform`, `BWTInverse`, `MoveToFrontEncode`)**: Lossless block-sorting transform with $O(N)$ LF-mapping inversion.
- **Myers 64-Bit Bit-Parallel Edit Distance (`MyersEditDistance`, `FuzzySearchMyers`)**: Computes exact Levenshtein distance and approximate substring matches using 64-bit vertical delta bitvectors (`Pv`, `Mv`).
