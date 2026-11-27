# `primitives/lagrangiandual` (`v0.1.0`)

Package lagrangiandual implements Everett's (1963) & Polyak/Nesterov's Accelerated
Lagrangian Dual Decomposition for coupled multi-region bandwidth & latency optimization
with exact primal-dual zero-gap and complementary-slackness certificates.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/lagrangiandual` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/lagrangiandual"
)

func main() {
	spec := lagrangiandual.PresetLagrangianDualSpec("", "standalone-showcase")
	report, err := lagrangiandual.SolveLagrangianDual(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CoupledTrunkConstraint`** — CoupledTrunkConstraint defines one shared inter-AZ trunk sum_r Coeffs[r]*x_r <= CapacityGbps.
- **`type LagrangianDualReport`** — LagrangianDualReport contains primal objective, dual lower bound, relative duality gap, and trunk shadow prices.
  - `func SolveLagrangianDual(spec LagrangianDualSpec) (*LagrangianDualReport, error)` — SolveLagrangianDual executes accelerated Lagrangian dual ascent with exact separable regional minimization.
- **`type LagrangianDualSpec`** — LagrangianDualSpec configures a multi-region coupled Lagrangian dual decomposition.
  - `func PresetLagrangianDualSpec(preset, topologyName string) LagrangianDualSpec` — PresetLagrangianDualSpec returns one of three canonical 4-region, 3-trunk coupled capacity problems.
- **`type RegionPrimalItem`** — RegionPrimalItem records one region's optimal flow x_r* and decoupled latency contribution.
- **`type RegionSubproblem`** — RegionSubproblem defines one separable regional convex latency objective f_r(x_r) = f0 + 0.5*q*(x_r - target)^2 + c*x_r.
- **`type TrunkShadowItem`** — TrunkShadowItem records one shared inter-AZ trunk's flow utilization and optimal dual shadow price lambda_m*.

## Isolated Verification

```sh
cd primitives/lagrangiandual && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
