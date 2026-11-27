# `primitives/barycentric` (`v0.1.0`)

Package barycentric implements Jean-Paul Berrut & Lloyd N. Trefethen's
(SIAM Review, 46(3), 2004, pp. 501-517) & H. E. Salzer's (1972) Second-Kind
Barycentric Chebyshev Spectral Interpolation, Barycentric Spectral Differentiation
Matrix D_ij, and Logarithmic Lebesgue Constant Certification vs Equispaced Runge
Divergence — marking the HISTORIC 500th Standalone Zero-Dependency RawGo Primitive!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/barycentric` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/barycentric"
)

func main() {
	spec := barycentric.PresetBarycentricSpec("", "standalone-showcase")
	report, err := barycentric.SolveBarycentric(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BarycentricCurveAudit`** — BarycentricCurveAudit summarizes spectral interpolation, derivative elasticity, and Runge suppression per curve.
- **`type BarycentricReport`** — BarycentricReport holds the complete 500th-Milestone Second-Kind Barycentric Chebyshev certificate.
  - `func SolveBarycentric(spec BarycentricSpec) (*BarycentricReport, error)` — SolveBarycentric executes Second-Kind Barycentric Chebyshev interpolation, spectral differentiation, Clenshaw-Curtis integration, and Lebesgue/Runge certification (500th Standalone RawGo Primitive).
- **`type BarycentricSpec`** — BarycentricSpec configures a 500th-Milestone Second-Kind Barycentric Chebyshev plan.
  - `func PresetBarycentricSpec(preset, plannerName string) BarycentricSpec` — PresetBarycentricSpec returns deterministic 500th-Milestone Second-Kind Barycentric Chebyshev presets.
- **`type ChebyshevInterpolant`** — ChebyshevInterpolant holds Second-Kind Chebyshev extrema x_j = cos(j*pi/n) on [a, b] and Salzer alternating weights w_j = (-1)^j * delta_j.
  - `func NewChebyshevInterpolant(n int, a, b float64, fn func(float64) float64) (*ChebyshevInterpolant, error)` — NewChebyshevInterpolant constructs the Second-Kind Chebyshev extrema interpolant of degree n >= 2 on [a, b].
  - `func (ci *ChebyshevInterpolant) ClenshawCurtisIntegral() float64` — ClenshawCurtisIntegral integrates the Second-Kind Chebyshev interpolant over [a, b] via Clenshaw-Curtis quadrature weights.
  - `func (ci *ChebyshevInterpolant) Eval(x float64) float64` — Eval evaluates the scale-invariant Second-Kind Barycentric formula p_n(x) in O(n) operations.
  - `func (ci *ChebyshevInterpolant) SpectralDerivativesAtNodes() []float64` — SpectralDerivativesAtNodes applies the Berrut-Trefethen barycentric differentiation matrix D_ij to compute p_n'(x_i) at all n+1 Chebyshev nodes.
- **`type TariffCurveSpec`** — TariffCurveSpec configures one non-polynomial Runge-like burst tariff curve on [0, WindowHours].

## Exported Functions

- `func SampleLebesgueConstant(nodes []float64, weights []float64, a, b float64) float64` — SampleLebesgueConstant estimates max_{u in [-1, 1]} sum_{j=0}^n |l_j(u)| on a dense mid-grid.

## Isolated Verification

```sh
cd primitives/barycentric && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
