# `primitives/gaussjacobi` (`v0.1.0`)

Package gaussjacobi implements Golub-Welsch (Math. Comp. 1969) Gauss-Jacobi
Beta-Singularity Spectral Quadrature over [-1, +1] with weight
(1 - u)^alpha * (1 + u)^beta (alpha > -1, beta > -1) (487th RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gaussjacobi` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gaussjacobi"
)

func main() {
	spec := gaussjacobi.PresetGaussJacobiSpec("", "standalone-showcase")
	report, err := gaussjacobi.SolveGaussJacobi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GaussJacobiPool`** — GaussJacobiPool models one Beta-weighted endpoint-singularity SLA settlement pool on [-1, +1]: rate(u) = BaseUSD + LinearTiltUSD*(1+u) + QuadEdgeUSD*(1+u)^2 + CubicSurgeUSD*(1+u)^3.
- **`type GaussJacobiPoolResult`** — GaussJacobiPoolResult records per-pool Gauss-Jacobi quadrature accuracy vs midpoint rule.
- **`type GaussJacobiReport`** — GaussJacobiReport summarizes a Golub-Welsch Gauss-Jacobi SLA proof (487th Primitive).
  - `func SolveGaussJacobi(spec GaussJacobiSpec) (*GaussJacobiReport, error)` — SolveGaussJacobi executes Golub-Welsch Gauss-Jacobi quadrature across Beta-weighted SLA pools.
- **`type GaussJacobiSpec`** — GaussJacobiSpec configures a Golub-Welsch Gauss-Jacobi SLA settlement run.
  - `func PresetGaussJacobiSpec(preset, integratorName string) GaussJacobiSpec` — PresetGaussJacobiSpec returns deterministic Gauss-Jacobi Beta-singularity SLA presets.

## Exported Functions

- `func ComputeGaussJacobiRule(n int, alpha, beta float64) (nodes []float64, weights []float64, mu0 float64, err error)` — ComputeGaussJacobiRule computes the n-point Golub-Welsch Gauss-Jacobi nodes & weights on (-1, +1) for weight (1-u)^alpha * (1+u)^beta (alpha > -1, beta > -1).

## Isolated Verification

```sh
cd primitives/gaussjacobi && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
