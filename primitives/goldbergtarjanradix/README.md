# `primitives/goldbergtarjanradix` (`v0.1.0`)

Package goldbergtarjanradix implements A. V. Goldberg & R. E. Tarjan's
(Mathematics of Operations Research 15(3):430-466, 1990, "Finding minimum-cost
circulations by successive approximation") Cost-Scaling Push-Relabel &
epsilon-Optimality Node-Potential Minimum-Cost Flow / Circulation Certifier
as RawGo's 590th standalone zero-dependency primitive (590-Primitive Milestone!).

Key mathematical guarantees verified on every run:
 1. Exact Integer Cost-Scaling (c_hat = (n + 1) * c): Scaling integer arc costs by n + 1
    ensures that any 1-optimal circulation/flow has total cost >= 0 around every simple
    residual cycle (sum c_hat_p >= -|C| >= -n > -(n+1) ==> sum c >= 0), achieving exact
    minimum-cost optimality with 100% overflow-safe integer arithmetic.
 2. Complementary Slackness & Acyclic Admissible Graph: Every Refine(eps) phase maintains
    c_hat_p(v, w) = c_hat(v, w) - p(v) + p(w) >= -eps on all residual arcs (r_f(v, w) > 0),
    strictly increases p(v) by >= eps on each Relabel, and discharges all excesses e(v) == 0.
 3. Exact Bellman-Ford Successive-Shortest-Augmenting-Path Oracle Agreement: Both maximum
    routed flow and minimum total routing cost match an independent Bellman-Ford SSP oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix"
)

func main() {
	spec := goldbergtarjanradix.PresetGoldbergTarjanRadixSpec("", "standalone-showcase")
	report, err := goldbergtarjanradix.CertifyGoldbergTarjanRadix(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CostArc`** — CostArc defines a directed capacitated link with unit transit/latency cost.
- **`type CostScalePhaseTelemetry`** — CostScalePhaseTelemetry captures per-epsilon Refine phase statistics.
  - `func SolveCostScalingMinCostFlow(
	n, s, t int,
	targetFlow int64,
	arcs []CostArc,
) (routedFlow int64, minCost int64, potentials []int64, phases []CostScalePhaseTelemetry, epsAllOK bool, noNegCycleOK bool, err error)` — SolveCostScalingMinCostFlow computes a minimum-cost s-t flow of value min(maxFlow, targetFlow) (or full maxFlow when targetFlow <= 0) via Goldberg & Tarjan (1990) epsilon cost-scaling refine.
- **`type GoldbergTarjanRadixReport`** — GoldbergTarjanRadixReport summarizes a Wave 92 (590th Milestone!) Cost-Scaling certification.
  - `func CertifyGoldbergTarjanRadix(spec GoldbergTarjanRadixSpec) (*GoldbergTarjanRadixReport, error)` — CertifyGoldbergTarjanRadix executes Goldberg-Tarjan's (590th Milestone!) cost-scaling min-cost flow certifier.
- **`type GoldbergTarjanRadixSpec`** — GoldbergTarjanRadixSpec configures a Wave 92 (590th Milestone!) Cost-Scaling Min-Cost Flow audit.
  - `func PresetGoldbergTarjanRadixSpec(preset, topologyName string) GoldbergTarjanRadixSpec` — PresetGoldbergTarjanRadixSpec returns deterministic 590th-Milestone presets for Wave 92.

## Exported Functions

- `func BellmanFordMinCostFlowOracle(n, s, t int, targetFlow int64, arcs []CostArc) (flow int64, cost int64)` — BellmanFordMinCostFlowOracle computes minimum-cost s-t flow via independent Bellman-Ford successive-shortest-augmenting-path (assuming no negative cycles in G_0; if negative cycles exist in G_0, cancels them first via negative-cycle detection).

## Isolated Verification

```sh
cd primitives/goldbergtarjanradix && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
