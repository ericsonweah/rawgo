# `primitives/corecoalition` (`v0.1.0`)

Package `corecoalition` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/corecoalition`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/corecoalition` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/corecoalition"
)

func main() {
	spec := corecoalition.PresetCooperativeCostSpec("", "standalone-showcase")
	report, err := corecoalition.SolveCoreAndNucleolus(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CoalitionCostEntry`** — CoalitionCostEntry defines the stand-alone infrastructure cost c(S) in cents for non-empty coalition S.
- **`type CooperativeCostSpec`** — CooperativeCostSpec configures an N-tenant shared infrastructure cost game (N, c).
  - `func PresetCooperativeCostSpec(preset, poolName string) CooperativeCostSpec` — PresetCooperativeCostSpec returns deterministic 4-tenant shared bare-metal/GPU cost-sharing games.
- **`type CoreCoalitionReport`** — CoreCoalitionReport captures Bondareva-Shapley Core non-emptiness, Least-Core epsilon*, Shapley, and Nucleolus.
  - `func SolveCoreAndNucleolus(spec CooperativeCostSpec) (*CoreCoalitionReport, error)` — SolveCoreAndNucleolus computes exact Shapley values, Bondareva-Shapley Least-Core epsilon*, and Schmeidler's lexicographic Nucleolus allocation, auditing sub-coalition defection incentives.
- **`type SubcoalitionExcessAudit`** — SubcoalitionExcessAudit records sum_{i in S} x_i - c(S) for each proper non-empty coalition S.
- **`type TenantShareItem`** — TenantShareItem compares Stand-Alone cost, Shapley Value, Nucleolus, and Evaluated Tariff per tenant.

## Isolated Verification

```sh
cd primitives/corecoalition && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
