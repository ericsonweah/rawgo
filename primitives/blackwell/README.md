# `primitives/blackwell` (`v0.1.0`)

Package blackwell implements David Blackwell's (1956) Vector-Payoff Approachability
Theorem via Euclidean target-polytope projection and supporting-hyperplane minimax
steering, guaranteeing O(1/sqrt(T)) convergence of multi-objective FinOps cost,
egress, SLA-exposure, and carbon vectors into convex target caps against adversarial shocks.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/blackwell` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/blackwell"
)

func main() {
	spec := blackwell.PresetBlackwellSpec("", "standalone-showcase")
	report, err := blackwell.SteerBlackwellPolytope(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AdversaryShock`** — AdversaryShock defines one adversarial market/traffic regime with vector payoffs per tier. VectorCosts[tierIdx][dimIdx] gives the d-dimensional cost vector when (tierIdx, shock) occurs.
- **`type BlackwellReport`** — BlackwellReport contains halfspace approachability verification and O(1/sqrt(T)) distance bounds.
  - `func SteerBlackwellPolytope(spec BlackwellSpec) (*BlackwellReport, error)` — SteerBlackwellPolytope executes Blackwell's Euclidean halfspace projection algorithm against an adaptive worst-case adversary and verifies halfspace approachability & O(1/sqrt(T)) rate.
- **`type BlackwellSpec`** — BlackwellSpec configures a multi-objective vector-payoff approachability simulation.
  - `func PresetBlackwellSpec(preset, policyName string) BlackwellSpec` — PresetBlackwellSpec returns one of three canonical 4D FinOps vector-payoff regimes.
- **`type DimensionApproachAudit`** — DimensionApproachAudit summarizes cumulative vector convergence on one objective axis.
- **`type TierAction`** — TierAction defines one cloud capacity/routing tier available to the FinOps controller.
- **`type TierWeightItem`** — TierWeightItem summarizes empirical steering allocation across cloud tiers.

## Isolated Verification

```sh
cd primitives/blackwell && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
