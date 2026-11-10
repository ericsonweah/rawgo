# `primitives/aho` — Zero-Dependency Aho-Corasick Multi-Pattern Automaton, BFS Failure Links & Dictionary Suffix Links

`primitives/aho` provides a 100% zero-dependency Aho-Corasick multi-pattern string matching automaton with linear-time $O(\sum |P_k|)$ trie + BFS failure-link + dictionary suffix-link construction, $O(N + Z)$ overlapping match enumeration, per-pattern frequency histograms, and longest-leftmost non-overlapping redaction.
