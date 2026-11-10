# `primitives/ukkonen` — Zero-Dependency Linear-Time Suffix Trees (`Ukkonen`'s Online Algorithm), Generalized Suffix Tree Multi-Document LCS & Palindromic Tree (`Eertree`) Engine

`primitives/ukkonen` provides a 100% zero-dependency linear-time stringology, Ukkonen Suffix Tree, Generalized Suffix Tree, and Rubinchik-Shur Palindromic Tree (`Eertree`) engine for RawGo:

1. **Ukkonen's Online $O(N)$ Suffix Tree (`BuildUkkonenSuffixTree`)**:
   - Constructs a compressed suffix tree online using active-point canonical reference pairs `(activeNode, activeEdge, activeLength)` and suffix links, supporting $O(|P| + \text{occ})$ `SearchPattern`, `LongestRepeatedSubstring`, and `CountDistinctSubstrings`.
2. **Generalized Suffix Tree Multi-Document LCS (`GeneralizedLongestCommonSubstring`)**:
   - Computes the longest common substring shared across all $K \ge 2$ documents.
3. **Rubinchik-Shur Palindromic Tree / Eertree (`BuildEertree`)**:
   - Online $O(N)$ dual-root (`len = -1` and `len = 0`) palindromic automaton computing all distinct palindromic substrings, their frequencies, and the longest palindrome.
