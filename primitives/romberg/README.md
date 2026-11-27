# `primitives/romberg` (`v0.1.0`)

Package romberg implements Romberg's (1955) / Bauer-Rutishauser-Stiefel
O(h^{2m}) Neville-Richardson tableau extrapolation over recursive composite
trapezoidal step-halving for continuous bursty cloud SLA usage billing.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/romberg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/romberg"
)

func main() {
	spec := romberg.PresetRombergSpec("", "standalone-showcase")
	report, err := romberg.SolveRombergTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type RombergPoolResult`** — RombergPoolResult summarizes one pool's Romberg tableau integral vs analytic antiderivative and raw trapezoidal rule.
- **`type RombergPoolSpec`** — RombergPoolSpec defines one regional pool's continuous demand rate r(t) = B + A*cos(omega*t) + C*exp(-alpha*t) on [0, T].
- **`type RombergReport`** — RombergReport summarizes a multi-pool Romberg Richardson-tableau SLA settlement plan.
  - `func SolveRombergTariff(spec RombergSpec) (*RombergReport, error)` — SolveRombergTariff integrates multi-pool SLA usage via Romberg's Neville-Richardson tableau.
- **`type RombergSpec`** — RombergSpec configures a multi-pool Romberg Richardson-tableau billing integration run.
  - `func PresetRombergSpec(preset, integratorName string) RombergSpec` — PresetRombergSpec returns one of three deterministic 4-pool continuous SLA usage curves on [0, 10h].

## Isolated Verification

```sh
cd primitives/romberg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
