# `primitives/steffensen` (`v0.1.0`)

Package steffensen implements J. F. Steffensen's (1933) derivative-free
Aitken-Delta^2 quadratic fixed-point/root optimizer with bracket safeguarding
for cloud commitment tariff clearing without analytic derivatives.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/steffensen` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/steffensen"
)

func main() {
	spec := steffensen.PresetSteffensenSpec("", "standalone-showcase")
	report, err := steffensen.SolveSteffensenTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SteffensenPoolResult`** — SteffensenPoolResult records one pool's derivative-free quadratic Steffensen clearing proof.
- **`type SteffensenPoolSpec`** — SteffensenPoolSpec defines one regional cloud commitment pool's nonlinear marginal tariff curve.
- **`type SteffensenReport`** — SteffensenReport summarizes a derivative-free Steffensen Aitken-Delta^2 tariff plan.
  - `func SolveSteffensenTariff(spec SteffensenSpec) (*SteffensenReport, error)` — SolveSteffensenTariff executes safeguarded derivative-free Steffensen Aitken-Delta^2 optimization.
- **`type SteffensenSpec`** — SteffensenSpec configures a multi-pool Steffensen Aitken-Delta^2 tariff optimization run.
  - `func PresetSteffensenSpec(preset, solverName string) SteffensenSpec` — PresetSteffensenSpec returns one of three deterministic 4-pool derivative-free Steffensen portfolios.

## Isolated Verification

```sh
cd primitives/steffensen && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
