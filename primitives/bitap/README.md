# github.com/ericsonweah/rawgo/primitives/bitap

Zero-dependency Baeza-Yates & Gonnet / Wu-Manber (`agrep`) $O(k \lceil m/64 \rceil N)$ Bit-Parallel Approximate $k$-Edit & $k$-Mismatch Automaton and Gene Myers (1999) $O(\lceil m/64 \rceil N)$ Multi-Word Bit-Vector Levenshtein Distance & Semi-Global Search Engine.

## Capabilities

- **Wu-Manber Multi-Word Bitap Automaton**: Supports exact ($k = 0$), Hamming $k$-mismatch (`"hamming"`), and full Levenshtein $k$-edit (`"levenshtein"`) approximate pattern search over arbitrary Unicode rune strings and arbitrary pattern lengths ($m > 64$ via multi-word `uint64` bitvectors).
- **Gene Myers (1999) Bit-Vector Column-Difference Engine**: Computes exact global Levenshtein distance and full semi-global end-position edit scores in $O(\lceil m/64 \rceil N)$ time independent of error threshold $k$.
- **Dual Automaton + Wagner-Fischer Verification**: Cross-verifies Wu-Manber `agrep` bitvectors against Myers bit-parallel column scores, Wagner-Fischer dynamic programming, and explicit substring traceback alignments.
