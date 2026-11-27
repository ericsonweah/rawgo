# `primitives/simpsonquad` (`v0.1.0`)

Package simpsonquad implements McKeeman (1962) & Lyness's (1969, JACM 16(3):483-495)
Adaptive Simpson's Rule with 1/15 Richardson local error control for localized
cloud burst-tariff SLA settlement curves.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/simpsonquad` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/simpsonquad"
)

func main() {
	spec := simpsonquad.PresetSimpsonQuadSpec("", "standalone-showcase")
	report, err := simpsonquad.SolveSimpsonQuad(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SimpsonPoolResult`** — SimpsonPoolResult summarizes one pool's adaptive subinterval settlement vs uniform Simpson grid.
- **`type SimpsonPoolSpec`** — SimpsonPoolSpec defines one regional pool's localized Lorentzian burst curve r(t) = B + G / (1 + ((t - t0)/w)^2).
- **`type SimpsonQuadReport`** — SimpsonQuadReport summarizes a multi-pool Lyness Adaptive Simpson settlement plan.
  - `func SolveSimpsonQuad(spec SimpsonQuadSpec) (*SimpsonQuadReport, error)` — SolveSimpsonQuad integrates multi-pool bursty SLA curves via Lyness Adaptive Simpson bisection.
- **`type SimpsonQuadSpec`** — SimpsonQuadSpec configures a multi-pool Lyness Adaptive Simpson billing run.
  - `func PresetSimpsonQuadSpec(preset, integratorName string) SimpsonQuadSpec` — PresetSimpsonQuadSpec returns one of three deterministic 4-pool Lorentzian burst portfolios on [0, 10h].

## Isolated Verification

```sh
cd primitives/simpsonquad && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
