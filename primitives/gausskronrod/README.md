# `primitives/gausskronrod` (`v0.1.0`)

Package gausskronrod implements Kronrod (1965) & Laurie's (1997, Math. Comp.
66:1133-1145) Adaptive Nested G7-K15 Gauss-Kronrod Quadrature, reusing all 7
Gauss-Legendre abscissae inside a 15-node Kronrod extension for embedded
|K15 - G7| error control on bursty cloud SLA billing curves.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gausskronrod` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gausskronrod"
)

func main() {
	spec := gausskronrod.PresetGaussKronrodSpec("", "standalone-showcase")
	report, err := gausskronrod.SolveGaussKronrod(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GKPoolResult`** — GKPoolResult summarizes one pool's nested G7-K15 adaptive settlement vs non-nested grids.
- **`type GKPoolSpec`** — GKPoolSpec defines one regional pool's bursty demand curve r(t) = B + G / (1 + ((t - t0)/w)^2) + A * cos(omega * t).
- **`type GaussKronrodReport`** — GaussKronrodReport summarizes a multi-pool G7-K15 Gauss-Kronrod SLA settlement plan.
  - `func SolveGaussKronrod(spec GaussKronrodSpec) (*GaussKronrodReport, error)` — SolveGaussKronrod executes nested G7-K15 adaptive SLA integration across all pools.
- **`type GaussKronrodSpec`** — GaussKronrodSpec configures a multi-pool adaptive G7-K15 Gauss-Kronrod billing run.
  - `func PresetGaussKronrodSpec(preset, integratorName string) GaussKronrodSpec` — PresetGaussKronrodSpec returns one of three deterministic 4-pool G7-K15 SLA portfolios on [0, 10h].

## Isolated Verification

```sh
cd primitives/gausskronrod && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
