# `primitives/wynnepsilon` (`v0.1.0`)

Package wynnepsilon implements Peter Wynn's (1956, MTAC 10(54):91-96,
"On a Device for Computing the e_m(S_n) Transformation") non-linear lozenge
epsilon-algorithm for Shanks' rational sequence extrapolation and asymptotic
SLA spend convergence as RawGo's 524th standalone zero-dependency primitive.

Given partial sums S_0..S_{M-1}, Wynn's lozenge table sets eps_{-1}^{(n)} = 0,
eps_0^{(n)} = S_n, and advances via:
  eps_{k+1}^{(n)} = eps_{k-1}^{(n+1)} + 1 / (eps_k^{(n+1)} - eps_k^{(n)})
Even columns eps_{2m}^{(n)} yield Shanks' e_m(S_n) ([n+m / m] Pade approximants)
without determinants, accelerating slowly decaying geometric tails, multi-exponential
transients, and alternating series while checking lozenge cross-invariants and Aitken's Delta^2.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/wynnepsilon` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wynnepsilon"
)

func main() {
	spec := wynnepsilon.PresetWynnEpsilonSpec("", "standalone-showcase")
	report, err := wynnepsilon.SolveWynnEpsilon(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SeriesAudit`** — SeriesAudit records per-series Wynn lozenge extrapolation accuracy and invariants.
- **`type SpendSeriesSpec`** — SpendSeriesSpec defines a partial-sum sequence S_0..S_{M-1} and its exact analytical limit for audit.
- **`type WynnEpsilonReport`** — WynnEpsilonReport summarizes a complete Wynn (1956) epsilon-extrapolation FinOps settlement.
  - `func SolveWynnEpsilon(spec WynnEpsilonSpec) (*WynnEpsilonReport, error)` — SolveWynnEpsilon executes Wynn's (1956) lozenge epsilon-algorithm across all configured FinOps series.
- **`type WynnEpsilonSpec`** — WynnEpsilonSpec configures a Wynn (1956) lozenge epsilon-extrapolation FinOps plan.
  - `func PresetWynnEpsilonSpec(preset, plannerName string) WynnEpsilonSpec` — PresetWynnEpsilonSpec returns deterministic FinOps asymptotic spend presets.

## Exported Functions

- `func ExtrapolateSeries(partialSums []float64) (
	bestEst float64,
	bestEvenCol int,
	aitkenCol2Last float64,
	cells int,
	guarded int,
	lozengeOK bool,
	aitkenOK bool,
	err error,
)` — ExtrapolateSeries builds Wynn's 1956 lozenge tableau over S[0..M-1] and selects the optimal even column.

## Isolated Verification

```sh
cd primitives/wynnepsilon && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
