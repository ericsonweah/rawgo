# `primitives/mullerroot` (`v0.1.0`)

Package mullerroot implements David E. Muller's (1956) three-point quadratic
parabolic interpolation root-finding algorithm (superlinear order p ≈ 1.84)
with Citardauq cancellation-safe denominator selection and sign-bracket
safeguarding for derivative-free equilibrium cloud tariff clearing.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/mullerroot` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/mullerroot"
)

func main() {
	spec := mullerroot.PresetMullerRootSpec("", "standalone-showcase")
	report, err := mullerroot.SolveMullerRootTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MullerChannelResult`** — MullerChannelResult captures one channel's parabolic clearing root, evaluations, and cost.
- **`type MullerChannelSpec`** — MullerChannelSpec defines one regional commitment tariff C(x) = BaseFloorUSD + 0.5*QuadAlpha*(x-SweetSpot)^2 + HyperGamma*(cosh(HyperBeta*(x-SweetSpot)) - 1).
- **`type MullerRootReport`** — MullerRootReport contains the machine-checkable Muller parabolic root-finding certificate.
  - `func SolveMullerRootTariff(spec MullerRootSpec) (*MullerRootReport, error)` — SolveMullerRootTariff executes Muller's three-point quadratic parabolic interpolation across all channels and cross-checks superlinear efficiency against pure bisection.
- **`type MullerRootSpec`** — MullerRootSpec defines a multi-channel Muller quadratic parabolic clearing optimization run.
  - `func PresetMullerRootSpec(preset, solverName string) MullerRootSpec` — PresetMullerRootSpec returns deterministic 4-channel nonlinear marginal-clearing portfolios.

## Isolated Verification

```sh
cd primitives/mullerroot && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
