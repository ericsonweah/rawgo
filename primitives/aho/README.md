# `primitives/aho` (`v0.2.0`) — Zero-Dependency Double-Array Compiled Aho–Corasick DFA, Streaming Scanner & Multi-Pattern Tokenization Engine

`primitives/aho` provides a 100% zero-dependency Aho–Corasick multi-pattern string matching automaton for RawGo:

1. **Compiled Flat Double-Array Aho–Corasick Automaton (`CompiledDoubleArrayAC` — `v0.2.0`)**:
   - Compiles arbitrary byte/string pattern dictionaries (`CompileDoubleArrayAC`, `CompileDoubleArrayACStrings`) into cache-contiguous Aoe (1989) Double-Array `BASE`/`CHECK`/`FAIL`/`DICT_LINK` flat state slices and a high-bit-tagged `[256]uint32` flat DFA transition table with zero pointer chasing.
   - **Zero-Allocation Scanning (`0 allocs/op`)**: `ScanCallback`, `CountAll` ($O(N)$ pre-summed state match counts), and `ContainsAny` execute with `0 allocs/op`.
   - **Non-Overlapping Lexer Tokenization**: `FindLeftmostLongestNonOverlapping` (POSIX leftmost-longest) and `FindLeftmostFirstNonOverlapping` (alternation-priority leftmost-first).
2. **Stateful Chunked & `io.Reader` Streaming Scanner (`StreamScanner` — `v0.2.0`)**:
   - `NewStreamScanner()`, `Feed(chunk, fn)`, `FeedMatches(chunk)`, `ScanReader(r, fn)`, and `FindAllReader(r)` maintain $O(1)$ automaton state across arbitrary chunk boundaries (including 1-byte chunks) with `0 allocs/op` in `Feed` and exact global `[Start, End)` byte offsets identical to full-buffer `FindAll`.
3. **High-Level Multi-Pattern Summary & Redaction (`Automaton`, `Build`, `Scan`, `ScanMultiPattern` — `v0.1.0`)**:
   - Linear-time $O(\sum |P_k|)$ trie + BFS failure-link + dictionary suffix-link construction, $O(N + Z)$ overlapping match enumeration, per-pattern frequency histograms, and longest-leftmost non-overlapping redaction.
