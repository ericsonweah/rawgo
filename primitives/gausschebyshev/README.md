# `primitives/gausschebyshev` (`v0.1.0`)

Package gausschebyshev implements closed-form Gauss-Chebyshev First & Second Kind
(T_n arcsine singular 1/sqrt(1-u^2) and U_n semicircular sqrt(1-u^2)) spectral quadrature
with degree 2n-1 moment exactness (d=0..15) and SLA settlement verification (491st RawGo Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gausschebyshev` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gausschebyshev"
)

func main() {
	spec := gausschebyshev.PresetGaussChebyshevSpec("", "standalone-showcase")
	report, err := gausschebyshev.SolveGaussChebyshev(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ChebyshevPool`** — ChebyshevPool defines one regional billing pool integrated under Chebyshev First or Second Kind weights.
- **`type ChebyshevPoolResult`** — ChebyshevPoolResult summarizes per-pool Gauss-Chebyshev quadrature vs exact moments and uniform midpoint.
- **`type GaussChebyshevReport`** — GaussChebyshevReport summarizes a verified Gauss-Chebyshev First/Second Kind quadrature run.
  - `func SolveGaussChebyshev(spec GaussChebyshevSpec) (*GaussChebyshevReport, error)` — SolveGaussChebyshev evaluates all pools via closed-form Gauss-Chebyshev First/Second Kind quadrature, certifies degree 2n-1 moment exactness (d=0..15) and interior node/weight invariants, and signs a SHA-256 digest.
- **`type GaussChebyshevSpec`** — GaussChebyshevSpec configures a Gauss-Chebyshev SLA settlement run.
  - `func PresetGaussChebyshevSpec(preset, integratorName string) GaussChebyshevSpec` — PresetGaussChebyshevSpec returns one of the three canonical Gauss-Chebyshev SLA presets.

## Exported Functions

- `func ChebyshevNodesAndWeights(kind, n int) ([]float64, []float64, error)` — ChebyshevNodesAndWeights returns ascending nodes x[0..n-1] in (-1, 1) and positive weights w[0..n-1] for Chebyshev First Kind (kind=1, weight (1-u^2)^(-1/2), sum w_k = pi) or Second Kind (kind=2, weight (1-u^2)^(+1/2), sum w_k = pi/2).

## Isolated Verification

```sh
cd primitives/gausschebyshev && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
