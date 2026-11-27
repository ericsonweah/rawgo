# `primitives/bellmanford` (`v0.1.0`)

Package bellmanford implements Bellman-Ford-Moore shortest-path potential
relaxation, exact closed negative-cycle witness extraction, and Karp's O(V E)
minimum-mean-cycle dynamic programming for inter-AZ BGP routing loop and
NTP clock-skew arbitrage detection.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bellmanford` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bellmanford"
)

func main() {
	spec := bellmanford.PresetBellmanFordSpec("", "standalone-showcase")
	report, err := bellmanford.DetectBellmanFordNegativeCycle(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BellmanFordReport`** — BellmanFordReport certifies Gallai-Farkas potential feasibility, Karp minimum mean cycle, or an explicit negative-weight cycle witness.
  - `func DetectBellmanFordNegativeCycle(spec BellmanFordSpec) (*BellmanFordReport, error)` — DetectBellmanFordNegativeCycle executes Bellman-Ford potential relaxation + Karp min-mean-cycle analysis.
- **`type BellmanFordSpec`** — BellmanFordSpec configures a Bellman-Ford + Karp minimum-mean-cycle verification.
  - `func PresetBellmanFordSpec(preset, meshName string) BellmanFordSpec` — PresetBellmanFordSpec returns deterministic 6-node inter-AZ clock/BGP drift presets.
- **`type DriftEdge`** — DriftEdge defines a directed latency-drift or routing-preference edge u -> v with signed weight (ms).
- **`type NodePotentialItem`** — NodePotentialItem summarizes the Bellman-Ford potential d(v) and predecessor on one node.

## Isolated Verification

```sh
cd primitives/bellmanford && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
