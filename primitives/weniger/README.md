# `primitives/weniger` (`v0.1.0`)

Package weniger implements Ernst Joachim Weniger's (1989, Computer Physics Reports
10(5-6):189-371, Section 8.4 Eq. 8.4-4, "Nonlinear Sequence Transformations for the
Acceleration of Convergence and the Summation of Divergent Series") factorial-remainder
delta-transformation sequence accelerator and divergent-series resummer as RawGo's
532nd standalone zero-dependency primitive.

Replacing Levin's power weights (beta+n+j)^{k-1} with rising Pochhammer factorials
(beta+n+j)_{k-1} = prod_{m=0}^{k-2} (beta+n+j+m) over remainder estimates omega_n = Delta S_n,
Weniger's delta-transformation resums factorially divergent Eulerian burst series
sum (-1)^m m! z^{m+1} and accelerates alternating SLA tails to near machine precision.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/weniger` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/weniger"
)

func main() {
	spec := weniger.PresetWenigerSpec("", "standalone-showcase")
	report, err := weniger.SolveWeniger(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BurstSeriesSpec`** — BurstSeriesSpec defines a partial-sum spend sequence S_0..S_{M-1} and its exact analytical/Borel limit.
- **`type WenigerReport`** — WenigerReport summarizes a complete Weniger (1989) delta-transformation FinOps settlement.
  - `func SolveWeniger(spec WenigerSpec) (*WenigerReport, error)` — SolveWeniger executes Weniger's (1989) Pochhammer delta-transformation across all series.
- **`type WenigerSeriesAudit`** — WenigerSeriesAudit records per-series Weniger-delta extrapolation vs raw partial sum and Aitken Delta^2.
- **`type WenigerSpec`** — WenigerSpec configures a Weniger (1989) Pochhammer delta-transformation FinOps run.
  - `func PresetWenigerSpec(preset, plannerName string) WenigerSpec` — PresetWenigerSpec returns deterministic Weniger (1989) Pochhammer delta-transformation presets.

## Exported Functions

- `func ExtrapolateWenigerDelta(partialSums []float64, beta float64) (bestEst float64, bestOrderK int, aitkenLast float64, unityOK bool, err error)` — ExtrapolateWenigerDelta computes Weniger's (1989, Eq. 8.4-4) delta-transformation using rising Pochhammer factorial weights and omega_n = Delta S_n = S_{n+1} - S_n.

## Isolated Verification

```sh
cd primitives/weniger && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
