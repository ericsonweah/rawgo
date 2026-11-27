# `primitives/gomorycut` (`v0.1.0`)

Package gomorycut implements Gomory-Chvatal fractional cutting-plane integer
linear programming via primal/dual simplex tableau pivots, closing continuous
LP relaxations to exact non-negative integer hull optima (or proving empty
integer hulls on real-feasible polytopes) using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gomorycut` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gomorycut"
)

func main() {
	spec := gomorycut.PresetGomoryCutSpec("", "standalone-showcase")
	report, err := gomorycut.SolveGomoryCuttingPlane(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GomoryCutReport`** — GomoryCutReport holds the continuous LP bound, Gomory cuts, dual-simplex pivots, and integer optimum.
  - `func SolveGomoryCuttingPlane(spec GomoryCutSpec) (*GomoryCutReport, error)` — SolveGomoryCuttingPlane solves the integer SKU reservation problem via LP relaxation + Gomory fractional cuts.
- **`type GomoryCutSpec`** — GomoryCutSpec configures a pure-integer SKU reservation cutting-plane problem.
  - `func PresetGomoryCutSpec(preset, solverName string) GomoryCutSpec` — PresetGomoryCutSpec returns one of three canonical bare-metal integer SKU reservation presets.
- **`type GomorySKUItem`** — GomorySKUItem summarizes one SKU's continuous LP relaxation vs certified integer units.
- **`type LinearQuotaConstraint`** — LinearQuotaConstraint models a linear inequality sum_j A[j]*x_j <= RHS (or >= RHS when IsLowerBound is true).

## Isolated Verification

```sh
cd primitives/gomorycut && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
