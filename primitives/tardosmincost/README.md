# `primitives/tardosmincost` (`v0.1.0`)

Package tardosmincost implements Éva Tardos's (Combinatorica 5(3):247–255, 1985)
strongly polynomial minimum-cost circulation & arc-fixing cost-rounding certifier
(598th RawGo primitive).

Starting from an initial feasible b-flow (computed via Edmonds-Karp max-flow),
Tardos's strongly polynomial circulation solver iteratively extracts the exact
Karp (1978) O(n*m) minimum-mean residual cycle mu* = min_C c(C)/|C|, updates node
potentials pi to enforce epsilon-optimality at scale epsilon = |mu*|, cancels
tight negative residual cycles, and records Tardos fixed-sign arcs whose reduced
cost satisfies |c_pi(e)| >= 2*n*epsilon (which provably preserve residual orientation
across all optimal circulations). Optimality is certified by flow conservation,
mu*(G(f*)) >= 0, complementary slackness, and agreement with an independent
negative-arc-saturated Bellman-Ford/Dijkstra Successive Shortest Path (SSP) oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tardosmincost` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tardosmincost"
)

func main() {
	spec := tardosmincost.PresetTardosMinCostSpec("", "standalone-showcase")
	report, err := tardosmincost.CertifyTardosMinCost(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CirculationArcSpec`** — CirculationArcSpec defines one directed capacitated cost arc.
- **`type TardosArcAudit`** — TardosArcAudit summarizes optimal flow, reduced cost, and Tardos fixed-sign status on an arc.
- **`type TardosMinCostReport`** — TardosMinCostReport summarizes a certified Tardos (1985) strongly polynomial min-cost flow run.
  - `func CertifyTardosMinCost(spec TardosMinCostSpec) (*TardosMinCostReport, error)` — CertifyTardosMinCost executes Tardos's (1985) strongly polynomial circulation solver & certifier.
- **`type TardosMinCostSpec`** — TardosMinCostSpec configures a Tardos (1985) strongly polynomial min-cost flow certification.
  - `func PresetTardosMinCostSpec(preset, topologyName string) TardosMinCostSpec` — PresetTardosMinCostSpec returns deterministic backbone circulation presets for Wave 94.

## Exported Functions

- `func SolveSSPOracle(n int, supplies []int64, arcs []CirculationArcSpec) (int64, bool)` — SolveSSPOracle solves the min-cost b-flow independently by first saturating all negative-cost arcs (converting every arc cost to >= 0 with zero negative cycles) and running Dijkstra Successive Shortest Paths with Johnson reduced-cost potentials.

## Isolated Verification

```sh
cd primitives/tardosmincost && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
