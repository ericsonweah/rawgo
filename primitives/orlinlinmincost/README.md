# `primitives/orlinlinmincost` (`v0.1.0`)

Package orlinlinmincost implements James B. Orlin's (Operations Research
41(2):338-350, 1993 — "A Faster Strongly Polynomial Minimum Cost Flow
Algorithm") Strongly Polynomial Capacity-Scaling & Abundant-Arc Contraction
Minimum-Cost Flow Certifier as RawGo's 594th standalone zero-dependency
primitive.

Given a directed capacitated network G=(V,E) with supplies b_v (sum b_v = 0),
capacities u_e >= 0, and transit costs c_e, Orlin's capacity-scaling solver
maintains reduced-cost nonnegativity c^pi(i,j) = c(i,j) + pi[i] - pi[j] >= 0
on every Delta-residual arc, augments flow along nonnegative Dijkstra shortest
paths in the Delta-residual network, identifies abundant arcs carrying flow
>= 4*n*Delta in the split-node uncapacitated representation (recording their
contraction forest via Disjoint-Set Union), and certifies complementary
slackness and exact agreement with an independent Bellman-Ford SSP oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/orlinlinmincost` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
)

func main() {
	spec := orlinlinmincost.PresetOrlinLinMinCostSpec("", "standalone-showcase")
	report, err := orlinlinmincost.CertifyOrlinLinMinCost(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ArcFlowAudit`** — ArcFlowAudit reports certified primal flow, reduced cost, and abundant-arc status per edge.
- **`type ArcSpec`** — ArcSpec defines one directed capacitated transit edge.
- **`type OrlinLinMinCostReport`** — OrlinLinMinCostReport summarizes a strongly polynomial Orlin (1993) min-cost flow certification.
  - `func CertifyOrlinLinMinCost(spec OrlinLinMinCostSpec) (*OrlinLinMinCostReport, error)` — CertifyOrlinLinMinCost runs Orlin's strongly polynomial capacity-scaling & abundant-arc solver, verifies flow conservation, complementary slackness, and Bellman-Ford SSP oracle equality.
- **`type OrlinLinMinCostSpec`** — OrlinLinMinCostSpec configures a multi-region strongly polynomial min-cost flow run.
  - `func PresetOrlinLinMinCostSpec(preset, topologyName string) OrlinLinMinCostSpec` — PresetOrlinLinMinCostSpec returns deterministic presets ("orlin_strongly_poly_optimal", "orlin_backbone_tariff_warn", "orlin_trunk_congestion_breach").

## Exported Functions

- `func SolveBellmanFordSSPOracle(n int, supplies []int64, arcs []ArcSpec) (int64, error)` — SolveBellmanFordSSPOracle computes exact minimum-cost flow via independent Bellman-Ford SSP.
- `func SolveOrlinCapacityScaling(n int, supplies []int64, arcs []ArcSpec) (
	flows []int64, potentials []int64, totalCost int64, phases int, augs int, abundant []bool, supernodes int, err error,
)` — SolveOrlinCapacityScaling executes Orlin's capacity-scaling min-cost flow with abundant-arc detection.

## Isolated Verification

```sh
cd primitives/orlinlinmincost && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
