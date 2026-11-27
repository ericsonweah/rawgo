# `primitives/gaussradau` (`v0.1.0`)

Package gaussradau implements left-endpoint-pinned Gauss-Radau spectral quadrature
(pairing 3-point R3 degree-4 and 5-point R5 degree-8 rules sharing pinned x1 = -1)
using Legendre-Jacobi (0,1) orthogonal roots and 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gaussradau` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gaussradau"
)

func main() {
	spec := gaussradau.PresetGaussRadauSpec("", "standalone-showcase")
	report, err := gaussradau.SolveGaussRadau(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GaussRadauReport`** — GaussRadauReport certifies degree-4/degree-8 polynomial exactness, left-endpoint pinning, and SLA spend.
  - `func SolveGaussRadau(spec GaussRadauSpec) (*GaussRadauReport, error)` — SolveGaussRadau executes composite left-pinned Gauss-Radau quadrature and certifies exactness.
- **`type GaussRadauSpec`** — GaussRadauSpec configures a multi-pool left-endpoint-pinned Gauss-Radau SLA settlement.
  - `func PresetGaussRadauSpec(preset, integratorName string) GaussRadauSpec` — PresetGaussRadauSpec returns deterministic left-endpoint-pinned Gauss-Radau SLA scenarios.
- **`type RadauPoolResult`** — RadauPoolResult captures per-pool left-pinned R5/R3 quadrature and exact error metrics.
- **`type RadauPoolSpec`** — RadauPoolSpec models a continuous SLA tariff rate on [0, T]: r(t) = BaseRate + PolyC2*(t/T)^2 + PolyC5*(t/T)^5 + ColdStartAmp*exp(-Alpha*(t/T))

## Exported Functions

- `func BuildLeftGaussRadauRule(n int) (nodes []float64, weights []float64)` — BuildLeftGaussRadauRule computes the n-point left-pinned Gauss-Radau nodes and weights on [-1, 1] (x[0] = -1, w[0] = 2/n^2, and interior roots of (P_{n-1}(x) + P_n(x))/(1 + x) = 0).
- `func IntegrateRadauR5R3Composite(fn func(float64) float64, a, b float64, panels int) (r5Integral, r3Integral, estErr, fInitial float64, sharedEvals, unsharedEvals int)` — IntegrateRadauR5R3Composite evaluates paired 5-point (degree-8) and 3-point (degree-4) left-pinned Gauss-Radau rules across P panels on [a, b], sharing the left endpoint f(xLo) on every panel so evaluations equal 7*P (vs 8*P unshared).

## Isolated Verification

```sh
cd primitives/gaussradau && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
