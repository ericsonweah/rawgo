# `primitives/gausshermite` (`v0.1.0`)

Package gausshermite implements Golub-Welsch (Math. Comp. 1969) Physicist's
Gauss-Hermite Two-Sided Gaussian-Shock Spectral Quadrature over (-inf, +inf)
with exp(-u^2) weight (483rd standalone RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gausshermite` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gausshermite"
)

func main() {
	spec := gausshermite.PresetGaussHermiteSpec("", "standalone-showcase")
	report, err := gausshermite.SolveGaussHermite(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GaussHermitePool`** — GaussHermitePool models one two-sided Gaussian demand/volatility SLA shock pool: cost(u) = BaseUSD + LinearSkewUSD*u + QuadShockUSD*u^2 + QuarticTailUSD*u^4 under exp(-u^2)/sqrt(pi).
- **`type GaussHermitePoolResult`** — GaussHermitePoolResult records per-pool Gauss-Hermite quadrature accuracy vs truncated trapezoid.
- **`type GaussHermiteReport`** — GaussHermiteReport summarizes a Golub-Welsch Gauss-Hermite SLA settlement proof (483rd Primitive).
  - `func SolveGaussHermite(spec GaussHermiteSpec) (*GaussHermiteReport, error)` — SolveGaussHermite executes Golub-Welsch Gauss-Hermite two-sided shock quadrature across SLA pools.
- **`type GaussHermiteSpec`** — GaussHermiteSpec configures a Golub-Welsch Gauss-Hermite two-sided shock SLA settlement run.
  - `func PresetGaussHermiteSpec(preset, integratorName string) GaussHermiteSpec` — PresetGaussHermiteSpec returns deterministic Gauss-Hermite two-sided shock SLA presets.

## Exported Functions

- `func ComputeGaussHermiteRule(n int) (nodes []float64, weights []float64, err error)` — ComputeGaussHermiteRule computes the n-point Golub-Welsch Physicist's Gauss-Hermite nodes & weights for weight exp(-u^2) over (-inf, +inf) via symmetric Jacobi tridiagonal QR iteration.

## Isolated Verification

```sh
cd primitives/gausshermite && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
