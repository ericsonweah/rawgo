# `primitives/cmdp` (`v0.1.0`)

Package `cmdp` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/cmdp`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cmdp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cmdp"
)

func main() {
	spec := cmdp.PresetCMDPSpec("", "standalone-showcase")
	report, err := cmdp.SolveCMDPController(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CMDPReport`** — CMDPReport summarizes Altman occupation-measure LP solution, Lagrangian dual multipliers, and Slater feasibility.
  - `func SolveCMDPController(spec CMDPSpec) (*CMDPReport, error)` — SolveCMDPController solves the Altman occupation-measure LP and verifies Lagrangian strong duality.
- **`type CMDPSpec`** — CMDPSpec configures a discounted multi-constraint Markov Decision Process solved via Altman occupation measures.
  - `func PresetCMDPSpec(preset, policyName string) CMDPSpec` — PresetCMDPSpec returns deterministic 4-state, 3-action, 2-constraint host autoscaling CMDP regimes.
- **`type ConstraintBudgetAudit`** — ConstraintBudgetAudit reports expected cost vs budget cap and dual shadow multiplier lambda_m*.
- **`type StatePolicyAudit`** — StatePolicyAudit summarizes the optimal stationary (potentially randomized) policy pi*(.|s) and visitation mass.

## Isolated Verification

```sh
cd primitives/cmdp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
