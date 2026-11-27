# `github.com/ericsonweah/rawgo/primitives/chuliu`

Standalone zero-dependency Go primitive implementing **Yoeng-Jin Chu & Tseng-Hong Liu (1965) / Jack Edmonds (1967) Minimum-Weight Rooted Directed Spanning Arborescence** with **D.R. Fulkerson (1974) Dual Cut-Packing Strong Duality** verification.

## Highlights

- **Iterative & Nested Zero-Reduced-Cost Cycle Contraction**: Handles arbitrary positive, zero, and negative arc weights across multi-level nested directed cycles in $O(V E)$ time.
- **Fulkerson Dual Cut-Packing Certificate**: Tracks exact dual variables $y_S$ on laminar original-vertex subsets $S \subseteq V \setminus \{r\}$ and certifies both dual feasibility $\sum_{S : e \in \delta^-(S)} y_S \le w(e)$ and zero duality gap $\sum_{e \in A^*} w(e) = \sum_S y_S$.
- **Exact Brute-Force Oracle**: Built-in exhaustive rooted arborescence enumerator for small graphs ($|V| \le 7$).
