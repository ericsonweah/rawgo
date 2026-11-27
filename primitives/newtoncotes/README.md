# `primitives/newtoncotes` (`v0.1.0`)

Package newtoncotes implements Isaac Newton (1676) & Roger Cotes's (Harmonia Mensurarum, 1722)
Exact Rational-Weight Closed & Open Newton-Cotes Quadrature (exact math/big.Rat Lagrange
cardinal polynomial integration: Trapezoidal n=1, Simpson 1/3 n=2, Simpson 3/8 n=3, Boole n=4
[7,32,12,32,7]/90, Six-Panel n=6 [41,216,27,272,27,216,41]/840, Open Milne n=3 [2,-1,2]/3, and
Runge/Cotes n=8 sign-flip theorem) for SLA billing settlement (499th Standalone Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/newtoncotes` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/newtoncotes"
)

func main() {
	spec := newtoncotes.PresetNewtonCotesSpec("", "standalone-showcase")
	report, err := newtoncotes.SolveNewtonCotes(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type NewtonCotesPoolResult`** — NewtonCotesPoolResult summarizes one pool's Composite Newton-Cotes vs Analytic & Trapezoidal accuracy.
- **`type NewtonCotesReport`** — NewtonCotesReport holds the complete Newton-Cotes quadrature & SLA settlement certificate.
  - `func SolveNewtonCotes(spec NewtonCotesSpec) (*NewtonCotesReport, error)` — SolveNewtonCotes integrates all configured tariff pools and certifies rational weight & superconvergence laws.
- **`type NewtonCotesRule`** — NewtonCotesRule holds the exact rational and float64 weights on [0, 1] for degree/panels n.
  - `func BuildExactRule(orderN int, closed bool) (*NewtonCotesRule, error)` — BuildExactRule constructs the exact rational Newton-Cotes weights on [0, 1] using math/big.Rat. For closed=true, orderN >= 1 uses nodes k/orderN (k=0..orderN). For closed=false, orderN >= 1 uses interior nodes (k+1)/(orderN+1) (k=0..orderN-1, having orderN interior nodes).
- **`type NewtonCotesSpec`** — NewtonCotesSpec configures a multi-pool Newton-Cotes SLA settlement plan.
  - `func PresetNewtonCotesSpec(preset, integratorName string) NewtonCotesSpec` — PresetNewtonCotesSpec returns deterministic SLA billing presets for Composite Boole & Six-Panel quadrature.
- **`type PoolTariffSpec`** — PoolTariffSpec configures one metered resource pool integrated via Composite Newton-Cotes.

## Isolated Verification

```sh
cd primitives/newtoncotes && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
