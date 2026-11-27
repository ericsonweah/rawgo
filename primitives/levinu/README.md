# `primitives/levinu` (`v0.1.0`)

Package levinu implements David Levin's (1973, Int. J. Comput. Math. B3:371-388,
"Development of Non-Linear Transformations for Improving Convergence of Sequences")
remainder-weighted u-transformation sequence accelerator as RawGo's 528th standalone
zero-dependency primitive.

Where Aitken's Delta^2 and Shanks/Wynn's epsilon-algorithm stagnate on logarithmically
converging series (such as Riemann zeta / inverse-polynomial SLA amortization tails
Delta S_{n+1} / Delta S_n -> 1), Levin's u-transform weights differences by omega_m = (m + beta)*a_m
and eliminates algebraic remainder powers (m + beta)^{-j} via Weniger's (1989) backward
recurrence, accelerating both logarithmic and alternating series to near machine precision.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/levinu` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/levinu"
)

func main() {
	spec := levinu.PresetLevinUSpec("", "standalone-showcase")
	report, err := levinu.SolveLevinU(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LevinUReport`** — LevinUReport summarizes a complete Levin (1973) u-transformation FinOps settlement.
  - `func SolveLevinU(spec LevinUSpec) (*LevinUReport, error)` — SolveLevinU executes Levin's (1973) u-transformation across all configured spend series.
- **`type LevinUSpec`** — LevinUSpec configures a Levin (1973) u-transformation FinOps forecast run.
  - `func PresetLevinUSpec(preset, plannerName string) LevinUSpec` — PresetLevinUSpec returns deterministic logarithmic & alternating FinOps spend presets.
- **`type SeriesAudit`** — SeriesAudit records per-series Levin-u extrapolation vs raw partial sum and Aitken Delta^2.
- **`type SpendSeriesSpec`** — SpendSeriesSpec defines a partial-sum spend sequence S_0..S_{M-1} and its exact analytical horizon limit.

## Exported Functions

- `func ExtrapolateLevinU(partialSums []float64, beta float64) (bestEst float64, bestOrderK int, aitkenLast float64, unityOK bool, err error)` — ExtrapolateLevinU computes Levin's (1973) u-transformation via Weniger's (1989, Eq. 7.3-9) backward recurrence and checks constant-sequence partition-of-unity invariance.

## Isolated Verification

```sh
cd primitives/levinu && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
