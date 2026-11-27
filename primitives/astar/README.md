# `primitives/astar` (`v0.1.0`)

Package astar implements Hart-Nilsson-Raphael A* best-first shortest-path
failover synthesis f(n) = g(n) + h(n), exact reverse-Dijkstra admissibility
auditing h(u) <= d*(u, t), monotone triangle-consistency verification
h(u) <= w(u, v) + h(v), and frontier-pruning certification using only the Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/astar` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/astar"
)

func main() {
	spec := astar.PresetAStarSpec("", "standalone-showcase")
	report, err := astar.PlanAStarFailover(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AStarDirectedEdge`** — AStarDirectedEdge models a directed failover link (u -> v) with positive latency w(u, v) > 0.
- **`type AStarNodeAuditItem`** — AStarNodeAuditItem summarizes one node's settled g(u), h(u), f(u), and exact d*(u, t).
- **`type AStarNodeHeuristic`** — AStarNodeHeuristic pairs a backbone node with its estimated lower-bound latency h(u) to target.
- **`type AStarReport`** — AStarReport holds the synthesized failover path, consistency/admissibility proofs, and pruning metrics.
  - `func PlanAStarFailover(spec AStarSpec) (*AStarReport, error)` — PlanAStarFailover executes A* search alongside reverse-Dijkstra admissibility & consistency audits.
- **`type AStarSpec`** — AStarSpec configures an A* failover path planning and heuristic consistency audit.
  - `func PresetAStarSpec(preset, plannerName string) AStarSpec` — PresetAStarSpec returns one of three canonical multi-region A* failover presets.

## Isolated Verification

```sh
cd primitives/astar && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
