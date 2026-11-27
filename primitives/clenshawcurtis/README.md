# `primitives/clenshawcurtis` (`v0.1.0`)

Package clenshawcurtis implements Clenshaw-Curtis Spectral Chebyshev-Extrema
Quadrature (Numerische Mathematik 2, 1960) with exact DCT moment weights on
x_j = cos(j*pi/N) and nested N/2 -> N embedded error estimation (reusing all
N/2+1 coarse Chebyshev nodes inside the N+1 fine rule with zero wasted evaluations).
Zero third-party dependencies; zero sibling RawGo imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/clenshawcurtis` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/clenshawcurtis"
)

func main() {
	spec := clenshawcurtis.PresetClenshawCurtisSpec("", "standalone-showcase")
	report, err := clenshawcurtis.SolveClenshawCurtis(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CCPoolResult`** — CCPoolResult records per-pool nested N=8 -> N=16 Clenshaw-Curtis spectral settlement.
- **`type ClenshawCurtisReport`** — ClenshawCurtisReport summarizes a certified Clenshaw-Curtis spectral quadrature plan.
  - `func SolveClenshawCurtis(spec ClenshawCurtisSpec) (*ClenshawCurtisReport, error)` — SolveClenshawCurtis executes nested N=8 -> N=16 Clenshaw-Curtis spectral integration across all pools.
- **`type ClenshawCurtisSpec`** — ClenshawCurtisSpec configures a Clenshaw-Curtis spectral SLA settlement run.
  - `func PresetClenshawCurtisSpec(preset, integratorName string) ClenshawCurtisSpec` — PresetClenshawCurtisSpec returns one of three deterministic Clenshaw-Curtis spectral SLA scenarios.
- **`type TariffPoolCurve`** — TariffPoolCurve defines a continuous SLA/compute burn rate r(t) = Base + Linear*t + Quad*t^2 + Amp*cos(Omega*t) integrated over [0, HorizonHoursT] with closed-form antiderivative verification.

## Exported Functions

- `func IntegrateNestedPanel(f func(float64) float64, a, b float64, x16, w16, w8 []float64) (i16 float64, estErr float64, evals int)` — IntegrateNestedPanel integrates f over [a, b] using nested N=8 inside N=16 Clenshaw-Curtis, evaluating f at ONLY 17 points (since x_{2k}^{(16)} == x_k^{(8)} identically!).
- `func NodesAndWeights(n int) ([]float64, []float64, error)` — NodesAndWeights computes the N+1 Chebyshev-Lobatto extrema x_j = cos(j*pi/N) on [-1, 1] and exact Clenshaw-Curtis spectral weights w_j for even N >= 2.

## Isolated Verification

```sh
cd primitives/clenshawcurtis && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
