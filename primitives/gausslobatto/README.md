# `primitives/gausslobatto` (`v0.1.0`)

Package gausslobatto implements Gander & Gautschi's (BIT Numer. Math. 2000)
nested 4-point Gauss-Lobatto / 7-point Kronrod-Lobatto endpoint-pinned spectral
quadrature with inter-panel boundary reuse and degree-9 polynomial exactness.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gausslobatto` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gausslobatto"
)

func main() {
	spec := gausslobatto.PresetGaussLobattoSpec("", "standalone-showcase")
	report, err := gausslobatto.SolveGaussLobatto(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GaussLobattoReport`** — GaussLobattoReport certifies degree-5/degree-9 polynomial exactness, endpoint pinning, and SLA spend.
  - `func SolveGaussLobatto(spec GaussLobattoSpec) (*GaussLobattoReport, error)` — SolveGaussLobatto executes composite endpoint-pinned Kronrod-Lobatto quadrature and certifies exactness.
- **`type GaussLobattoSpec`** — GaussLobattoSpec configures a multi-pool endpoint-pinned Kronrod-Lobatto SLA settlement.
  - `func PresetGaussLobattoSpec(preset, integratorName string) GaussLobattoSpec` — PresetGaussLobattoSpec returns deterministic Gander-Gautschi Kronrod-Lobatto SLA scenarios.
- **`type LobattoPoolResult`** — LobattoPoolResult captures per-pool endpoint-pinned quadrature and exact error metrics.
- **`type LobattoPoolSpec`** — LobattoPoolSpec models a continuous SLA tariff rate on [0, T]: r(t) = BaseRate + PolyC3*(t/T)^3 + PolyC6*(t/T)^6 + BoundaryAmp*exp(-Alpha*(t/T))

## Exported Functions

- `func IntegrateKronrodLobattoComposite(fn func(float64) float64, a, b float64, panels int) (k7Integral, l4Integral, estErr, fStart, fEnd float64, sharedEvals, unsharedEvals int)` — IntegrateKronrodLobattoComposite evaluates composite 4-point Gauss-Lobatto embedded inside 7-point Kronrod-Lobatto across P panels on [a, b], reusing shared interior panel endpoints so total function evaluations equal exactly 6*P + 1 (vs 11*P unshared).

## Isolated Verification

```sh
cd primitives/gausslobatto && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
