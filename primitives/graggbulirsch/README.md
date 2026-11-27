# `primitives/graggbulirsch` (`v0.1.0`)

Package graggbulirsch implements W. B. Gragg's (SIAM J. Numer. Anal. 2(3):384-403, 1965,
"On Extrapolation Algorithms for Ordinary Initial Value Problems") Symmetric Modified-Midpoint
h^2-Parity Rule combined with R. Bulirsch & J. Stoer's (Numer. Math. 8:1-13, 1966,
"Numerical Treatment of Ordinary Differential Equations by Extrapolation Methods")
Diagonal Rational Extrapolation FinOps Horizon Integrator
(580th standalone RawGo primitive — 580-Primitive Milestone!).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/graggbulirsch` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/graggbulirsch"
)

func main() {
	spec := graggbulirsch.PresetGraggBulirschSpec("", "standalone-showcase")
	report, err := graggbulirsch.SolveGraggBulirsch(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BulirschChannelAudit`** — BulirschChannelAudit captures per-channel Gragg-Bulirsch-Stoer accuracy vs Raw Midpoint & RK4.
- **`type GraggBulirschReport`** — GraggBulirschReport summarizes a certified Wave 89 (580th Milestone!) FinOps horizon integration plan.
  - `func SolveGraggBulirsch(spec GraggBulirschSpec) (*GraggBulirschReport, error)` — SolveGraggBulirsch executes Wave 89 (580th Milestone!) Modified-Midpoint Rational Extrapolation.
- **`type GraggBulirschSpec`** — GraggBulirschSpec configures a Wave 89 (580th Milestone!) Modified-Midpoint Rational Extrapolation plan.
  - `func PresetGraggBulirschSpec(preset, plannerName string) GraggBulirschSpec` — PresetGraggBulirschSpec returns canonical deterministic presets for Wave 89 (580th Milestone!).
- **`type SpendDynamicsModel`** — SpendDynamicsModel selects a closed-form nonlinear FinOps ODE dy/dt = f(t, y) over [0, HorizonT].

## Isolated Verification

```sh
cd primitives/graggbulirsch && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
