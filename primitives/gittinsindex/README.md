# `primitives/gittinsindex` (`v0.1.0`)

Package gittinsindex implements John C. Gittins's (1979) & Varaiya-Walrand-Buyukkokten's (1985)
Exact Largest-Remaining-Index Retirement Solver paired with Peter Whittle's (1988) Lagrangian
Restless Multi-Armed Bandit Subsidy Index for optimal canary & build runner scheduling.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gittinsindex` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gittinsindex"
)

func main() {
	spec := gittinsindex.PresetGittinsIndexSpec("", "standalone-showcase")
	report, err := gittinsindex.ComputeGittinsBanditSchedule(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ArmIndexSummary`** — ArmIndexSummary reports exact Gittins & Whittle indices for one arm's initial state and full state ladder.
- **`type BanditArmSpec`** — BanditArmSpec defines one Markovian canary/build pipeline arm with active and passive dynamics.
- **`type GittinsIndexReport`** — GittinsIndexReport contains Gittins/Whittle index certificates, indexability proof, and discounted reward comparison.
  - `func ComputeGittinsBanditSchedule(spec GittinsIndexSpec) (*GittinsIndexReport, error)` — ComputeGittinsBanditSchedule solves exact Varaiya-Walrand-Buyukkokten Gittins indices and Whittle subsidies.
- **`type GittinsIndexSpec`** — GittinsIndexSpec configures a Gittins & Whittle Restless Bandit scheduling run.
  - `func PresetGittinsIndexSpec(preset, schedulerName string) GittinsIndexSpec` — PresetGittinsIndexSpec returns one of three canonical restless bandit canary/build scheduling regimes.

## Isolated Verification

```sh
cd primitives/gittinsindex && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
