# `primitives/borwein` (`v0.1.0`)

Package borwein implements the 536th standalone RawGo primitive:
P. Borwein (Constructive Approximation 11:1-9, 1995, "An Efficient Algorithm
for the Riemann Zeta Function") and H. Cohen, F. Rodriguez Villegas & D. Zagier
(Experimental Mathematics 9(1):3-12, 2000, "Convergence Acceleration of
Alternating Series", Algorithm 1) Chebyshev-polynomial hyper-exponential
linear accelerator with error decay (3 + 2*sqrt(2))^-n (~5.8284^-n) and
strictly positive convex barycentric partial-sum weights (zero subtractive
denominator singularities) for oscillatory FinOps credit/burn settlement.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/borwein` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/borwein"
)

func main() {
	spec := borwein.PresetBorweinSpec("", "standalone-showcase")
	report, err := borwein.SolveBorwein(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AlternatingLedgerSeries`** — AlternatingLedgerSeries defines an alternating FinOps credit/rebate/burn stream BaseOffsetUSD + ScaleUSD * sum_{k=0}^infty (-1)^k * Magnitudes[k].
- **`type BorweinReport`** — BorweinReport is the auditable mathematical proof artifact for the 536th primitive.
  - `func SolveBorwein(spec BorweinSpec) (*BorweinReport, error)` — SolveBorwein executes Borwein (1995) / Cohen-Villegas-Zagier (2000) Chebyshev acceleration across all configured FinOps alternating series and produces an auditable proof report.
- **`type BorweinSeriesAudit`** — BorweinSeriesAudit records Chebyshev acceleration accuracy vs Euler binomial and raw partial sums.
- **`type BorweinSpec`** — BorweinSpec configures a multi-series Borwein (1995) / Cohen-Villegas-Zagier (2000) settlement plan.
  - `func PresetBorweinSpec(preset, plannerName string) BorweinSpec` — PresetBorweinSpec returns deterministic FinOps alternating settlement presets ("chebyshev_rebate_equilibrium", "warn_chebyshev_cap_margin", "overcap_chebyshev_burn_breach").

## Exported Functions

- `func AccelerateAlternating(a []float64) (borweinSum, eulerSum, rawSum float64, convexUnityOK bool, err error)` — AccelerateAlternating executes Cohen-Villegas-Zagier (2000, Algorithm 1) / Borwein (1995) Chebyshev acceleration on sum_{k=0}^infty (-1)^k * a[k] using n = len(a) unsigned magnitudes, and simultaneously verifies that the induced partial-sum weights form a strictly positive convex partition of unity summing to 1.0!

## Isolated Verification

```sh
cd primitives/borwein && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
