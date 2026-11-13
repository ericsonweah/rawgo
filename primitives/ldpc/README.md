# `github.com/ericsonweah/rawgo/primitives/ldpc`

Standalone zero-dependency Go primitive implementing **Robert Gallager's (1962) Low-Density Parity-Check (`LDPC`) Codes**, $\mathrm{GF}(2)$ Systematic Generator Synthesis, Tanner Bipartite Graph Girth Auditing, and Iterative Log-Likelihood Ratio (`LLR`) **Sum-Product** & **Normalized Min-Sum** Belief Propagation.

## Highlights

- **Column-Preserving $\mathrm{GF}(2)$ Systematic Generator**: Row-reduces arbitrary binary parity-check matrices $H \in \mathrm{GF}(2)^{m \times n}$ to synthesize $G \in \mathrm{GF}(2)^{k \times n}$ ($k = n - \operatorname{rank}_2(H)$) with $G H^\top \equiv 0 \pmod 2$.
- **Exact Tanner Bipartite Girth Audit**: All-sources shortest-cycle BFS certifying 4-cycle freedom (`TannerGirth >= 6`).
- **Soft-Decision Sum-Product & Normalized Min-Sum**: Box-plus $2 \operatorname{atanh}(\prod \tanh(L/2))$ and scaled Min-Sum message passing with zero-syndrome early stopping and exhaustive $2^k$ Maximum-Likelihood coset cross-verification.
