# github.com/ericsonweah/rawgo/primitives/fmm

Zero-dependency standalone Go implementation of **Leslie Greengard & Vladimir Rokhlin's (1987)** 2D Adaptive Quadtree **Fast Multipole Method (`FMM`)** for $O(N)$ logarithmic/electrostatic and gravitational $N$-body evaluation $\Phi(z_i) = \operatorname{Re}\sum_{j \ne i} q_j \ln(z_i - z_j)$ and $-\nabla \Phi(z_i)$:

- **Adaptive Quadtree & Exact Pair Partition**: Subdivides multi-scale clustered plumes recursively and partitions all $N(N-1)$ ordered particle pairs disjointly into well-separated `M2L` boxes ($\max(|\Delta x|, |\Delta y|) \ge 2 s_{\max}$) and near-neighbor `P2P` leaves.
- **Complete 5-Stage Complex-Analytic Pipeline**: Executes $p$-term `P2M`, exact binomial `M2M` upward shifts, well-separated `M2L` Laurent-to-Taylor conversion, `L2L` downward shifts, and `L2P + P2P` potential & field evaluation with spectral $O((1/c)^p)$ truncation decay and Newton's Third Law conservation.
