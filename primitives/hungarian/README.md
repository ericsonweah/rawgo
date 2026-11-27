# `primitives/hungarian` (`v0.1.0`)

Package hungarian implements Harold W. Kuhn's (1955), James Munkres's (1957), and
Jonker-Volgenant's Exact O(n^3) Primal-Dual Minimum-Cost Bipartite Assignment Solver
with dual node potentials u_i + v_j <= C_{ij} and second-best failover sensitivity margins.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/hungarian` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/hungarian"
)

func main() {
	spec := hungarian.PresetHungarianSpec("", "standalone-showcase")
	report, err := hungarian.SolveHungarianAssignment(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HungarianReport`** — HungarianReport contains optimal primal-dual assignment cost, zero-gap proof, greedy comparison, and failover sensitivity.
  - `func SolveHungarianAssignment(spec HungarianSpec) (*HungarianReport, error)` — SolveHungarianAssignment executes exact O(n^3) Kuhn-Munkres primal-dual matching and failover sensitivity analysis.
- **`type HungarianSpec`** — HungarianSpec configures an n x n worker-to-socket minimum-cost bipartite assignment problem.
  - `func PresetHungarianSpec(preset, clusterName string) HungarianSpec` — PresetHungarianSpec returns one of three canonical 5x5 NVLink GPU worker-to-socket assignment regimes.
- **`type MatchedPairItem`** — MatchedPairItem records one optimal worker-to-socket assignment, its dual potentials, and failover cost delta.

## Isolated Verification

```sh
cd primitives/hungarian && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
