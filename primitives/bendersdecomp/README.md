# `primitives/bendersdecomp` (`v0.1.0`)

Package bendersdecomp implements Two-Stage Stochastic Benders Decomposition
with exact primal-dual recourse subproblems, Farkas feasibility cuts, and
multi-cut Simplex master convergence for multi-AZ failover capacity planning.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bendersdecomp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bendersdecomp"
)

func main() {
	spec := bendersdecomp.PresetBendersDecompSpec("", "standalone-showcase")
	report, err := bendersdecomp.PlanBendersFailover(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BendersDecompReport`** — BendersDecompReport certifies Benders master/subproblem convergence and Farkas outage feasibility.
  - `func PlanBendersFailover(spec BendersDecompSpec) (*BendersDecompReport, error)` — PlanBendersFailover runs multi-cut Two-Stage Stochastic Benders Decomposition.
- **`type BendersDecompSpec`** — BendersDecompSpec configures a two-stage stochastic failover capacity plan.
  - `func PresetBendersDecompSpec(preset, plannerName string) BendersDecompSpec` — PresetBendersDecompSpec returns deterministic 4-region, 4-scenario stochastic failover presets.
- **`type OutageScenario`** — OutageScenario defines one second-stage multi-AZ outage realization omega with probability Prob.
- **`type RegionPool`** — RegionPool defines a first-stage warm-standby region reservation variable x_r in [MinKRPS, MaxKRPS].
- **`type RegionReservationItem`** — RegionReservationItem summarizes converged first-stage warm-standby capacity for one region.
- **`type ScenarioRecourseItem`** — ScenarioRecourseItem summarizes second-stage recourse cost, dual shadow price, and unserved load.

## Isolated Verification

```sh
cd primitives/bendersdecomp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
