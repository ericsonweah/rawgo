# `primitives/edmondskarp` (`v0.1.0`)

Package edmondskarp implements Edmonds-Karp O(V E^2) shortest-augmenting-path
and Dinic level-graph blocking-flow maximum-flow solvers with exact Ford-Fulkerson
minimum-s-t-cut partition certificates and N-1 single-link survivability analysis.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/edmondskarp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/edmondskarp"
)

func main() {
	spec := edmondskarp.PresetEdmondsKarpSpec("", "standalone-showcase")
	report, err := edmondskarp.CertifyEdmondsKarpMaxFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type EdmondsKarpReport`** — EdmondsKarpReport certifies Ford-Fulkerson Max-Flow = Min-Cut strong duality and N-1 resilience.
  - `func CertifyEdmondsKarpMaxFlow(spec EdmondsKarpSpec) (*EdmondsKarpReport, error)` — CertifyEdmondsKarpMaxFlow solves Edmonds-Karp + Dinic cross-verification and certifies the minimum s-t cut.
- **`type EdmondsKarpSpec`** — EdmondsKarpSpec configures a directed max-flow / min-cut fabric verification.
  - `func PresetEdmondsKarpSpec(preset, fabricName string) EdmondsKarpSpec` — PresetEdmondsKarpSpec returns deterministic 6-node inter-AZ optical fabric presets.
- **`type FabricLink`** — FabricLink defines a directed inter-AZ backbone edge u -> v with capacity Gbps.
- **`type LinkFlowItem`** — LinkFlowItem summarizes optimal flow, saturation, and s-t cut membership for one fiber link.

## Isolated Verification

```sh
cd primitives/edmondskarp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
