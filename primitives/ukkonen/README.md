# `primitives/ukkonen` (`v0.2.0`) — Zero-Dependency Online Streaming Ukkonen Suffix Tree, Multi-Document Generalized Suffix Tree & Palindromic Tree (`Eertree`) Engine

`primitives/ukkonen` provides a 100% zero-dependency linear-time stringology, streaming Ukkonen Suffix Tree, Generalized Suffix Tree, and Rubinchik-Shur Palindromic Tree (`Eertree`) engine for RawGo:

1. **Online Streaming $O(N)$ Ukkonen Suffix Tree (`OnlineSuffixTree` — `v0.2.0`)**:
   - Incremental phase-by-phase streaming suffix tree (`NewOnlineSuffixTree`, `ExtendByte(b)`, `ExtendBytes(p)`) maintaining open leaf edges (`end = -1`), active-point canonical reference pairs, and suffix links without requiring a terminal sentinel.
   - Supports $O(|P|)$ `Contains`, $O(|P| + \text{occ})$ `FindAllOccurrences` & zero-allocation `CountOccurrences` (exact implicit-suffix witness periodicity projection when `remainder > 0`), `LongestRepeatedSubstring`, and $O(|V|)$ zero-allocation `DistinctSubstringCount` computed by summing edge lengths without enumerating substrings.
2. **Multi-Document Generalized Suffix Tree (`GeneralizedSuffixTree` — `v0.2.0`)**:
   - Indexes $D \ge 2$ arbitrary binary/string documents (`BuildGeneralizedSuffixTree`, `BuildGeneralizedSuffixTreeStrings`) over unique integer sentinels (`256 + d`) with bottom-up multi-word `[]uint64` document-bitset propagation ($D > 64$ supported natively).
   - Provides `LongestCommonSubstringK(minDocs)` (longest substring occurring in $\ge \text{minDocs}$ distinct documents), `DocumentFrequency(pattern)` (exact document count & sorted IDs), and `MaximalRepeats(minLen)` (Gusfield left- and right-maximal repeats in $O(|V|)$ time).
3. **Static Ukkonen Suffix Tree & Multi-Document LCS (`BuildUkkonenSuffixTree`, `GeneralizedLongestCommonSubstring` — `v0.1.0`)**:
   - Compressed suffix tree with `SearchPattern`, `LongestRepeatedSubstring`, `CountDistinctSubstrings`, and all-document LCS.
4. **Rubinchik-Shur Palindromic Tree / Eertree (`BuildEertree` — `v0.1.0`)**:
   - Online $O(N)$ dual-root (`len = -1` and `len = 0`) palindromic automaton computing all distinct palindromic substrings, their frequencies, and the longest palindrome.
