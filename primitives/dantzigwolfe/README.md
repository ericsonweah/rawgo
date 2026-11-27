# `primitives/dantzigwolfe` (`v0.1.0`)

Package dantzigwolfe implements Dantzig-Wolfe / Gilmore-Gomory Delayed Column
Generation for 2D (CPU + RAM) multi-resource VM/container host packing, pairing
a Two-Phase Primal-Dual Simplex Restricted Master Problem (RMP) with an exact
2D knapsack pricing subproblem and Farley's Lagrangian dual lower-bound proof.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dantzigwolfe` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dantzigwolfe"
)

func main() {
	spec := dantzigwolfe.PresetDantzigWolfeSpec("", "standalone-showcase")
	report, err := dantzigwolfe.OptimizeDantzigWolfePacking(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DantzigWolfeReport`** — DantzigWolfeReport contains exact LP master bounds, pricing subproblem history, and integer schedule.
  - `func OptimizeDantzigWolfePacking(spec DantzigWolfeSpec) (*DantzigWolfeReport, error)` — OptimizeDantzigWolfePacking executes delayed column generation (RMP + exact 2D knapsack pricing) and synthesizes a verified integer host packing schedule compared against First-Fit Decreasing.
- **`type DantzigWolfeSpec`** — DantzigWolfeSpec configures a multi-resource column-generation packing solve.
  - `func PresetDantzigWolfeSpec(preset, clusterName string) DantzigWolfeSpec` — PresetDantzigWolfeSpec returns one of three canonical 2D host bin-packing regimes.
- **`type PackingPatternItem`** — PackingPatternItem summarizes one active host configuration column in the final schedule.
- **`type WorkloadClass`** — WorkloadClass defines one container/VM class with demand count and 2D resource footprint.

## Isolated Verification

```sh
cd primitives/dantzigwolfe && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
