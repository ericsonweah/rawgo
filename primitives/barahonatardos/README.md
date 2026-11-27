# `primitives/barahonatardos` (`v0.1.0`)

Package barahonatardos implements Francisco Barahona and Eva Tardos's
("Note on Weintraub's Minimum-Cost Circulation Algorithm", Combinatorica 9(1):45-51, 1989)
Delta-scaled node-disjoint negative-cost residual cycle-canceling minimum-cost flow
solver and Bellman-Ford dual complementary-slackness certifier (610th standalone RawGo primitive).

Starting from an initial primal-feasible s-t flow f of value RequiredFlow, each scaling
phase Delta = 2^floor(log2(U_max)) .. 1 extracts maximal collections C = {C_1, ..., C_r}
of pairwise vertex-disjoint negative-cost directed cycles in the Delta-residual network
G_f(Delta) = { e in G_f : r_f(e) >= Delta } greedily ordered by most-negative cycle cost,
augmenting every cycle in C simultaneously while preserving primal conservation at every step.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/barahonatardos` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
)

func main() {
	spec := barahonatardos.PresetBarahonaTardosSpec("", "standalone-showcase")
	report, err := barahonatardos.CertifyBarahonaTardos(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Arc`** — Arc describes one directed capacitated backbone link with signed unit cost.
- **`type ArcFlow`** — ArcFlow summarizes optimal primal flow on one directed arc.
- **`type BarahonaTardosReport`** — BarahonaTardosReport summarizes primal node-disjoint cycle canceling and dual slackness verification.
  - `func CertifyBarahonaTardos(spec BarahonaTardosSpec) (*BarahonaTardosReport, error)` — CertifyBarahonaTardos executes Edmonds-Karp initial primal feasibility, Barahona-Tardos Delta-scaled node-disjoint negative-cycle canceling, and Bellman-Ford dual verification.
- **`type BarahonaTardosSpec`** — BarahonaTardosSpec configures a Barahona-Tardos (1989) minimum-cost flow certification run.
  - `func PresetBarahonaTardosSpec(preset, topologyName string) BarahonaTardosSpec` — PresetBarahonaTardosSpec returns canonical 6-node backbone topologies where BFS feasible flow starts at $400 and Barahona-Tardos disjoint cycle canceling descends to optimal $320.

## Exported Functions

- `func SolveSuccessiveShortestPathOracle(nodeCount, source, sink int, requiredFlow int64, arcs []Arc) (int64, error)` — SolveSuccessiveShortestPathOracle computes minimum-cost flow via Bellman-Ford Successive Shortest Paths as an independent reference oracle for testing.

## Isolated Verification

```sh
cd primitives/barahonatardos && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
