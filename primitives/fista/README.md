# `github.com/ericsonweah/rawgo/primitives/fista`

Zero-third-party-dependency **Amir Beck & Marc Teboulle (2009)** Fast Iterative Shrinkage-Thresholding (`FISTA`) $O(1/k^2)$ Nesterov-accelerated composite convex optimizer $\min_x f(x) + g(x)$ with **O'Donoghue & Candès (2015)** adaptive gradient restart, quadratic-majorant backtracking line search, and exact subdifferential KKT verification.

## Public API

- `Solve(req SolveRequest) (SolveResult, error)`
- `SolveOracle(oracle SmoothOracle, prox ProximalOperator, x0 []float64, opts OracleOptions) (SolveResult, error)`
- `BuildCorrelatedLassoFISTABenchmark() SolveRequest`
- `BuildGroupLassoAndSimplexBenchmarks() (SolveRequest, SolveRequest)`

## Supported Regularizers & Constraints (`ProxType`)

- `"l1"` — Lasso soft-thresholding $\lambda \|x\|_1$
- `"elastic_net"` — Elastic-Net $\lambda \|x\|_1 + \frac{\lambda_2}{2}\|x\|_2^2$
- `"group_l21"` — Block $\ell_{2,1}$ Group-Lasso $\lambda \sum_g \|x_{G_g}\|_2$
- `"simplex"` — Probability simplex $\Delta_n = \{x \ge 0 : \mathbf{1}^\top x = 1\}$ ($O(n \log n)$ Euclidean projection)
- `"nonneg"` — Non-negative orthant $x \ge 0$ (`NNLS`)
