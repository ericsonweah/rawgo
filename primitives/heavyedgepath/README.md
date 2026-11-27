# `primitives/heavyedgepath` (`v0.1.0`)

Package heavyedgepath implements Sleator-Tarjan Heavy-Light Path Decomposition (HLD)
with flat segment-tree O(log^2 V) path and O(log V) subtree operators (485th RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/heavyedgepath` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/heavyedgepath"
)

func main() {
	spec := heavyedgepath.PresetHeavyEdgeSpec("", "standalone-showcase")
	report, err := heavyedgepath.CertifyHeavyEdgePath(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HeavyEdgeOp`** — HeavyEdgeOp defines one vertex weight update, subtree delta, path query, or subtree query.
- **`type HeavyEdgeQueryAudit`** — HeavyEdgeQueryAudit records one verified HLD path or subtree query.
- **`type HeavyEdgeReport`** — HeavyEdgeReport summarizes a Heavy-Light Path Decomposition proof (485th Primitive).
  - `func CertifyHeavyEdgePath(spec HeavyEdgeSpec) (*HeavyEdgeReport, error)` — CertifyHeavyEdgePath executes HLD path/subtree operations and verifies Sleator-Tarjan logarithmic bounds.
- **`type HeavyEdgeSpec`** — HeavyEdgeSpec configures a Heavy-Light Path Decomposition certification run.
  - `func PresetHeavyEdgeSpec(preset, topologyName string) HeavyEdgeSpec` — PresetHeavyEdgeSpec returns deterministic Heavy-Light Path Decomposition presets.
- **`type HeavyEdgeTreeEdge`** — HeavyEdgeTreeEdge defines one undirected edge in the routing tree.

## Isolated Verification

```sh
cd primitives/heavyedgepath && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
