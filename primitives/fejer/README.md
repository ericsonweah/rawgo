# `primitives/fejer` (`v0.1.0`)

Package fejer implements Leopold Fejér's (Math. Z., 1933) First and Second positive-weight
open trigonometric spectral quadrature rules on (-1, 1) with strictly positive weights
summing to 2, zero endpoint evaluations, and exact integration of degree <= n-1 polynomials.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/fejer` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fejer"
)

func main() {
	spec := fejer.PresetFejerSpec("", "standalone-showcase")
	report, err := fejer.SolveFejer(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FejerReport`** — FejerReport records the certified Fejér First & Second positive-weight SLA plan.
  - `func SolveFejer(spec FejerSpec) (*FejerReport, error)` — SolveFejer settles multi-pool cloud SLA windows via Fejér's First & Second positive-weight rules.
- **`type FejerSpec`** — FejerSpec configures a multi-pool Fejér spectral SLA settlement window.
  - `func PresetFejerSpec(preset, integratorName string) FejerSpec` — PresetFejerSpec returns deterministic clean, surge-warn, or budget-breach Fejér presets.
- **`type PoolSettlement`** — PoolSettlement summarizes Fejér spectral accuracy against exact closed-form integrals and midpoint rules.
- **`type PoolSpec`** — PoolSpec configures one cloud billing pool settled via Fejér First or Second quadrature.

## Exported Functions

- `func NodesAndWeights(kind, n int) ([]float64, []float64, error)` — NodesAndWeights computes n-point Fejér First Rule (kind=1) or Fejér Second Rule (kind=2) interior nodes u_k in (-1, 1) and strictly positive weights w_k > 0 with sum(w_k) = 2.

## Isolated Verification

```sh
cd primitives/fejer && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
