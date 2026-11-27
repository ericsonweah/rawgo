# Global Supply-Chain Digital Twin, VCG Auction, Causal Do-Calculus, Pareto Routing & Operations Research Platform (`examples/sovereign-logistics-twin`)

`sovereign-logistics-twin` is Flagship Application #23 in the RawGo ecosystem, uniting **8 standalone RawGo primitives** (`primitives/mechanism`, `primitives/causal`, `primitives/pareto`, `primitives/opt`, `primitives/sim`, `primitives/pgm`, `primitives/router`, and `primitives/view`) into a zero-third-party-dependency global logistics digital twin, combinatorial freight auction, causal policy evaluator, and operations research platform.

## Capabilities Demonstrated

1. **Vickrey-Clarke-Groves (VCG) Combinatorial Freight Procurement & Gale-Shapley Terminal Matching (`primitives/mechanism`)**:
   - Computes social-welfare-maximizing carrier bundle allocations with truthful Clarke pivot payments and matches vessels to port terminals with zero blocking pairs via Gale-Shapley deferred acceptance.
2. **Judea Pearl Structural Causal Model & Backdoor Adjustment ATE (`primitives/causal`)**:
   - Verifies the backdoor criterion over a maritime routing DAG (`WeatherSeverity` confounding `PriorityReroute` and `OnTimeDelivery`) and resolves Simpson's Paradox (`NaiveDiff = -0.056` vs true causal `BackdoorATE = +0.20`).
3. **NSGA-II Non-Dominated Sorting & 2D Hypervolume Maritime Corridor Selection (`primitives/pareto`)**:
   - Ranks multi-objective shipping corridors across transit cost and carbon intensity and computes the dominated 2D hypervolume indicator.
4. **Kuhn-Munkres Hungarian Vessel-to-Berth Assignment & Simplex QP Allocation (`primitives/opt`)**:
   - Solves exact $O(N^3)$ bipartite vessel-to-berth assignment (`TotalCost = 265.0`) and quadratic port capacity allocation.
5. **Discrete-Event $M/M/c$ Container Gantry Queueing & Bayesian Disruption PGM (`primitives/sim`, `primitives/pgm`)**:
   - Computes analytical Erlang-C port gantry utilization and simulates 1,500 container vessel arrivals, while running exact Variable Elimination and HMM Viterbi decoding for typhoon congestion alerts.

## Verification

```bash
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -race -v ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go run .
```
