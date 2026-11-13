# `github.com/ericsonweah/rawgo/primitives/csa`

Zero-dependency Compressed Suffix Array (`CSA`), Grossi-Vitter $\Psi$-Function, Kasai $O(N)$ Longest Common Prefix (`LCP`), and Maximal Exact Match (`MEM`) Aligner:
- **Grossi-Vitter Compressed Suffix Array (`BuildCSA`)**: Suffix Array sampling with $\Psi(i) = \text{ISA}[(\text{SA}[i]+1) \bmod n]$ rank-walk reconstruction (`LookupSA`).
- **Kasai $O(N)$ LCP Array & RMQ Queries (`KasaiLCP`, `LongestCommonExtension`, `LongestRepeatedSubstring`)**: Linear-time LCP construction and arbitrary suffix pair LCE queries.
- **Maximal Exact Match (`MEM`) Aligner (`FindMaximalExactMatches`)**: Discovers all left- and right-maximal exact seeds between reference and query sequences.
