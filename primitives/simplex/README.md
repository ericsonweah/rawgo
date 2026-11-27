# `primitives/simplex` (`v0.1.0`)

Package `simplex` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/simplex`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/simplex` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/simplex"
)

func main() {
	spec := simplex.PresetSimplexSpec("", "standalone-showcase")
	report, err := simplex.CertifySimplexPlacement(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConstraintSpec`** — ConstraintSpec defines one linear constraint RowCoeffs^T x {<=, >=, =} RHS.
- **`type SimplexReport`** — SimplexReport captures Two-Phase Revised Simplex & Bland anti-cycling certification results.
  - `func CertifySimplexPlacement(spec SimplexSpec) (*SimplexReport, error)` — CertifySimplexPlacement solves the LP via Dantzig Two-Phase Revised Simplex with Bland's anti-cycling rule.
- **`type SimplexSpec`** — SimplexSpec configures a Dantzig Two-Phase Revised Simplex & Bland Anti-Cycling solver run.
  - `func PresetSimplexSpec(preset, placementName string) SimplexSpec` — PresetSimplexSpec returns deterministic Two-Phase Revised Simplex host placement presets.
- **`type SimplexVarAllocation`** — SimplexVarAllocation reports optimal primal allocation and reduced cost for one decision variable.
- **`type VariableSpec`** — VariableSpec defines a non-negative decision variable 0 <= x_j <= UpperBound (0 means +inf if UnboundedUpper is true).

## Isolated Verification

```sh
cd primitives/simplex && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
