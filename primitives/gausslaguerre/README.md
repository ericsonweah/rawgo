# `primitives/gausslaguerre` (`v0.1.0`)

Package gausslaguerre implements Golub-Welsch Gauss-Laguerre spectral quadrature
over [0, +infinity) with weight e^{-u} (479th RawGo Primitive, exact algebraic degree 2n-1)
for unbounded exponential-tail SLA drain & cooldown settlement in 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gausslaguerre` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gausslaguerre"
)

func main() {
	spec := gausslaguerre.PresetGaussLaguerreSpec("", "standalone-showcase")
	report, err := gausslaguerre.SolveGaussLaguerre(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GaussLaguerreReport`** — GaussLaguerreReport certifies degree-(2n-1) moment exactness, Golub-Welsch positivity, and SLA spend.
  - `func SolveGaussLaguerre(spec GaussLaguerreSpec) (*GaussLaguerreReport, error)` — SolveGaussLaguerre executes Gauss-Laguerre exponential-tail SLA quadrature and certifies degree-(2n-1) exactness.
- **`type GaussLaguerreSpec`** — GaussLaguerreSpec configures a multi-pool Gauss-Laguerre exponential-tail SLA settlement.
  - `func PresetGaussLaguerreSpec(preset, integratorName string) GaussLaguerreSpec` — PresetGaussLaguerreSpec returns deterministic Gauss-Laguerre exponential-tail SLA scenarios.
- **`type LaguerrePoolResult`** — LaguerrePoolResult captures per-pool Gauss-Laguerre unbounded integral vs truncated trapezoid error.
- **`type LaguerrePoolSpec`** — LaguerrePoolSpec models an unbounded exponential-decay SLA drain tariff on [0, +infinity): r(t) = exp(-DecayLambda * t) * (PolyC0 + PolyC1*t + PolyC2*t^2 + PolyC3*t^3)

## Exported Functions

- `func ComputeGaussLaguerreRule(n int) (nodes, weights []float64)` — ComputeGaussLaguerreRule computes n-point Gauss-Laguerre nodes x_k > 0 and weights w_k > 0 via Golub-Welsch symmetric tridiagonal QR iteration (d_k = 2k+1, e_k = k+1).

## Isolated Verification

```sh
cd primitives/gausslaguerre && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
