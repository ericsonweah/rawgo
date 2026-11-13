# `github.com/ericsonweah/rawgo/primitives/karger`

Zero-dependency **David Karger Randomized Contraction & Karger-Stein $O(N^2 \log^3 N)$ Recursive Global Minimum Cut, High-Probability Cut Amplification & Deterministic Stoer-Wagner/Cut-Capacity Cross-Verifier** primitive for the RawGo ecosystem.

## Mathematical & Algorithmic Foundations

1. **Edge-Capacity-Proportional Randomized Contraction (Karger 1993)**:
   - Repeatedly samples an undirected edge $\{u, v\}$ with probability $w(u, v) / W$ in $O(V)$ time per step via two-stage degree-weighted active supernode selection, contracting $u$ and $v$ and eliminating self-loops until $k$ supernodes remain.
   - Contracting from $n$ down to $t$ supernodes preserves any fixed global minimum cut with probability at least $\binom{t}{2} / \binom{n}{2} = \frac{t(t-1)}{n(n-1)}$.
2. **Karger-Stein Recursive Contraction Tree (Karger & Stein, *JACM* 1996)**:
   - For $n > 6$ active supernodes, branches twice independently down to threshold $t = \lceil 1 + n / \sqrt{2} \rceil$ (where survival probability per branch is $\ge \frac{1}{2}$), recursing on both contracted graphs to achieve $\Omega(1 / \log N)$ single-tree success probability in $O(N^2 \log N)$ work, and $1 - N^{-c}$ high-probability amplification across $O(\log^2 N)$ outer trees.
3. **Deterministic Stoer-Wagner $O(V^3)$ & Cut-Capacity Cross-Verifier**:
   - Independently computes the exact deterministic Maximum Adjacency Search (`MAS`) global minimum cut and verifies partition validity, direct cut-edge capacity sum, degree upper bound $\lambda(G) \le \min_v \deg_w(v)$, and Stoer-Wagner agreement.
