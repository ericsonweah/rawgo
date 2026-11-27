# github.com/ericsonweah/rawgo/primitives/cmaes

Zero-dependency standalone Go primitive implementing **Nikolaus Hansen & Andreas Ostermeier's Covariance Matrix Adaptation Evolution Strategy (`CMA-ES`)** $(\mu/\mu_W, \lambda)$ with Rank-1 + Rank-$\mu$ cumulation-path covariance updates, Cumulative Step-Size Adaptation (`CSA`), antithetic mirrored sampling, `IPOP` population-doubling restarts, box constraints, and cyclic-Jacobi SPD eigen-metric conditioning verification.

## Public API

- `Minimize(req MinimizeRequest) (MinimizeResult, error)`
- `MinimizeFunc(fn ObjectiveFunc, req MinimizeRequest) (MinimizeResult, error)`
- `BuildRotatedRosenbrockCMAESBenchmark() MinimizeRequest`
- `BuildRotatedEllipsoidMetricBenchmark() MinimizeRequest`
- `BuildMultimodalRastriginIPOPBenchmark() MinimizeRequest`
