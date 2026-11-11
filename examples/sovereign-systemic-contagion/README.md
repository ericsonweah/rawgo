# Sovereign Systemic Contagion, Archimedean/Gaussian Copula Tail-Dependence, Treewidth FPT Ring-Fence & EVT Stress Lab

`examples/sovereign-systemic-contagion` is a zero-third-party-dependency flagship application uniting **7 standalone RawGo primitives** (`primitives/copula`, `primitives/monitor`, `primitives/treewidth`, `primitives/pgm`, `primitives/evt`, `primitives/router`, `primitives/view`) for macroprudential systemic-risk clearinghouse verification.

## Capabilities Demonstrated
1. **Archimedean & Gaussian Copula Tail Dependence (`primitives/copula` + `primitives/monitor`)**: Fits Gaussian, Clayton, Gumbel, and Frank copulas via Kendall's $\tau$ inversion (`FitArchimedeanAndGaussianCopulas`), quantifying upper tail dependence $\lambda_U$ and joint crisis exceedance amplification, plus real-time settlement telemetry joint SLA breach risk (`EvaluateJointMetricSLATailRisk`).
2. **Robertson-Seymour Tree Decomposition & Exact FPT Ring-Fencing (`primitives/treewidth`)**: Constructs a minimum-fill-in tree decomposition (`BuildTreeDecomposition`) of the 8-G-SIB interbank exposure network (`ValidRunningIntersection = true`, `Width = 2`) and solves exact Maximum-Weight Independent Set (`SolveExactMWISOnTreeDecomposition`) to isolate non-adjacent firewall banks holding `$433.0B` in Tier-1 capital.
3. **Moralized MRF Variable Elimination (`primitives/pgm`)**: Computes the minimum-fill-in elimination schedule (`OptimizeMoralGraphEliminationOrder`) over multi-CCP clearing factors.
4. **Peaks-Over-Threshold GPD Margin-Call Stress (`primitives/evt`)**: Estimates 99% Value-at-Risk and Expected Shortfall (`FitPeaksOverThresholdGPD`) on extreme intraday variation margin calls.

## Verification
```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
