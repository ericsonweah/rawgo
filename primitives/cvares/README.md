# `primitives/cvares` (`v0.1.0`)

Package `cvares` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/cvares`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cvares` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cvares"
)

func main() {
	spec := cvares.PresetCVaRPlanningSpec("", "standalone-showcase")
	report, err := cvares.OptimizeCoherentCVaRCapacity(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CVaRPlanningReport`** — CVaRPlanningReport captures optimal reserve r*, VaR zeta*, CVaR_beta*, and coherent subadditivity proof.
  - `func OptimizeCoherentCVaRCapacity(spec CVaRPlanningSpec) (*CVaRPlanningReport, error)` — OptimizeCoherentCVaRCapacity solves the exact Rockafellar-Uryasev convex program over piecewise-linear demand & quantile knots and verifies Artzner-Delbaen-Eber-Heath coherent subadditivity.
- **`type CVaRPlanningSpec`** — CVaRPlanningSpec configures a Rockafellar-Uryasev convex Expected-Shortfall capacity optimization.
  - `func PresetCVaRPlanningSpec(preset, portfolioName string) CVaRPlanningSpec` — PresetCVaRPlanningSpec returns deterministic 8-scenario cloud commitment vs burst risk portfolios.
- **`type DemandScenario`** — DemandScenario defines one stochastic workload-demand & spot-price state of nature.
- **`type ScenarioLossAudit`** — ScenarioLossAudit records hedged vs unhedged spend and tail excess (L - VaR)_+ per scenario.

## Isolated Verification

```sh
cd primitives/cvares && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
