# `primitives/broyden` — Broyden Rank-1 Quasi-Newton & Anderson Acceleration (`AA(m)`)

Zero-dependency standalone Go primitive implementing:
- **Good & Bad Broyden Rank-1 Quasi-Newton** (`SolveNonlinearSystem`) with $O(n^2)$ Sherman-Morrison / inverse-secant updates, Armijo merit backtracking, and per-step $\|H_{k+1} y_k - s_k\|_2$ verification.
- **Walker-Ni Type-II Anderson Acceleration `AA(m)`** (`SolveAndersonFixedPoint`) with Householder QR residual projection.
- Canonical 1965 Broyden tridiagonal nonlinear BVP and Chandrasekhar radiative-transfer $H$-equation benchmarks.
