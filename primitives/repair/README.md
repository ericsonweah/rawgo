# github.com/ericsonweah/rawgo/primitives/repair

Zero-dependency standalone Go implementation of **N. Jesper Larsson & Alistair Moffat's `Re-Pair` (1999) Recursive Digram Pairing Straight-Line Grammar (`SLG`) Compressor** & Compressed Grammar Query Engine:

- **Iterative Max-Frequency Digram Substitution**: Replaces non-overlapping occurrences of the most frequent adjacent symbol pair $(a, b)$ with fresh nonterminals $X_r \to a \, b$ until every remaining digram in the root sequence has frequency $\le 1$.
- **Compressed Random-Access Slicing (`ExtractRange`)**: Extracts arbitrary substrings `text[offset : offset+length]` in $O(\log |S| + \text{depth} + \text{length})$ time via prefix-sum binary search and length-guided DAG descent without full decompression.
- **Grammar-Space Pattern Counting (`CountPattern`)**: Counts exact substring occurrences directly on the compressed Straight-Line Grammar in $O((|R| + |S|) \cdot |P|)$ time via KMP boundary-straddling dynamic programming (`pref`/`suff` windows of width $|P|-1$).
