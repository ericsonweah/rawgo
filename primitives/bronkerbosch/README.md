# github.com/ericsonweah/rawgo/primitives/bronkerbosch

Zero-dependency standalone Go implementation of **Coen Bron & Joep Kerbosch (1973)**, **Etsuji Tomita, Akira Tanaka & Haruhisa Takahashi (2006)**, and **Eppstein-Löffler-Strash (2010)** Degeneracy-Ordered Pivoted Maximal Clique Enumeration paired with **Östergård / DSATUR Weighted-Coloring Branch-and-Bound** Maximum Cardinality & Maximum-Weight Clique Optimization:

- **Matula-Beck $O(V + E)$ Degeneracy ($k$-Core) Ordering**: Computes exact smallest-last ordering and core numbers so every outer Bron-Kerbosch call restricts candidate set $|P| \le d(G)$.
- **Tomita Pivoted Bitset Expansion**: Selects pivot $u^* \in P \cup X$ maximizing $|P \cap N(u^*)|$ over word-sliced `uint64` hardware-popcount bitsets, achieving worst-case optimal $O(d n 3^{d/3})$ time and certifying Moon-Moser $3^{n/3}$ extremal graphs ($K_{3,3,3} \implies 27$ maximal cliques).
- **Weighted-Coloring Branch-and-Bound (`MCQ` / DSATUR)**: Partitions candidate subgraphs into greedy independent color classes ordered by vertex weight to prune suboptimal branches while solving exact Maximum Cardinality ($\omega(G)$) and Maximum-Weight ($\omega_w(G)$) Cliques (and Maximum-Weight Independent Set via `ComplementEdges`).
