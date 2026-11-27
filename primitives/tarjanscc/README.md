# `primitives/tarjanscc` (`v0.1.0`)

Package tarjanscc implements Tarjan's O(V + E) single-pass DFS low-link
Strongly Connected Components (SCC) condensation, topological rollout wave
layering, and Aspvall-Plass-Tarjan linear-time 2-SAT guard satisfiability
with exact contradiction cycle extraction.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tarjanscc` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tarjanscc"
)

func main() {
	spec := tarjanscc.PresetTarjanSCCSpec("", "standalone-showcase")
	report, err := tarjanscc.CondenseTarjanSCC(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DependencyEdge`** — DependencyEdge represents a rollout precedence edge FromService -> ToService (FromService must roll out before ToService).
- **`type GuardAssignmentItem`** — GuardAssignmentItem summarizes the 2-SAT truth assignment for one rollout guard flag.
- **`type GuardClause2SAT`** — GuardClause2SAT represents (LitA OR LitB) where a literal is "flag" or "!flag".
- **`type SCCWaveComponent`** — SCCWaveComponent summarizes one condensed SCC in the quotient rollout DAG.
- **`type TarjanSCCReport`** — TarjanSCCReport certifies O(V + E) SCC quotient DAG acyclicity and 2-SAT guard realizability.
  - `func CondenseTarjanSCC(spec TarjanSCCSpec) (*TarjanSCCReport, error)` — CondenseTarjanSCC runs Tarjan O(V + E) SCC condensation + Aspvall-Plass-Tarjan 2-SAT verification.
- **`type TarjanSCCSpec`** — TarjanSCCSpec configures a Tarjan SCC DAG condensation + 2-SAT verification.
  - `func PresetTarjanSCCSpec(preset, graphName string) TarjanSCCSpec` — PresetTarjanSCCSpec returns deterministic microservice dependency + 2-SAT rollout presets.

## Isolated Verification

```sh
cd primitives/tarjanscc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
