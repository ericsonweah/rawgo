# github.com/ericsonweah/rawgo/primitives/lz77

Zero-dependency standalone Go primitive implementing **Abraham Lempel, Jacob Ziv & Terry Welch Dictionary Compression & Complexity Analysis (`LZ77` / `LZSS`, `LZW`, `LZ78`)**:

- **Bit-Packed `LZSS` with Exact Dynamic-Programming Bit-Optimal Parsing (`"optimal"`) & Greedy Hash-Chain Matching (`"greedy"`)**: Backward shortest-path DAG bit-cost minimization over all sliding-window match lengths, handling self-overlapping run copies (`offset < length`) and certifying `optimal_bits <= greedy_bits`.
- **Variable-Width (9→12 Bit) Adaptive `LZW` Codec**: Synchronized codeword width growth with `CLEAR`/`EOI` dictionary resets and exact `KwKwK` (`code == nextCode`) reconstruction.
- **`LZ78` Trie Factorization & Normalized Ziv-Lempel Complexity**: Exact incremental phrase parsing $c(n)$ and normalized information rate $c(n)\log_2(n)/n$.
