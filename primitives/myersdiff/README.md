# `github.com/ericsonweah/rawgo/primitives/myersdiff`

Zero-dependency standalone Go primitive implementing **Eugene W. Myers' (1986) $O(N D)$ Greedy & Linear-Space Middle-Snake Divide-and-Conquer Shortest Edit Script (`SES`) / Longest Common Subsequence (`LCS`)**, **Bram Cohen Patience Structural Anchor Diff**, and **Unified Patch (`@@ -a,b +c,d @@`) Lossless Bidirectional Apply/Reverse Verification**.

## Capabilities

- **Linear-Space Myers Divide-and-Conquer (`DiffLines`, `DiffMyersLinearSpace`)**: Bidirectional forward/backward $D$-path middle-snake splitting achieving exact minimal edit distance $D = N + M - 2 L$ in $O(N + M)$ working frontier memory.
- **Patience Diff (`DiffPatience`)**: Identifies unique anchor lines in both revisions via $O(U \log U)$ patience-sorting Longest Increasing Subsequence (`LIS`) piles before recursing with linear-space Myers diff between structural anchors.
- **Unified Diff & Bidirectional Patch Engine (`FormatUnifiedDiff`, `ApplyUnifiedDiff`, `ApplyEditScript`, `ReverseEditScript`)**: Generates standard Git/POSIX unified diffs with configurable context lines and verifies lossless forward and reverse reconstruction.
