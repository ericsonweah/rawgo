# `primitives/dualaveraging` (`v0.1.0`)

Package dualaveraging implements Xiao-Nesterov Regularized Primal-Dual Averaging (RDA)
over the lower-bounded probability simplex with entropic Bregman prox-functions and
exact Nesterov primal-dual subgradient lower-bound certificates for non-smooth
multi-cloud committed-use and egress-hinge spend allocation.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dualaveraging` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dualaveraging"
)

func main() {
	spec := dualaveraging.PresetDualAveragingSpec("", "standalone-showcase")
	report, err := dualaveraging.OptimizeDualAveraging(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DualAveragingReport`** — DualAveragingReport certifies ergodic minimax spend, Nesterov saddle lower bound, and O(1/sqrt(T)) gap.
  - `func OptimizeDualAveraging(spec DualAveragingSpec) (*DualAveragingReport, error)` — OptimizeDualAveraging runs Xiao-Nesterov Regularized Dual Averaging with exact saddle-point lower bounds.
- **`type DualAveragingSpec`** — DualAveragingSpec configures a Xiao-Nesterov Regularized Dual Averaging run over Delta_K.
  - `func PresetDualAveragingSpec(preset, controllerName string) DualAveragingSpec` — PresetDualAveragingSpec returns deterministic 5-tier non-smooth multi-cloud spend presets.
- **`type SpendScenarioPiece`** — SpendScenarioPiece defines one non-smooth convex cost piece: f_m(w) = <BaseRateUSD, w> + HingePenalty * max(0, <EgressLoad, w> - HingeThreshold).
- **`type TierWeightItem`** — TierWeightItem summarizes one cloud commitment/egress tier's ergodic share and cumulative subgradient.

## Isolated Verification

```sh
cd primitives/dualaveraging && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
