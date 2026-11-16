# `primitives/benders` — Two-Stage Stochastic L-Shaped Benders Decomposition, Farkas Dual-Ray Feasibility Cuts, Magnanti–Wong Pareto Cut Strengthening & Treasury Collateral Pre-Positioning (`v0.2.0`)

`github.com/ericsonweah/rawgo/primitives/benders` is a zero-third-party-dependency Go implementation of **Jacques F. Benders Decomposition** (1962), **Van Slyke & Wets Stochastic L-Shaped Decomposition** (1969), and **Magnanti–Wong Core-Point Pareto-Optimal Cut Strengthening** (1981) for Two-Stage Stochastic Linear and Mixed-Integer Linear Programs (`LP` / `MILP`).

## Capabilities

1. **Two-Stage Stochastic L-Shaped Multi-Cut & Single-Cut Benders Decomposition** (`stochastic_lshaped_and_magnanti_wong.go` — `StochasticBendersProblem`, `StochasticScenario`, `BendersConfig`, `StochasticBendersResult`, `SolveTwoStageStochasticBenders`):
   - Solves first-stage master decisions $\min_{x \in \mathcal{X}} c^\top x + \sum_{s=1}^S p_s \theta_s$ (`CutModeMulti`) or aggregated epigraph $\min_{x \in \mathcal{X}} c^\top x + \theta$ (`CutModeSingle`) with second-stage scenario recourse subproblems $\min_{y_s \ge 0} q_s^\top y_s \text{ s.t. } W_s y_s = h_s - T_s x$ (supporting shared fixed recourse `FixedRecourseW`, per-scenario $W_s$, continuous or mixed-integer master variables, and equality or mixed constraint senses).
   - Emits exact bounded **Farkas Dual-Ray Feasibility Cuts** $(T_s^\top \hat{\pi})^\top x \ge h_s^\top \hat{\pi}$ whenever a scenario recourse subproblem is infeasible, plus dual-extreme-point **Optimality Cuts** $\theta_s + (T_s^\top \hat{\pi})^\top x \ge h_s^\top \hat{\pi}$ with optional monolithic extensive-form cross-verification (`VerifyExtensiveForm`).
2. **Magnanti–Wong Pareto-Optimal Cut Strengthening** (`GenerateMagnantiWongCut`):
   - Given a relative-interior core point $x^0 \in \operatorname{ri}(\mathcal{X})$ (user-supplied or computed via scale-normalized Chebyshev center LP) and primal-degenerate scenario subproblems, solves the auxiliary Magnanti–Wong LP $\max_{\pi \in \Pi_s^*(\hat{x})} (h_s - T_s x^0)^\top \pi$ over the optimal dual face $\Pi_s^*(\hat{x}) = \{\pi : W_s^\top \pi \le q_s,\; (h_s - T_s \hat{x})^\top \pi = Q_s(\hat{x})\}$ to emit Pareto-undominated optimality cuts, converging in measurably fewer master iterations than classical extreme-point cuts (`7` iterations / `18` cuts vs. `20` iterations / `57` cuts on the canonical 9-facility 8-zone stochastic UFLP).
3. **Multi-Currency Treasury Collateral & Credit-Line Pre-Positioning** (`OptimizeStochasticCollateralAllocation`):
   - Formulates and solves two-stage multi-currency HQLA/cash collateral and committed repo/credit-line pre-positioning across stressed FX, valuation-haircut, ISDA cross-currency haircut, and emergency liquidity scenarios with verified primal-dual optimality gap $< 10^{-8}$.
4. **Inequality-Form Benders Engine & Facility / Grid Benchmarks** (`benders.go` — `Solve`, `SolveRequest`, `SolveResult`, `BuildStochasticCapacitatedFacilityBenchmark`, `BuildMultiScenarioGridDispatchBendersBenchmark`):
   - Preserves full `v0.1.0` compatibility for $W_s y \ge H_s - T_s x$ inequality-form stochastic MILP/LP benchmarks.

## Standalone Verification

```bash
cd primitives/benders
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=. -benchmem -count=3 ./...
```
