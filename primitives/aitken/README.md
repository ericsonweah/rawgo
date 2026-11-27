# `primitives/aitken` (`v0.1.0`)

Package aitken implements Aitken's (1926) Delta^2 sequence extrapolation and
Wynn's (1956, MTAC 10:91-96) scalar epsilon-algorithm (Shanks transformation)
for accelerating slowly contractive cloud commitment tariff fixed-point sequences.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/aitken` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/aitken"
)

func main() {
	spec := aitken.PresetAitkenSpec("", "standalone-showcase")
	report, err := aitken.SolveAitkenTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AitkenPoolResult`** — AitkenPoolResult records one pool's Wynn-Aitken extrapolated fixed point vs raw Picard sequence.
- **`type AitkenPoolSpec`** — AitkenPoolSpec defines one regional commitment pool's contractive fixed-point map x = G(x).
- **`type AitkenReport`** — AitkenReport summarizes an Aitken Delta^2 & Wynn epsilon-table fixed-point tariff plan.
  - `func SolveAitkenTariff(spec AitkenSpec) (*AitkenReport, error)` — SolveAitkenTariff executes Aitken Delta^2 and Wynn's scalar epsilon-table extrapolation.
- **`type AitkenSpec`** — AitkenSpec configures a multi-pool Aitken Delta^2 & Wynn epsilon-table optimization run.
  - `func PresetAitkenSpec(preset, solverName string) AitkenSpec` — PresetAitkenSpec returns one of three deterministic 4-pool fixed-point tariff portfolios.

## Isolated Verification

```sh
cd primitives/aitken && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
