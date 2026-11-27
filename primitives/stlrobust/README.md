# `primitives/stlrobust` (`v0.1.0`)

Package `stlrobust` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/stlrobust`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/stlrobust` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/stlrobust"
)

func main() {
	spec := stlrobust.PresetSTLSpec("", "standalone-showcase")
	report, err := stlrobust.EvaluateSTLRobustness(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ClauseRobustnessAudit`** — ClauseRobustnessAudit reports the quantitative margin rho(phi_i, x, 0) and bottleneck time t* for each subclause.
- **`type STLFormulaNode`** — STLFormulaNode represents an AST node in a bounded Signal Temporal Logic specification.
- **`type STLNodeKind`** — STLNodeKind enumerates temporal and boolean operators in Signal Temporal Logic.
- **`type STLRobustnessReport`** — STLRobustnessReport captures the Donzé-Maler quantitative space-time margin and soundness verification.
  - `func EvaluateSTLRobustness(spec STLSpec) (*STLRobustnessReport, error)` — EvaluateSTLRobustness computes exact Donzé-Maler quantitative space-time robustness rho(phi, x, 0) and cross-verifies the STL soundness theorem against boolean temporal satisfaction.
- **`type STLSpec`** — STLSpec configures a quantitative Donzé-Maler STL space-time robustness evaluation.
  - `func PresetSTLSpec(preset, streamName string) STLSpec` — PresetSTLSpec returns deterministic 20-second SLA telemetry traces for Wave 28.
- **`type TraceSample`** — TraceSample holds multivariate continuous telemetry values at discrete timestamp StepSec.

## Isolated Verification

```sh
cd primitives/stlrobust && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
