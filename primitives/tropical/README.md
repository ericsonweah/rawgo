# `github.com/ericsonweah/rawgo/primitives/tropical`

Zero-dependency Tropical Geometry & Idempotent Semiring Algebra ($\min\text{-}\plus$ and $\max\text{-}\plus$), Tropical Matrix Multiplication $A \otimes B$, Kleene Star Closure $A^* = I \oplus A \oplus A^{\otimes 2} \oplus \dots$, Karp's $O(n^3)$ Minimum/Maximum Mean Cycle Weight ($\lambda^*$) Algorithm, and Max-Plus Discrete-Event Throughput Engine.

## Highlights

- **Min-Plus $(\mathbb{R} \cup \{+\infty\}, \min, +)$ & Max-Plus $(\mathbb{R} \cup \{-\infty\}, \max, +)$ Semiring Matrix Algebra**: `MinPlusMatMul`, `MaxPlusMatMul`, and `MinPlusKleeneStar` compute idempotent semiring matrix products and all-pairs metric closures.
- **Karp's Minimum & Maximum Mean Cycle Weight ($\lambda^*$)**: `KarpMinMeanCycle` and `KarpMaxMeanCycle` compute the exact tropical spectral radius $\lambda^*$, critical cycle bottleneck period, and steady-state discrete-event throughput $1/\lambda^*$.
- **Tropical Polynomial Newton Polygon & Piecewise-Linear Roots**: `EvalTropicalPolynomial` evaluates $P(x) = \min_i (c_i + i \cdot x)$ and extracts its non-differentiable corner bend loci (tropical roots).
