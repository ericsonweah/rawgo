# Flagship #35 — Sovereign Actuarial Reinsurance, Extreme Value Tail-Risk (GPD/GEV/Hill), Cooperative Shapley Syndicate Attribution & Ganter FCA Underwriting Lattice (`examples/sovereign-reinsurance-risk`)

A 100% zero-third-party-dependency actuarial catastrophe reinsurance, tail-risk, cooperative game-theoretic syndicate attribution, and Formal Concept Analysis (FCA) underwriting platform:

- **Extreme Value Theory (`primitives/evt`, `primitives/monitor`)**: Fits Pickands-Balkema-de Haan Peaks-Over-Threshold Generalized Pareto Distributions (`FitPeaksOverThresholdGPD`) via Hosking-Wallis Probability-Weighted Moments to compute 99.5% Value-at-Risk ($\mathrm{VaR}_{0.995}$) and Expected Shortfall ($\mathrm{ES}_{0.995}$ / CVaR), estimates Hill's heavy-tail index (`EstimateHillTailIndex`), computes 100-year catastrophe return levels via Fisher-Tippett-Gnedenko Block-Maxima GEV (`FitGEVBlockMaxima`), and audits pricing engine tail latency via `EvaluateTailLatencyEVTSLO`.
- **Cooperative Game Theory & Bondareva-Shapley Core (`primitives/shapley`, `primitives/analytics`)**: Allocates diversification capital relief across multi-region reinsurance syndicates via exact $O(n 2^n)$ Shapley values (`ComputeShapleyValues`), proves Core coalition stability (`VerifyCoreAllocation`), computes Banzhaf & Shapley-Shubik treaty voting power (`ComputeWeightedVotingPower`), and verifies `ComputeMultiTouchShapleyAttribution`.
- **Formal Concept Analysis & RBAC Role Mining (`primitives/fca`, `primitives/access`)**: Executes Ganter's Next-Closure algorithm (`ComputeConceptLattice`) over treaty peril-coverage matrices, extracts canonical attribute implications (`ExtractImplications`), and discovers closed least-privilege RBAC underwriter roles (`MineRBACRoleConcepts`).

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
