# `primitives/maxplus` (`v0.1.0`)

Package `maxplus` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/maxplus`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/maxplus` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/maxplus"
)

func main() {
	spec := maxplus.PresetMaxPlusSpec("", "standalone-showcase")
	report, err := maxplus.AnalyzeTropicalEventGraph(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CycleAudit`** — CycleAudit records an elementary directed circuit in the expanded 1-token tropical matrix M = A_0^* (x) A_1.
- **`type MaxPlusReport`** — MaxPlusReport summarizes Karp maximum cycle mean, Kleene star eigenvector verification, and stage slacks.
  - `func AnalyzeTropicalEventGraph(spec MaxPlusSpec) (*MaxPlusReport, error)` — AnalyzeTropicalEventGraph solves x(k+1) = M (x) x(k) where M = A_0^* (x) A_1 over the (max, +) dioid.
- **`type MaxPlusSpec`** — MaxPlusSpec configures a synchronized multi-stage release Timed Event-Graph over (max, +).
  - `func PresetMaxPlusSpec(preset, pipelineName string) MaxPlusSpec` — PresetMaxPlusSpec returns deterministic 6-stage release Timed Event-Graph regimes for Wave 31.
- **`type StageSlackAudit`** — StageSlackAudit reports earliest-start, latest-start, tropical eigenvector coordinate, and slack per stage.
- **`type TropicalArc`** — TropicalArc defines a precedence/feedback constraint x_to(k) >= x_from(k - tokens) + delay_ms. In 1-step state-expanded Timed Event-Graph matrix form x(k+1) = A (x) x(k), a 1-token arc from j -> i has entry A[i][j] = delay_ms; 0-token DAG arcs are resolved via Kleene closure A_0^* (+) A_1!

## Isolated Verification

```sh
cd primitives/maxplus && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
