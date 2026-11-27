# `primitives/brezinshanks` (`v0.1.0`)

Package brezinshanks implements C. Brezinski's Nonlinear Theta-Algorithm
(theta_{2k}^{(n)}) Hankel/Shanks Sequence Accelerator (552nd standalone RawGo
primitive, zero external/sibling dependencies), grounded in C. Brezinski
(Acceleration de la Convergence en Analyse Numerique, Springer LNM 584, 1977;
C. Brezinski & M. Redivo Zaglia, Extrapolation Methods, North-Holland, 1991).

Whereas Wynn's epsilon-algorithm / Shanks transformation accelerates linear
and alternating sequences cleanly yet stagnates on logarithmically convergent
monotone tails, Brezinski's theta-algorithm inserts a second-difference
acceleration weight into every even column:
  theta_{-1}^{(n)} = 0,  theta_0^{(n)} = S_n,
  theta_{2k+1}^{(n)} = theta_{2k-1}^{(n+1)} + 1 / Delta theta_{2k}^{(n)},
  theta_{2k+2}^{(n)} = theta_{2k}^{(n+1)} +
    (Delta theta_{2k}^{(n+1)} * Delta theta_{2k+1}^{(n+1)}) / Delta^2 theta_{2k+1}^{(n)},
simultaneously accelerating BOTH logarithmically convergent monotone series
(Basel zeta(2), Apery zeta(3)) AND alternating / linear tails!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/brezinshanks` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
)

func main() {
	spec := brezinshanks.PresetBrezinShanksSpec("", "standalone-showcase")
	report, err := brezinshanks.SolveBrezinShanks(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BrezinShanksReport`** — BrezinShanksReport is the immutable SHA-256 certificate returned by SolveBrezinShanks.
  - `func SolveBrezinShanks(spec BrezinShanksSpec) (*BrezinShanksReport, error)` — SolveBrezinShanks executes Brezinski's theta-algorithm across all FinOps series and emits a SHA-256 certificate.
- **`type BrezinShanksSeriesAudit`** — BrezinShanksSeriesAudit stores per-series theta-lozenge vs Shanks/Aitken telemetry.
- **`type BrezinShanksSpec`** — BrezinShanksSpec configures a multi-series Brezinski theta-algorithm FinOps horizon plan.
  - `func PresetBrezinShanksSpec(preset, plannerName string) BrezinShanksSpec` — PresetBrezinShanksSpec returns deterministic Brezinski theta-algorithm FinOps horizon presets.
- **`type SeriesSpec`** — SeriesSpec configures an asymptotic partial-sum sequence for Brezinski's theta-algorithm.

## Exported Functions

- `func AccelerateTheta(partialSums []float64) (estimate float64, selectedEvenCol int, err error)` — AccelerateTheta computes Brezinski's nonlinear theta-lozenge columns up to the highest stable even column 2k (each step consuming 3 rows: 1 for odd, 2 for even).

## Isolated Verification

```sh
cd primitives/brezinshanks && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
