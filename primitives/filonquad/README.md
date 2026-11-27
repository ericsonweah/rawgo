# `primitives/filonquad` (`v0.1.0`)

Package filonquad implements Filon's (Proc. Roy. Soc. Edinburgh 1928) oscillatory
trigonometric spectral quadrature (475th RawGo Primitive) with exact (alpha, beta, gamma)
harmonic moment weights and Taylor-stabilized small-theta transitions in 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/filonquad` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/filonquad"
)

func main() {
	spec := filonquad.PresetFilonQuadSpec("", "standalone-showcase")
	report, err := filonquad.SolveFilonQuad(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FilonPoolResult`** — FilonPoolResult captures per-pool Filon oscillatory integration vs naive Simpson cancellation error.
- **`type FilonPoolSpec`** — FilonPoolSpec models a baseline + oscillatory diurnal/harmonic SLA tariff on [0, T]: r(t) = BaseRate + (EnvC0 + EnvC1*(t/T) + EnvC2*(t/T)^2) * cos(Omega*(t/T))
- **`type FilonQuadReport`** — FilonQuadReport certifies quadratic-envelope oscillatory exactness, zero-theta Taylor limit, and SLA spend.
  - `func SolveFilonQuad(spec FilonQuadSpec) (*FilonQuadReport, error)` — SolveFilonQuad executes Filon oscillatory trigonometric quadrature and certifies exactness vs Simpson cancellation.
- **`type FilonQuadSpec`** — FilonQuadSpec configures a multi-pool oscillatory Filon trigonometric SLA settlement.
  - `func PresetFilonQuadSpec(preset, integratorName string) FilonQuadSpec` — PresetFilonQuadSpec returns deterministic Filon oscillatory trigonometric SLA scenarios (475th Primitive).

## Exported Functions

- `func FilonWeights(theta float64) (alpha, beta, gamma float64)` — FilonWeights computes exact trigonometric moment weights (alpha, beta, gamma) for theta = omega*h, switching smoothly to 7th-order Taylor series when |theta| < 1e-2 to prevent 0/theta^3 cancellation.
- `func IntegrateFilonCosine(envFn func(float64) float64, a, b, omega float64, halfPanelsM int) (filonVal, naiveSimpsonVal float64, evals int)` — IntegrateFilonCosine integrates \int_a^b envFn(u) * cos(omega * u) du over 2*M subintervals (2*M+1 nodes).

## Isolated Verification

```sh
cd primitives/filonquad && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
