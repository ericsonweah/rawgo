# `github.com/ericsonweah/rawgo/primitives/chowliu`

Standalone, zero-dependency **C.K. Chow & C.N. Liu (1968) Maximum-Weight Mutual-Information Tree Structure Learner**, **Cayley $d^{d-2}$ Global Minimum KL-Divergence Verifier**, and **Judea Pearl Exact Two-Pass Tree Sum-Product & Max-Product (`MAP`) Belief Propagation** engine.

## Capabilities

- **`Learn`**: Pairwise empirical/exact mutual information $I(X_i; X_j)$, Kruskal maximum-weight spanning tree extraction, exact verification of $D_{\text{KL}}(\hat{P} \| P_T) = -H(\hat{P}) + \sum_i H(X_i) - \sum_{(u,v) \in T} I(X_u; X_v)$, exhaustive Prüfer/Cayley spanning-tree global optimality proof ($d \le 5$), and exact two-pass tree Sum-Product marginals + Max-Product MAP decoding.
