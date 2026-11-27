# `primitives/frankwolfelp` (`v0.1.0`)

Package frankwolfelp implements Away-Step Frank-Wolfe (Conditional Gradient)
projection-free optimization over box-constrained simplex/polytope cloud spend
and multi-region bandwidth portfolios, certifying exact Hearn-Frank-Wolfe convex
duality gaps g_FW(x) = <grad f(x), x - s_LMO> >= f(x) - f* at every iterate.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/frankwolfelp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/frankwolfelp"
)

func main() {
	spec := frankwolfelp.PresetFrankWolfeLPSpec("", "standalone-showcase")
	report, err := frankwolfelp.SolveFrankWolfePortfolio(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FrankWolfeChannelResult`** — FrankWolfeChannelResult captures one channel's optimal allocation, LMO atom, and marginal gradient.
- **`type FrankWolfeChannelSpec`** — FrankWolfeChannelSpec defines one cloud commitment or regional bandwidth channel in the polytope.
- **`type FrankWolfeLPReport`** — FrankWolfeLPReport contains the machine-checkable Frank-Wolfe conditional-gradient certificate.
  - `func SolveFrankWolfePortfolio(spec FrankWolfeLPSpec) (*FrankWolfeLPReport, error)` — SolveFrankWolfePortfolio executes Away-Step Frank-Wolfe conditional gradient optimization and certifies the Hearn-Frank-Wolfe convex duality gap.
- **`type FrankWolfeLPSpec`** — FrankWolfeLPSpec defines a projection-free convex portfolio optimization over a capped simplex polytope.
  - `func PresetFrankWolfeLPSpec(preset, solverName string) FrankWolfeLPSpec` — PresetFrankWolfeLPSpec returns deterministic capped-simplex cloud commitment & bandwidth portfolios.

## Isolated Verification

```sh
cd primitives/frankwolfelp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
