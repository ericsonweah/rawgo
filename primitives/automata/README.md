# github.com/ericsonweah/rawgo/primitives/automata

Zero-dependency Aho-Corasick multi-pattern failure automaton and Blumer $O(N)$ Suffix Automaton (`SAM`) for distinct substring counting and $O(|S|)$ Longest Common Substring search.

## Capabilities
- Single-pass multi-pattern `AhoCorasick` (`BuildAhoCorasick`, `Scan`) with BFS failure links and dictionary output links
- Online $O(N)$ `SuffixAutomaton` (`BuildSuffixAutomaton`, `Contains`, `CountDistinctSubstrings`, `LongestCommonSubstring`)
