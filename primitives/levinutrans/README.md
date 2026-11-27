# `primitives/levinutrans` (`v0.1.0`)

Package levinutrans implements David Levin's Nonlinear Rational Remainder
t-, u-, and v-Transformations for Sequence & Series Acceleration (564th
standalone RawGo primitive, zero external/sibling dependencies), grounded in
D. Levin (International Journal of Computer Mathematics, Section B,
3:371-388, 1973 — "Development of Non-Linear Transformations for Improving
Convergence of Sequences").

Evaluates the overflow-immune scaled binomial remainder ratios (beta > 0):

	L_k^{(n)} = [ sum_{j=0}^k (-1)^j C(k,j) ((n+j+beta)/(n+k+beta))^{k-1} (S_{n+j} / omega_{n+j}) ]
	          / [ sum_{j=0}^k (-1)^j C(k,j) ((n+j+beta)/(n+k+beta))^{k-1} (1 / omega_{n+j}) ]

across all three canonical Levin remainder estimators simultaneously:
  - t-transform: omega_n = a_n = S_n - S_{n-1}       (alternating & linear tails)
  - u-transform: omega_n = (n + beta) * a_n          (logarithmic monotone tails: zeta(2), zeta(3))
  - v-transform: omega_n = a_n * a_{n+1} / (a_n - a_{n+1}) (self-adaptive D'Alembert ratio remainder)

Certifies exact partition-of-unity preservation (sum of weights == 1) and
multi-decade error reduction over both raw partial sums and Aitken Delta^2.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/levinutrans` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/levinutrans"
)

func main() {
	spec := levinutrans.PresetLevinUTransSpec("", "standalone-showcase")
	report, err := levinutrans.SolveLevinUTrans(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AccelerationResult`** — AccelerationResult captures the accelerated limit and stability proof for one sequence.
  - `func Accelerate(partials []float64) (*AccelerationResult, error)` — Accelerate evaluates Levin's rational remainder t-, u-, and v-transformations on partials (using beta = 1.0) and selects the minimum-Cauchy-residual variant.
  - `func AccelerateWithVariant(partials []float64, beta float64, variant Variant) (*AccelerationResult, error)` — AccelerateWithVariant evaluates Levin's t-, u-, and v-transformations with explicit beta and variant.
- **`type LevinUTransReport`** — LevinUTransReport is the immutable SHA-256 certificate returned by SolveLevinUTrans.
  - `func SolveLevinUTrans(spec LevinUTransSpec) (*LevinUTransReport, error)` — SolveLevinUTrans accelerates all configured FinOps partial-sum horizons using Levin's rational remainder t-, u-, and v-transformations.
- **`type LevinUTransSeriesAudit`** — LevinUTransSeriesAudit stores per-series Levin t/u/v vs Aitken Delta^2 telemetry.
- **`type LevinUTransSpec`** — LevinUTransSpec configures a multi-series Levin t/u/v FinOps horizon plan.
  - `func PresetLevinUTransSpec(preset, plannerName string) LevinUTransSpec` — PresetLevinUTransSpec returns canonical FinOps horizon presets for levinutrans (564th).
- **`type SeriesSpec`** — SeriesSpec configures an asymptotic partial-sum sequence for Levin's t/u/v transforms.
- **`type Variant`** — Variant specifies which Levin remainder estimator omega_n to apply.

## Isolated Verification

```sh
cd primitives/levinutrans && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
