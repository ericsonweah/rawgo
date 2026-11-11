# RawGo Flagship Application: Autonomous Quantitative Hedge Fund, Mechanism Design & Causal Alpha Platform (`examples/sovereign-quant-fund`)

`examples/sovereign-quant-fund` is a 100% zero-third-party-dependency quantitative derivatives, combinatorial auction, game-theoretic execution, and causal alpha platform uniting 8 RawGo primitives:

1. **`primitives/sde`**: Closed-form Black-Scholes-Merton option pricing & Greeks (`BlackScholesAnalytical` verifying Put-Call Parity to $<10^{-12}$) and Ornstein-Uhlenbeck mean-reversion moments (`OrnsteinUhlenbeckMoments`).
2. **`primitives/mechanism`**: Truthful Vickrey-Clarke-Groves (`SolveVCGCombinatorialAuction`) with exact Clarke pivot payments, Gale-Shapley deferred-acceptance stable matching (`SolveGaleShapleyStableMatching`), and Myerson virtual-valuation optimal reserve auctions (`SolveMyersonOptimalAuction`).
3. **`primitives/gametheory`**: Hart & Mas-Colell counterfactual `SolveZeroSumRegretMatching` and support-enumeration general-sum bimatrix Nash equilibrium solver (`SolveBimatrixNashEquilibria`).
4. **`primitives/causal`**: Judea Pearl's $do$-calculus backdoor adjustment (`EstimateBackdoorATE`) resolving Simpson's Paradox (`Naive = -0.10` vs. true `CausalBackdoorATE = +0.20`).
5. **`primitives/opt`**: Kuhn-Munkres $O(N^3)$ `SolveHungarianAssignment` and Nesterov Accelerated Projected Gradient `SolveSimplexQP`.
6. **`primitives/pareto`**: Elitist multi-objective `OptimizeNSGA2` and exact 2D Lebesgue `Hypervolume2D`.
7. **`primitives/pgm`**: Exact Pearl/Zhang-Poole `QueryVariableElimination` on Bayesian Belief Networks and log-space `ViterbiDecode` on Hidden Markov Models for market regime detection.
8. **`primitives/nexosjs` (v0.2.0)**: Nested layout hierarchy (`/funds/:fundId/{derivatives-sde,mechanism-auction,causal-alpha}`) with partial leaf layout diffing.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
