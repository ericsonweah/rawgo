# `github.com/ericsonweah/rawgo/primitives/mincostflow` (`v0.2.0`)

Zero-third-party-dependency Minimum-Cost Maximum Flow, Strongly-Feasible Spanning-Tree Network Simplex, Goldberg–Tarjan Cost-Scaling Push-Relabel Circulation, and Multilateral Intraday Liquidity & Collateral Netting primitive for Go (`v0.2.0`).

## Capabilities

1. **Successive Shortest Path Minimum-Cost Maximum Flow** (`mincostflow.go`):
   - `SolveMinCostMaxFlow`: Bellman-Ford initial Johnson node potentials $\pi(v)$ + Dijkstra non-negative reduced-cost augmentation $c_\pi(u,v) = c(u,v) + \pi(u) - \pi(v)$, verifying flow conservation and complementary slackness.
2. **Cunningham Strongly-Feasible Spanning-Tree Network Simplex** (`network_simplex.go`):
   - `SolveNetworkSimplexCirculation`: Solves general minimum-cost circulation with lower/upper bounds, multi-source/sink supplies, and signed (possibly negative) arc costs with zero-duality-gap certificates.
3. **Goldberg–Tarjan Cost-Scaling Push-Relabel Minimum-Cost Circulation** (`cost_scaling_and_multilateral_netting.go` — `v0.2.0`):
   - `SolveCostScalingCirculation` (`CostScalingArc`, `CostScalingConfig`, `CostScalingReport`): Scales integer arc costs by $N+1$ (`int64`), iteratively reduces $\varepsilon \leftarrow \max(\lfloor \varepsilon / \alpha \rfloor, 1)$ down to $\varepsilon = 0$ (`< 1/(N+1)`), maintains $\varepsilon$-optimality on residual arcs via admissible Push/Relabel updates, extracts exact unscaled integer node potentials $\pi_i$, and verifies flow conservation, complementary slackness ($c_{uv}^\pi \ge 0$ on every positive-capacity residual arc), and strong LP duality.
4. **Multilateral Intraday Liquidity & Collateral Netting Optimizer** (`cost_scaling_and_multilateral_netting.go` — `v0.2.0`):
   - `OptimizeMultilateralNettingFlow` (`NettingObligation`, `CreditLineCorridor`, `MultilateralNettingPlan`): Formulates gross bilateral obligations, central RTGS Nostro liquidity funding costs, and bounded bilateral credit-line/collateral capacities as a pure minimum-cost circulation network, returning gross-to-net liquidity compression (`CompressionBps`), extinguished cycles (`ExtinguishedCycles`), surviving net settlement transfers (`SurvivingTransfers`), and exact funding cost saved in integer minor units (`FundingCostSavedMinor`).

## Standalone Verification

```bash
cd primitives/mincostflow
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -count=1 ./...
CGO_ENABLED=1 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -race -count=1 ./...
CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -run=^$ -bench=^BenchmarkSolveCostScalingCirculation$ -count=3 -benchmem .
```
